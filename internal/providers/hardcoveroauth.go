package providers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ---------- signing a reader in to Hardcover: the OAuth device grant ----------
//
// Hardcover's docs ask that apps never have a person paste a token. The
// device grant (RFC 8628) is the OAuth flow that fits a self-hosted server:
// it needs no redirect back to us, so no fixed https address. The reader is
// shown a short code, enters it at hardcover.app/link, approves, and we get
// an access token (a week) and a refresh token (six months) for them.
//
// The client is a public one ("Mobile, desktop, or CLI"): a client id, no
// secret. The operator registers it once; its id is the hardcover.client_id
// setting.
//
// Endpoints live beside the GraphQL one, at /oauth2/* on the same host
// (published at /.well-known/oauth-authorization-server),
// so they are derived from the provider row's address rather than written
// down twice.
//
// REFRESH TOKENS ROTATE ON EVERY USE and a reused one revokes the whole chain.
// This package only makes the call; storing the new pair before anything else
// uses it is the caller's (internal/hcsync.Tokens).

// HardcoverScopes are what a reader is asked to allow: who they are, the
// catalogue, and reading and writing their own library.
const HardcoverScopes = "read:me:content read:catalog read:library write:library"

// HardcoverExtraScopes are asked for beside HardcoverScopes and not required:
// a review sent with a rating and the reader's reading goal.
// A grant without them still links — losing sync over an extra would be the
// wrong trade — and those two features say what is missing.
const HardcoverExtraScopes = "read:goals write:reviews"

// HardcoverGrantAllows is whether a grant covers one scope. An empty grant is
// a pasted token, whose scope Hardcover does not tell us; it is assumed to
// allow, and a refusal says otherwise.
func HardcoverGrantAllows(granted, scope string) bool {
	if strings.TrimSpace(granted) == "" {
		return true
	}
	return grantCovers(strings.Fields(granted), scope)
}

// grantCovers is the scope rule: "all" covers everything, and a parent scope
// covers its children — read:library covers read:library:private.
func grantCovers(have []string, want string) bool {
	for _, s := range have {
		if s == want || s == "all" || strings.HasPrefix(want, s+":") {
			return true
		}
	}
	return false
}

// HardcoverDevice is a started sign-in: what to show the reader, and what to
// ask Hardcover with.
type HardcoverDevice struct {
	DeviceCode              string
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               time.Duration
	Interval                time.Duration
}

// HardcoverTokens is a token pair Hardcover issued.
type HardcoverTokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    time.Duration
	// Scope is what the reader actually granted, space-separated, when
	// Hardcover says. The app's registered scopes cap it, so it can be less
	// than was asked for.
	Scope string
}

// Device grant outcomes a poll can have short of tokens.
var (
	// ErrHardcoverPending is "not yet": the reader has not entered the code.
	ErrHardcoverPending = errors.New("hardcover sign-in not approved yet")
	// ErrHardcoverSlowDown is "not yet, and ask less often".
	ErrHardcoverSlowDown = errors.New("hardcover asked us to poll more slowly")
	// ErrHardcoverDenied is the reader saying no.
	ErrHardcoverDenied = errors.New("hardcover sign-in was declined")
	// ErrHardcoverExpired is the code running out before it was entered.
	ErrHardcoverExpired = errors.New("hardcover sign-in code expired")
)

// HardcoverDeviceStart asks Hardcover for a code for a reader to enter, with
// the extra scopes when the app may ask for them and without when it may not:
// an app not yet given the extras still signs readers in.
func (c *Client) HardcoverDeviceStart(ctx context.Context, clientID string) (HardcoverDevice, error) {
	d, err := c.hardcoverDeviceStartScoped(ctx, clientID, HardcoverScopes+" "+HardcoverExtraScopes)
	var appErr *HardcoverAppError
	if errors.As(err, &appErr) && appErr.Code == "invalid_scope" {
		return c.hardcoverDeviceStartScoped(ctx, clientID, HardcoverScopes)
	}
	return d, err
}

func (c *Client) hardcoverDeviceStartScoped(ctx context.Context, clientID, scope string) (HardcoverDevice, error) {
	var r struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
	}
	if err := c.hardcoverOAuth(ctx, "device", url.Values{
		"client_id": {clientID}, "scope": {scope},
	}, &r); err != nil {
		return HardcoverDevice{}, err
	}
	if r.DeviceCode == "" || r.UserCode == "" || r.VerificationURI == "" {
		return HardcoverDevice{}, fmt.Errorf("%w: hardcover: device answer was missing its code", ErrUnreachable)
	}
	d := HardcoverDevice{
		DeviceCode: r.DeviceCode, UserCode: r.UserCode,
		VerificationURI: r.VerificationURI, VerificationURIComplete: r.VerificationURIComplete,
		ExpiresIn: time.Duration(r.ExpiresIn) * time.Second, Interval: time.Duration(r.Interval) * time.Second,
	}
	if d.ExpiresIn <= 0 {
		d.ExpiresIn = 15 * time.Minute
	}
	if d.Interval <= 0 {
		d.Interval = 5 * time.Second
	}
	return d, nil
}

// HardcoverDevicePoll asks once whether the reader has approved. Short of
// tokens it answers ErrHardcoverPending, ErrHardcoverSlowDown,
// ErrHardcoverDenied or ErrHardcoverExpired.
func (c *Client) HardcoverDevicePoll(ctx context.Context, clientID, deviceCode string) (HardcoverTokens, error) {
	return c.hardcoverTokenCall(ctx, url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
		"client_id":   {clientID},
	})
}

// HardcoverRefresh spends a refresh token for a new pair. A refused refresh
// token is ErrHardcoverRefused: the reader signs in again.
func (c *Client) HardcoverRefresh(ctx context.Context, clientID, refreshToken string) (HardcoverTokens, error) {
	t, err := c.hardcoverTokenCall(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	})
	if errors.Is(err, ErrHardcoverDenied) || errors.Is(err, ErrHardcoverExpired) {
		return t, fmt.Errorf("%w: %v", ErrHardcoverRefused, err)
	}
	return t, err
}

// HardcoverRevoke tells Hardcover a reader signed out here. Best effort: the
// token is forgotten here either way.
func (c *Client) HardcoverRevoke(ctx context.Context, clientID, refreshToken string) error {
	return c.hardcoverOAuth(ctx, "revoke", url.Values{
		"token": {refreshToken}, "token_type_hint": {"refresh_token"}, "client_id": {clientID},
	}, nil)
}

func (c *Client) hardcoverTokenCall(ctx context.Context, form url.Values) (HardcoverTokens, error) {
	var r struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Scope        string `json:"scope"`
	}
	if err := c.hardcoverOAuth(ctx, "token", form, &r); err != nil {
		return HardcoverTokens{}, err
	}
	if r.AccessToken == "" {
		return HardcoverTokens{}, fmt.Errorf("%w: hardcover: token answer had no access token", ErrUnreachable)
	}
	t := HardcoverTokens{AccessToken: r.AccessToken, RefreshToken: r.RefreshToken,
		ExpiresIn: time.Duration(r.ExpiresIn) * time.Second, Scope: r.Scope}
	if t.ExpiresIn <= 0 {
		t.ExpiresIn = 7 * 24 * time.Hour
	}
	return t, nil
}

// hardcoverOAuth posts a form to one of Hardcover's /oauth2 endpoints and
// decodes a 2xx answer into out. An OAuth error body becomes one of this
// file's errors.
func (c *Client) hardcoverOAuth(ctx context.Context, endpoint string, form url.Values, out any) error {
	p, err := c.Q.GetProvider(ctx, "hardcover")
	if err != nil || !p.Enabled || p.BaseUrl == "" {
		return ErrUnconfigured
	}
	base, err := url.Parse(p.BaseUrl)
	if err != nil || base.Host == "" {
		return fmt.Errorf("%w: hardcover address %q", ErrUnconfigured, p.BaseUrl)
	}
	target := base.Scheme + "://" + base.Host + "/oauth2/" + endpoint

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(max(p.TimeoutMs, 1000))*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build hardcover oauth request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.sendAsReader(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: hardcover: read body: %v", ErrUnreachable, err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out == nil || len(body) == 0 {
			return nil
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("%w: hardcover: decode: %v", ErrUnreachable, err)
		}
		return nil
	}
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &e)
	switch e.Error {
	case "authorization_pending":
		return ErrHardcoverPending
	case "slow_down":
		return ErrHardcoverSlowDown
	case "access_denied":
		return ErrHardcoverDenied
	case "expired_token":
		return ErrHardcoverExpired
	case "invalid_grant", "invalid_token":
		return fmt.Errorf("%w: %s", ErrHardcoverRefused, cmp.Or(e.Description, e.Error))
	case "invalid_client", "unauthorized_client", "unsupported_grant_type", "invalid_scope":
		// The app's registration is wrong, not the reader's doing.
		return &HardcoverAppError{Code: e.Error, Description: e.Description}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return c.readerRest(resp.Header)
	}
	if resp.StatusCode >= 500 {
		return c.restingAfter(req.URL.Host, fmt.Errorf("%w: hardcover: HTTP %d", ErrUnreachable, resp.StatusCode))
	}
	return fmt.Errorf("hardcover oauth: HTTP %d %s", resp.StatusCode, cmp.Or(e.Description, e.Error))
}

// ErrHardcoverAppRefused is Hardcover refusing this server's app itself: a
// wrong client id, a client type without the device grant, or scopes the app
// was not registered for. The operator's to fix in settings.
var ErrHardcoverAppRefused = errors.New("hardcover refused this server's app")

// HardcoverAppError is Hardcover refusing the app, with its OAuth error code,
// so a check can say which of those it was. It is ErrHardcoverAppRefused.
type HardcoverAppError struct {
	Code        string
	Description string
}

func (e *HardcoverAppError) Error() string {
	return fmt.Sprintf("%v: %s", ErrHardcoverAppRefused, cmp.Or(e.Description, e.Code))
}

func (e *HardcoverAppError) Unwrap() error { return ErrHardcoverAppRefused }

// MissingHardcoverScopes is which of the scopes Librarian asks for a grant
// lacks. Nil when the grant does not say (Hardcover need not), since then
// there is nothing to compare.
func MissingHardcoverScopes(granted string) []string {
	if strings.TrimSpace(granted) == "" {
		return nil
	}
	have := strings.Fields(granted)
	var missing []string
	for _, want := range strings.Fields(HardcoverScopes) {
		if !grantCovers(have, want) {
			missing = append(missing, want)
		}
	}
	return missing
}

// HardcoverAppCheck is what testing this server's app found.
type HardcoverAppCheck struct {
	OK bool
	// Problem is what is wrong, said for the person who can fix it.
	Problem string
	// Refused is the scopes Hardcover would not let the app ask for, when
	// that was the problem.
	Refused []string
	// ExtrasRefused is the extra scopes the app may not ask for: it signs
	// readers in, without reviews or goals until they are ticked.
	ExtrasRefused []string
}

// HardcoverCheckApp tests this server's app the way a reader's sign-in
// starts, without a reader: Hardcover is asked for a device code. That tells
// whether the client id exists, whether the app allows the device grant, and
// whether it may ask for Librarian's scopes. The code is never shown to
// anyone and runs out by itself.
//
// It cannot tell everything. Hardcover may quietly grant fewer scopes than
// asked rather than refuse, which only a reader's approval shows — so the
// sign-in checks what was granted too (MissingHardcoverScopes).
func (c *Client) HardcoverCheckApp(ctx context.Context, clientID string) (HardcoverAppCheck, error) {
	_, err := c.hardcoverDeviceStartScoped(ctx, clientID, HardcoverScopes+" "+HardcoverExtraScopes)
	var appErr *HardcoverAppError
	if errors.As(err, &appErr) && appErr.Code == "invalid_scope" {
		// Without the extras, the app may still sign readers in.
		if _, err = c.hardcoverDeviceStartScoped(ctx, clientID, HardcoverScopes); err == nil {
			return HardcoverAppCheck{OK: true, ExtrasRefused: c.refusedScopes(ctx, clientID, HardcoverExtraScopes)}, nil
		}
	}
	switch {
	case err == nil:
		return HardcoverAppCheck{OK: true}, nil
	case !errors.As(err, &appErr):
		return HardcoverAppCheck{}, err
	}
	switch appErr.Code {
	case "invalid_client":
		return HardcoverAppCheck{Problem: "Hardcover doesn't know this client ID. Copy it again from the app's page on Hardcover."}, nil
	case "unauthorized_client", "unsupported_grant_type":
		return HardcoverAppCheck{Problem: "The app doesn't allow signing in with a code. On the app's page on Hardcover, tick \"Device Authorization Grant\" under Grant types."}, nil
	case "invalid_scope":
		refused := c.refusedScopes(ctx, clientID, HardcoverScopes)
		return HardcoverAppCheck{Refused: refused,
			Problem: "The app isn't allowed to ask for everything Fabled Librarian needs. Tick these under \"Scopes this app may request\" on the app's page on Hardcover: " +
				strings.Join(refused, ", ") + "."}, nil
	}
	return HardcoverAppCheck{Problem: "Hardcover refused the app: " + cmp.Or(appErr.Description, appErr.Code)}, nil
}

// refusedScopes asks for each scope alone, to name the ones the app may not
// ask for.
func (c *Client) refusedScopes(ctx context.Context, clientID, scopes string) []string {
	var refused []string
	for _, scope := range strings.Fields(scopes) {
		if _, err := c.hardcoverDeviceStartScoped(ctx, clientID, scope); err != nil {
			var e *HardcoverAppError
			if errors.As(err, &e) && e.Code == "invalid_scope" {
				refused = append(refused, scope)
			}
		}
	}
	return refused
}
