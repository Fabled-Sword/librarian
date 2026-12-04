package auth

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// fromProxy is a request as it reaches the server: opened by peer, carrying
// whatever X-Forwarded-For copies the proxies (and the client) wrote.
func fromProxy(peer string, xff ...string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	r.RemoteAddr = peer
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestClientAddrBelievesOnlyTheTrustedHops(t *testing.T) {
	const traefik = "10.0.0.2:41234"
	cases := []struct {
		name string
		hops int
		r    *http.Request
		want string
	}{
		{
			// The guesser writes their own X-Forwarded-For; Traefik appends
			// the address it really saw. One hop believed: the real one.
			name: "one hop ignores what the client wrote",
			hops: 1,
			r:    fromProxy(traefik, "1.1.1.1, 2.2.2.2, 203.0.113.7"),
			want: "203.0.113.7",
		},
		{
			// Cloudflare appends the client; Traefik appends Cloudflare's edge.
			name: "two hops is the client behind Cloudflare",
			hops: 2,
			r:    fromProxy(traefik, "6.6.6.6, 203.0.113.7, 172.68.1.1"),
			want: "203.0.113.7",
		},
		{
			name: "two copies of the header are one chain, in order",
			hops: 2,
			r:    fromProxy(traefik, "6.6.6.6", "203.0.113.7, 172.68.1.1"),
			want: "203.0.113.7",
		},
		{
			name: "no hops: the header is anyone's, so the peer",
			hops: 0,
			r:    fromProxy("198.51.100.9:5000", "203.0.113.7"),
			want: "198.51.100.9",
		},
		{
			// The LAN's road to Traefik, beside the internet's through
			// Cloudflare (PX.8): Traefik's own entry, as one hop reads it,
			// not Traefik's address for every person on the LAN.
			name: "a chain shorter than the count is what the nearest proxy saw",
			hops: 2,
			r:    fromProxy(traefik, "192.168.0.9"),
			want: "192.168.0.9",
		},
		{
			// Two proxies on a road counted for three: the first proxy
			// dropped anything the client wrote, so the leftmost entry is
			// what it saw. "The nearest entry" would answer 203.0.113.7,
			// the first proxy's own address, for everyone on this road.
			name: "a short chain is read at the first proxy's entry",
			hops: 3,
			r:    fromProxy(traefik, "198.51.100.20, 203.0.113.7"),
			want: "198.51.100.20",
		},
		{
			name: "junk where the client should be is the peer",
			hops: 1,
			r:    fromProxy(traefik, "203.0.113.7, not-an-address"),
			want: "10.0.0.2",
		},
		{
			name: "no header at all is the peer",
			hops: 1,
			r:    fromProxy(traefik),
			want: "10.0.0.2",
		},
		{
			name: "an entry with a port is its address",
			hops: 1,
			r:    fromProxy(traefik, "[2001:db8::7]:4711"),
			want: "2001:db8::7",
		},
		{
			name: "v4 spelled as v6 is one client, not two",
			hops: 1,
			r:    fromProxy(traefik, "::ffff:203.0.113.7"),
			want: "203.0.113.7",
		},
		{
			// One bucket for everybody is the failure this exists
			// to prevent, so a peer with no port must still come back whole.
			name: "a peer without a port is kept whole",
			hops: 0,
			r:    fromProxy("192.0.2.4"),
			want: "192.0.2.4",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := clientAddr(c.r, c.hops); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestHTTPSIsATrustedProxysWord(t *testing.T) {
	proto := func(v string) *http.Request {
		r := fromProxy("10.0.0.2:41234")
		r.Header.Set("X-Forwarded-Proto", v)
		return r
	}
	if viaHTTPS(proto("https"), 0) {
		t.Error("with no hops trusted, a client's X-Forwarded-Proto turned HTTPS on")
	}
	if !viaHTTPS(proto("https"), 1) {
		t.Error("the trusted proxy's X-Forwarded-Proto: https was ignored")
	}
	if viaHTTPS(proto("http"), 1) {
		t.Error("X-Forwarded-Proto: http was taken as HTTPS")
	}
	// The nearest proxy's word is the last one.
	if viaHTTPS(proto("https, http"), 1) {
		t.Error("an earlier https outweighed the nearest proxy's http")
	}
	// Two hops: Cloudflare's word about the client, not the "http" Traefik
	// appends for the plain hop from Cloudflare to it.
	if !viaHTTPS(proto("https, http"), 2) {
		t.Error("at two hops, the nearest proxy's http outweighed the client's https")
	}
	// The LAN's shorter road reaches Traefik directly: its one entry is read.
	if !viaHTTPS(proto("https"), 2) {
		t.Error("at two hops, a one-entry https was not taken as HTTPS")
	}
	// What a client writes left of the trusted entries is never read.
	if viaHTTPS(proto("https, http, http"), 2) {
		t.Error("an https left of the trusted hops was believed")
	}
	if viaHTTPS(fromProxy("10.0.0.2:41234"), 1) {
		t.Error("a plain request was taken as HTTPS")
	}
	direct := fromProxy("198.51.100.9:5000")
	direct.TLS = &tls.ConnectionState{}
	if !viaHTTPS(direct, 0) {
		t.Error("TLS on the connection itself was not HTTPS")
	}
}

func TestInviteURLTrustsOnlyATrustedProxysHost(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/invites", nil)
	r.Host = "internal:8080"
	r.Header.Set("X-Forwarded-Host", "library.example.com")
	r.Header.Set("X-Forwarded-Proto", "https")

	if got, want := inviteURL(r, 1, "", "TOKEN"), "https://library.example.com/register?invite=TOKEN"; got != want {
		t.Errorf("one hop: got %q, want %q — an invite naming the internal host is one nobody can open", got, want)
	}
	if got, want := inviteURL(r, 0, "", "TOKEN"), "http://internal:8080/register?invite=TOKEN"; got != want {
		t.Errorf("no hops: got %q, want %q — an untrusted header chose where the link goes", got, want)
	}

	r.Header.Set("X-Forwarded-Host", "evil.example/@library.example.com")
	if got, want := inviteURL(r, 1, "", "TOKEN"), "https://internal:8080/register?invite=TOKEN"; got != want {
		t.Errorf("a host with a path in it: got %q, want %q", got, want)
	}
}

// A configured public address decides the link, whatever the request says:
// it is the one an email may carry.
func TestAConfiguredPublicAddressDecidesTheInviteLink(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/invites", nil)
	r.Host = "internal:8080"
	r.Header.Set("X-Forwarded-Host", "elsewhere.example")
	if got, want := inviteURL(r, 1, "https://library.example.com", "TOKEN"), "https://library.example.com/register?invite=TOKEN"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Only an address people outside can reach is learned as the public one: over
// HTTPS by a trusted proxy's word, at a name, not a LAN address.
func TestOnlyAnOutsideAddressIsTakenAsPublic(t *testing.T) {
	req := func(host, proto string) *http.Request {
		r := fromProxy("10.0.0.2:41234")
		r.Host = "app:8080"
		r.Header.Set("X-Forwarded-Host", host)
		r.Header.Set("X-Forwarded-Proto", proto)
		return r
	}
	if got, ok := observedPublicURL(req("Library.Example.com", "https"), 1); !ok || got != "https://library.example.com" {
		t.Errorf("a public name over https = %q %v", got, ok)
	}
	if got, ok := observedPublicURL(req("library.example.com:8443", "https"), 1); !ok || got != "https://library.example.com:8443" {
		t.Errorf("a public name with a port = %q %v", got, ok)
	}
	for _, tc := range []struct {
		host, proto string
		hops        int
	}{
		{"library.example.com", "http", 1},  // plain http: a LAN visit
		{"library.example.com", "https", 0}, // nobody's word is believed
		{"192.168.1.20:8080", "https", 1},   // a LAN address
		{"127.0.0.1", "https", 1},           // this machine
		{"librarian.internal", "https", 1},  // a name only home resolves
		{"nas.local", "https", 1},           // mDNS
		{"librarian", "https", 1},           // a bare name
	} {
		if got, ok := observedPublicURL(req(tc.host, tc.proto), tc.hops); ok {
			t.Errorf("%s over %s with %d hops was taken as public: %q", tc.host, tc.proto, tc.hops, got)
		}
	}
}

func TestTheChainReadsLeftToRightForTheAdmin(t *testing.T) {
	r := fromProxy("10.0.0.2:41234", "203.0.113.7", "172.68.1.1")
	if got, want := xffChain(r), []string{"172.68.1.1", "203.0.113.7"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v (right to left)", got, want)
	}
}
