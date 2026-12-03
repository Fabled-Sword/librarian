package providers

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// AN IMAGE URL IS SOMEBODY ELSE'S WORDS. Every other provider call
// goes to a base URL the admin typed into Settings; a cover or a portrait goes
// wherever a provider's record says it lives. Hardcover's records are edited
// by its users, so "http://192.168.1.1/admin" or "http://169.254.169.254/" is
// one edit away from being fetched by this server, from inside the operator's
// network, the moment somebody opens a book page — and the bytes it answered
// would be stored and served back as a cover.
//
// So a fetch of a URL that came from a record may reach public addresses only.
// The check is on the address actually DIALLED, in the dialer's Control hook,
// not on the hostname: a name that resolves to a public address when checked
// and a private one when fetched (DNS rebinding), and a public host that
// redirects to a private one, are both caught by the same line, because each
// is a new dial.
//
// The providers' own base URLs are NOT behind this: the admin names them, and
// one may be meant to be on the LAN.

// errNotPublic is a dial refused because the address is not on the internet.
var errNotPublic = errors.New("not a public address")

// notPublic are ranges IsGlobalUnicast admits that are not the internet, or
// that lead back into a private network by translation.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),  // carrier-grade NAT, and Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),  // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),    // reserved
	netip.MustParsePrefix("64:ff9b::/96"),   // NAT64, which reaches any v4
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64
	netip.MustParsePrefix("2002::/16"),      // 6to4, which embeds a v4
	netip.MustParsePrefix("2001::/32"),      // Teredo, likewise
	netip.MustParsePrefix("100::/64"),       // discard-only
	netip.MustParsePrefix("2001:db8::/32"),  // documentation
	netip.MustParsePrefix("fec0::/10"),      // deprecated site-local
}

// isPublic says whether an address is somewhere on the internet: not
// loopback, private, link-local (the cloud metadata address is), multicast,
// unspecified, or one of the ranges above.
func isPublic(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// refuseNonPublic is a net.Dialer Control hook: it runs after the name is
// resolved and before the connection is made, with the address about to be
// dialled.
func refuseNonPublic(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", errNotPublic, address)
	}
	if !isPublic(ap.Addr()) {
		return fmt.Errorf("%w: %s", errNotPublic, ap.Addr())
	}
	return nil
}

// maxImageRedirects bounds how far a picture may be chased. Image CDNs
// redirect once, sometimes twice.
const maxImageRedirects = 3

// publicHTTP is the client for URLs that came from a record.
//
// Its own transport rather than a wrapper around c.HTTP: the guard lives in
// the dialer, and a caller-supplied client's dialer is not ours to change.
// NO PROXY FROM THE ENVIRONMENT, on purpose — through a proxy the address
// dialled is the proxy's, and the guard would be checking the wrong thing.
func publicHTTP() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   refuseNonPublic,
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxImageRedirects {
				return fmt.Errorf("more than %d redirects", maxImageRedirects)
			}
			return publicScheme(req)
		},
	}
}

// publicScheme refuses anything but http and https, for the first URL and for
// every redirect.
func publicScheme(req *http.Request) error {
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("%w: scheme %q", errNotPublic, req.URL.Scheme)
	}
	return nil
}
