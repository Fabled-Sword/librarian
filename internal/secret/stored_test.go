package secret

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// storedRows is the three tables' credentials as SealStored finds them.
type storedRows struct {
	accounts  []dbq.ListUnsealedHardcoverTokensRow
	providers []dbq.ListUnsealedProviderKeysRow
	settings  []dbq.ListUnsealedSettingsRow

	sealedAccounts  []dbq.SealHardcoverTokensParams
	sealedProviders []dbq.SealProviderKeyParams
	sealedSettings  []dbq.SealSettingParams
}

func (s *storedRows) ListUnsealedHardcoverTokens(context.Context) ([]dbq.ListUnsealedHardcoverTokensRow, error) {
	return s.accounts, nil
}

func (s *storedRows) SealHardcoverTokens(_ context.Context, a dbq.SealHardcoverTokensParams) (int64, error) {
	s.sealedAccounts = append(s.sealedAccounts, a)
	return 1, nil
}

func (s *storedRows) ListUnsealedProviderKeys(context.Context) ([]dbq.ListUnsealedProviderKeysRow, error) {
	return s.providers, nil
}

func (s *storedRows) SealProviderKey(_ context.Context, a dbq.SealProviderKeyParams) (int64, error) {
	s.sealedProviders = append(s.sealedProviders, a)
	return 1, nil
}

func (s *storedRows) ListUnsealedSettings(context.Context, []string) ([]dbq.ListUnsealedSettingsRow, error) {
	return s.settings, nil
}

func (s *storedRows) SealSetting(_ context.Context, a dbq.SealSettingParams) (int64, error) {
	s.sealedSettings = append(s.sealedSettings, a)
	return 1, nil
}

// Credentials saved before sealing existed are sealed at start, each so that
// the code reading it later opens it, and each written only over the value
// that was read.
func TestCredentialsStoredInTheClearAreSealedAtStart(t *testing.T) {
	k, err := NewKeys(testKey(1))
	if err != nil {
		t.Fatal(err)
	}
	user := pgtype.UUID{Bytes: [16]byte{7}, Valid: true}
	rows := &storedRows{
		accounts:  []dbq.ListUnsealedHardcoverTokensRow{{UserID: user, AccessToken: "pasted-token"}},
		providers: []dbq.ListUnsealedProviderKeysRow{{Code: "googlebooks", ApiKey: "an-api-key"}},
		settings:  []dbq.ListUnsealedSettingsRow{{Key: "email.smtp_password", Value: "hunter2"}},
	}
	n, err := SealStored(context.Background(), rows, k, []string{"email.smtp_password"})
	if err != nil || n != 3 {
		t.Fatalf("SealStored = %d, %v; want 3 sealed", n, err)
	}

	a := rows.sealedAccounts[0]
	access, refresh, err := k.OpenHardcover(db.UUIDString(user), a.AccessToken, a.RefreshToken)
	if err != nil || access != "pasted-token" || refresh != "" || a.WasAccessToken != "pasted-token" {
		t.Errorf("Hardcover pair %+v opens as %q, %q, %v", a, access, refresh, err)
	}
	p := rows.sealedProviders[0]
	if got, err := k.Providers.Open(p.ApiKey, "googlebooks"); err != nil || got != "an-api-key" || p.WasApiKey != "an-api-key" {
		t.Errorf("provider key %+v opens as %q, %v", p, got, err)
	}
	s := rows.sealedSettings[0]
	if got, err := k.Settings.Open(s.Value, "email.smtp_password"); err != nil || got != "hunter2" || s.WasValue != "hunter2" {
		t.Errorf("setting %+v opens as %q, %v", s, got, err)
	}

	// Without a key nothing is touched.
	keyless, _ := NewKeys(nil)
	again := &storedRows{settings: rows.settings}
	if _, err := SealStored(context.Background(), again, keyless, nil); err == nil || len(again.sealedSettings) != 0 {
		t.Errorf("keyless pass = %v, wrote %d", err, len(again.sealedSettings))
	}
}
