package secret

import (
	"context"
	"fmt"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// StoredQueries is what SealStored reads and writes. *dbq.Queries has them.
type StoredQueries interface {
	ListUnsealedHardcoverTokens(ctx context.Context) ([]dbq.ListUnsealedHardcoverTokensRow, error)
	SealHardcoverTokens(ctx context.Context, arg dbq.SealHardcoverTokensParams) (int64, error)
	ListUnsealedProviderKeys(ctx context.Context) ([]dbq.ListUnsealedProviderKeysRow, error)
	SealProviderKey(ctx context.Context, arg dbq.SealProviderKeyParams) (int64, error)
	ListUnsealedSettings(ctx context.Context, keys []string) ([]dbq.ListUnsealedSettingsRow, error)
	SealSetting(ctx context.Context, arg dbq.SealSettingParams) (int64, error)
}

var _ StoredQueries = (*dbq.Queries)(nil)

// SealStored seals every credential still stored in the clear: those saved
// before sealing existed. The server runs it at start, before anything reads
// them, and it finds nothing to do on every start after the first.
// settingKeys are the settings marked Secret. It returns how many values it
// sealed.
func SealStored(ctx context.Context, q StoredQueries, k Keys, settingKeys []string) (int, error) {
	if !k.Hardcover.Keyed() || !k.Providers.Keyed() || !k.Settings.Keyed() {
		return 0, ErrNoKey
	}
	sealed := 0

	accounts, err := q.ListUnsealedHardcoverTokens(ctx)
	if err != nil {
		return sealed, fmt.Errorf("secret: list Hardcover sign-ins: %w", err)
	}
	for _, a := range accounts {
		// A pair half sealed by a refresh that raced this pass is sealed
		// already; only the clear half is sealed here.
		access, refresh := a.AccessToken, a.RefreshToken
		owner := db.UUIDString(a.UserID)
		if !Sealed(access) {
			if access, err = k.Hardcover.Seal(access, owner+"/access"); err != nil {
				return sealed, err
			}
		}
		if !Sealed(refresh) {
			if refresh, err = k.Hardcover.Seal(refresh, owner+"/refresh"); err != nil {
				return sealed, err
			}
		}
		n, err := q.SealHardcoverTokens(ctx, dbq.SealHardcoverTokensParams{
			UserID: a.UserID, AccessToken: access, RefreshToken: refresh,
			WasAccessToken: a.AccessToken, WasRefreshToken: a.RefreshToken,
		})
		if err != nil {
			return sealed, fmt.Errorf("secret: seal a Hardcover sign-in: %w", err)
		}
		sealed += int(n)
	}

	keys, err := q.ListUnsealedProviderKeys(ctx)
	if err != nil {
		return sealed, fmt.Errorf("secret: list provider keys: %w", err)
	}
	for _, p := range keys {
		value, err := k.Providers.Seal(p.ApiKey, p.Code)
		if err != nil {
			return sealed, err
		}
		n, err := q.SealProviderKey(ctx, dbq.SealProviderKeyParams{Code: p.Code, ApiKey: value, WasApiKey: p.ApiKey})
		if err != nil {
			return sealed, fmt.Errorf("secret: seal %s's API key: %w", p.Code, err)
		}
		sealed += int(n)
	}

	settings, err := q.ListUnsealedSettings(ctx, settingKeys)
	if err != nil {
		return sealed, fmt.Errorf("secret: list secret settings: %w", err)
	}
	for _, s := range settings {
		value, err := k.Settings.Seal(s.Value, s.Key)
		if err != nil {
			return sealed, err
		}
		n, err := q.SealSetting(ctx, dbq.SealSettingParams{Key: s.Key, Value: value, WasValue: s.Value})
		if err != nil {
			return sealed, fmt.Errorf("secret: seal %s: %w", s.Key, err)
		}
		sealed += int(n)
	}
	return sealed, nil
}
