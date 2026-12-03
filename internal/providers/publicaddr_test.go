package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A URL FROM A RECORD REACHES THE INTERNET ONLY: a cover or portrait
// URL is a provider user's words, and must not be able to make this server
// fetch something inside the operator's network.

func TestOnlyInternetAddressesArePublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34":      true,
		"2606:2800:220:1::1": true,
		"127.0.0.1":          false,
		"::1":                false,
		"10.0.0.8":           false,
		"172.20.1.1":         false,
		"192.168.1.1":        false,
		"169.254.169.254":    false, // the cloud metadata address
		"fe80::1":            false,
		"fd00::1":            false,
		"100.100.100.100":    false, // CGNAT, and Tailscale
		"0.0.0.0":            false,
		"::":                 false,
		"224.0.0.1":          false,
		"255.255.255.255":    false,
		"::ffff:192.168.1.1": false, // v4-mapped is still the LAN
		"64:ff9b::c0a8:101":  false, // NAT64 of 192.168.1.1
		"2002:c0a8:101::1":   false, // 6to4 of 192.168.1.1
		"198.18.0.1":         false,
		"2001:db8::1":        false,
	} {
		if got := isPublic(netip.MustParseAddr(addr)); got != want {
			t.Errorf("isPublic(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestTheDialerRefusesTheAddressItIsAboutToDial(t *testing.T) {
	for _, address := range []string{"127.0.0.1:80", "[::1]:443", "169.254.169.254:80", "10.1.2.3:8080", "junk"} {
		if err := refuseNonPublic("tcp", address, nil); !errors.Is(err, errNotPublic) {
			t.Errorf("dialling %s: %v, want refused", address, err)
		}
	}
	if err := refuseNonPublic("tcp", "93.184.216.34:443", nil); err != nil {
		t.Errorf("a public address was refused: %v", err)
	}
}

func TestACoverURLOnTheLANIsNeverFetched(t *testing.T) {
	var hits atomic.Int32
	lan := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = rw.Write([]byte("the router's admin page"))
	}))
	t.Cleanup(lan.Close)

	c := &Client{
		Sleep: noWait,
		Q: &fakeQ{providers: map[string]dbq.Provider{
			"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: "https://api.hardcover.app/v1/graphql", TimeoutMs: 2000},
		}},
		// A client that CAN reach the server: the guard must not depend on
		// the caller's transport happening to be unable to.
		HTTP: lan.Client(),
	}
	body, err := c.FetchImage(context.Background(), lan.URL+"/cover.jpg")
	if err == nil || !strings.Contains(err.Error(), errNotPublic.Error()) {
		t.Fatalf("fetching a loopback URL from a record: %q, %v — want it refused as not public", body, err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the LAN server was asked %d times", n)
	}
}

func TestARecordURLMustBeHTTP(t *testing.T) {
	c := &Client{Sleep: noWait, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: "https://api.hardcover.app/v1/graphql", TimeoutMs: 2000},
	}}}
	for _, url := range []string{"file:///etc/passwd", "ftp://example.com/c.jpg", "gopher://example.com/"} {
		if _, err := c.FetchImage(context.Background(), url); err == nil || !strings.Contains(err.Error(), "scheme") {
			t.Errorf("%s: %v, want the scheme refused", url, err)
		}
	}
}

func TestARedirectIsChasedOnlySoFarAndOnlyToHTTP(t *testing.T) {
	check := publicHTTP().CheckRedirect
	to := func(raw string) *http.Request {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	if err := check(to("https://cdn.example.com/c.jpg"), []*http.Request{to("https://example.com/c.jpg")}); err != nil {
		t.Errorf("one ordinary redirect was refused: %v", err)
	}
	if err := check(to("file:///etc/passwd"), []*http.Request{to("https://example.com/c.jpg")}); err == nil {
		t.Error("a redirect to file:// was followed")
	}
	via := []*http.Request{to("https://a.example/"), to("https://b.example/"), to("https://c.example/")}
	if err := check(to("https://d.example/c.jpg"), via); err == nil {
		t.Error("a fourth redirect was followed")
	}
}
