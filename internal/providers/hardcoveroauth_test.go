package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// The device grant against a stand-in for Hardcover's /oauth2 endpoints, in
// the shapes its docs publish: form posts, the RFC 8628 error words,
// and endpoints on the GraphQL host.
func TestHardcoverDeviceGrant(t *testing.T) {
	var forms []url.Values
	var paths []string
	tokenAnswer := func(rw http.ResponseWriter) {
		rw.WriteHeader(400)
		_, _ = rw.Write([]byte(`{"error":"authorization_pending"}`))
	}
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		forms = append(forms, r.PostForm)
		paths = append(paths, r.URL.Path)
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Errorf("content type %q", ct)
		}
		switch r.URL.Path {
		case "/oauth2/device":
			_, _ = rw.Write([]byte(`{"device_code":"dev-1","user_code":"WDJB-MJHT","verification_uri":"https://hardcover.app/link",
				"verification_uri_complete":"https://hardcover.app/link?code=WDJB-MJHT","expires_in":900,"interval":5}`))
		case "/oauth2/token":
			tokenAnswer(rw)
		case "/oauth2/revoke":
			rw.WriteHeader(200)
		default:
			rw.WriteHeader(404)
		}
	}))
	t.Cleanup(hc.Close)
	c := &Client{Sleep: noWait, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL + "/v1/graphql", TimeoutMs: 2000},
	}}}
	ctx := context.Background()

	d, err := c.HardcoverDeviceStart(ctx, "client-1")
	if err != nil || d.DeviceCode != "dev-1" || d.UserCode != "WDJB-MJHT" || d.Interval != 5*time.Second ||
		d.ExpiresIn != 15*time.Minute || d.VerificationURIComplete == "" {
		t.Fatalf("start = %+v, %v", d, err)
	}
	if paths[0] != "/oauth2/device" || forms[0].Get("client_id") != "client-1" || forms[0].Get("scope") != HardcoverScopes+" "+HardcoverExtraScopes {
		t.Errorf("start asked %s with %v", paths[0], forms[0])
	}

	for _, c2 := range []struct {
		body string
		want error
	}{
		{`{"error":"authorization_pending"}`, ErrHardcoverPending},
		{`{"error":"slow_down"}`, ErrHardcoverSlowDown},
		{`{"error":"access_denied"}`, ErrHardcoverDenied},
		{`{"error":"expired_token"}`, ErrHardcoverExpired},
		{`{"error":"invalid_client","error_description":"unknown client"}`, ErrHardcoverAppRefused},
	} {
		body := c2.body
		tokenAnswer = func(rw http.ResponseWriter) { rw.WriteHeader(400); _, _ = rw.Write([]byte(body)) }
		if _, err := c.HardcoverDevicePoll(ctx, "client-1", "dev-1"); !errors.Is(err, c2.want) {
			t.Errorf("%s: %v, want %v", body, err, c2.want)
		}
	}
	last := forms[len(forms)-1]
	if last.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" || last.Get("device_code") != "dev-1" {
		t.Errorf("poll form = %v", last)
	}

	tokenAnswer = func(rw http.ResponseWriter) {
		_, _ = rw.Write([]byte(`{"access_token":"hc_at_1","refresh_token":"hc_rt_1","expires_in":604800,"token_type":"Bearer"}`))
	}
	tok, err := c.HardcoverDevicePoll(ctx, "client-1", "dev-1")
	if err != nil || tok.AccessToken != "hc_at_1" || tok.RefreshToken != "hc_rt_1" || tok.ExpiresIn != 7*24*time.Hour {
		t.Fatalf("approved = %+v, %v", tok, err)
	}

	// A refresh spends the refresh token; a spent or revoked one is a refusal
	// the reader fixes by signing in again.
	if _, err := c.HardcoverRefresh(ctx, "client-1", "hc_rt_1"); err != nil {
		t.Errorf("refresh: %v", err)
	}
	last = forms[len(forms)-1]
	if last.Get("grant_type") != "refresh_token" || last.Get("refresh_token") != "hc_rt_1" {
		t.Errorf("refresh form = %v", last)
	}
	tokenAnswer = func(rw http.ResponseWriter) {
		rw.WriteHeader(400)
		_, _ = rw.Write([]byte(`{"error":"invalid_grant"}`))
	}
	if _, err := c.HardcoverRefresh(ctx, "client-1", "hc_rt_old"); !errors.Is(err, ErrHardcoverRefused) {
		t.Errorf("spent refresh token = %v, want ErrHardcoverRefused", err)
	}

	if err := c.HardcoverRevoke(ctx, "client-1", "hc_rt_1"); err != nil || paths[len(paths)-1] != "/oauth2/revoke" {
		t.Errorf("revoke: %v at %s", err, paths[len(paths)-1])
	}
}

// What a grant lacks, read from Hardcover's space-separated scope: parents
// cover their children, "all" covers everything, and no scope said is
// nothing to compare.
func TestMissingHardcoverScopes(t *testing.T) {
	for granted, want := range map[string]string{
		"": "[]",
		"read:me:content read:catalog read:library write:library": "[]",
		"all": "[]",
		"read:me read:catalog read:library write:library":         "[]",
		"read:me:content read:catalog read:library":               "[write:library]",
		"read:me:content read:catalog:search read:library:public": "[read:catalog read:library write:library]",
	} {
		if got := fmt.Sprint(MissingHardcoverScopes(granted)); got != want {
			t.Errorf("%q: missing %s, want %s", granted, got, want)
		}
	}
}

// Testing the app without a reader: each way Hardcover can refuse it comes
// back as what to fix, and a refused scope list is narrowed to the scopes
// the app is actually missing.
func TestHardcoverCheckApp(t *testing.T) {
	allowed := map[string]bool{"read:me:content": true, "read:catalog": true, "read:library": true}
	answer := "scopes"
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch answer {
		case "client":
			rw.WriteHeader(401)
			_, _ = rw.Write([]byte(`{"error":"invalid_client"}`))
			return
		case "grant":
			rw.WriteHeader(400)
			_, _ = rw.Write([]byte(`{"error":"unauthorized_client"}`))
			return
		}
		for _, s := range strings.Fields(r.PostForm.Get("scope")) {
			if !allowed[s] {
				rw.WriteHeader(400)
				_, _ = rw.Write([]byte(`{"error":"invalid_scope"}`))
				return
			}
		}
		_, _ = rw.Write([]byte(`{"device_code":"d","user_code":"U","verification_uri":"https://hardcover.app/link","expires_in":900,"interval":5}`))
	}))
	t.Cleanup(hc.Close)
	c := &Client{Sleep: noWait, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL + "/v1/graphql", TimeoutMs: 2000},
	}}}
	ctx := context.Background()

	got, err := c.HardcoverCheckApp(ctx, "client-1")
	if err != nil || got.OK || fmt.Sprint(got.Refused) != "[write:library]" || !strings.Contains(got.Problem, "write:library") {
		t.Errorf("missing a scope = %+v, %v", got, err)
	}
	allowed["write:library"] = true
	// The extras are not required: without them the app signs readers in,
	// and the check names what reviews and goals are waiting for.
	if got, err := c.HardcoverCheckApp(ctx, "client-1"); err != nil || !got.OK ||
		fmt.Sprint(got.ExtrasRefused) != "[read:goals write:reviews]" {
		t.Errorf("without the extras = %+v, %v", got, err)
	}
	if d, err := c.HardcoverDeviceStart(ctx, "client-1"); err != nil || d.DeviceCode == "" {
		t.Errorf("a sign-in without the extras = %+v, %v", d, err)
	}
	allowed["read:goals"], allowed["write:reviews"] = true, true
	if got, err := c.HardcoverCheckApp(ctx, "client-1"); err != nil || !got.OK || len(got.ExtrasRefused) != 0 {
		t.Errorf("all allowed = %+v, %v", got, err)
	}
	answer = "client"
	if got, _ := c.HardcoverCheckApp(ctx, "nope"); got.OK || !strings.Contains(got.Problem, "doesn't know this client ID") {
		t.Errorf("unknown client = %+v", got)
	}
	answer = "grant"
	if got, _ := c.HardcoverCheckApp(ctx, "client-1"); got.OK || !strings.Contains(got.Problem, "Device Authorization Grant") {
		t.Errorf("no device grant = %+v", got)
	}
}

// A grant allows a scope it names, a parent of it, or "all"; a pasted token,
// whose grant Hardcover does not say, is assumed to.
func TestHardcoverGrantAllows(t *testing.T) {
	for _, c := range []struct {
		granted, scope string
		want           bool
	}{
		{"read:me read:library write:library write:reviews", "write:reviews", true},
		{"read:me read:library write:library", "write:reviews", false},
		{"all", "read:goals", true},
		{"read", "read:goals", true},
		{"", "read:goals", true},
	} {
		if got := HardcoverGrantAllows(c.granted, c.scope); got != c.want {
			t.Errorf("%q allows %s = %v, want %v", c.granted, c.scope, got, c.want)
		}
	}
}
