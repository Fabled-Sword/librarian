package auth

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// WHERE A REQUEST CAME FROM, behind the operator's proxies.
//
// Librarian never terminates TLS itself, so on a real deployment every
// connection arrives from a proxy — Traefik, and sometimes Cloudflare in front
// of it. What the proxies say about the client is in X-Forwarded-For, and how
// much of that to believe is a COUNT of trusted hops, set in Settings: one
// behind a single proxy, two behind something like Cloudflare in front of it.
//
// Each proxy APPENDS the address it was reached from, so the right-hand end of
// the chain is written by proxies we trust and the left-hand end by whoever
// sent the request. With N trusted hops the client is the Nth entry from the
// right; anything further left is the client's own words and is never read.
//
// This replaces chi's RealIP, which took the LEFT-most entry — or
// True-Client-IP, or X-Real-IP — from anyone, so a guesser could give every
// attempt a fresh address and never meet the login limit (chi deprecates it
// for exactly that: GHSA-3fxj-6jh8-hvhx).
//
// A hop count is only as good as the network: it assumes nothing reaches the
// port except through those proxies. Settings → People shows the address the
// server sees for the admin's own request, which is how a wrong count shows
// itself before it matters.

// proxyHops is the trusted hop count. Read per call, as every setting is:
// only on human-scale events — a sign-in, an invite, a cookie — never per
// request.
func (s *Service) proxyHops(ctx context.Context) int {
	if s.settings == nil {
		return 1 // a service built for a routing test, with no store
	}
	n, err := s.settings.Int(ctx, settings.KeyTrustedProxyHops)
	if err != nil {
		// The documented default, which is right for the deployment this
		// service is built for: one proxy in front.
		s.logger.Warn("auth: could not read the trusted proxy hops; assuming 1", "err", err)
		return 1
	}
	return n
}

// publicURL is the address the operator says people reach this server at, with
// no trailing slash, or "" when none is set.
func (s *Service) publicURL(ctx context.Context) string {
	if s.settings == nil {
		return ""
	}
	v, err := s.settings.Get(ctx, settings.KeyPublicURL)
	if err != nil {
		s.logger.Warn("auth: could not read the public address", "err", err)
		return ""
	}
	return strings.TrimRight(v, "/")
}

// learnPublicURL fills in the public address from an admin's own visit, when
// none is set, so an admin sets it only to change it. Asked on every load of
// the app (from /me); it writes once.
//
// Learned only from what cannot be steered by a stranger: a browser session,
// not a token — a read-only token must never write a setting — of an admin,
// over HTTPS through a trusted proxy (the proxy's word, never
// assumed), at a name people outside can reach. A stranger's request never
// gets this far, and an admin's browser names the address the admin opened.
func (s *Service) learnPublicURL(r *http.Request, user dbq.User) {
	if s.settings == nil || !user.IsAdmin {
		return
	}
	if cred, ok := CredentialFrom(r.Context()); !ok || cred.Kind != "session" {
		return
	}
	if s.publicURL(r.Context()) != "" {
		return
	}
	addr, ok := observedPublicURL(r, s.proxyHops(r.Context()))
	if !ok {
		return
	}
	if err := s.settings.Set(r.Context(), settings.KeyPublicURL, addr, user.ID); err != nil {
		s.logger.Warn("auth: could not record the public address", "address", addr, "err", err)
		return
	}
	s.logger.Info("auth: learned this server's public address from an admin's visit",
		"address", addr, "admin", user.Username)
}

// observedPublicURL is the address a request was made to, when it is one
// people outside can reach: over HTTPS through a trusted proxy, at a name
// rather than a local one. A LAN address would make every emailed link one
// nobody away from home can open.
func observedPublicURL(r *http.Request, hops int) (string, bool) {
	if hops <= 0 || !viaHTTPS(r, hops) {
		return "", false
	}
	host := strings.ToLower(publicHost(r, hops))
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	if ip, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
		if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return "", false
		}
	} else if !strings.Contains(name, ".") || localSuffix(name) {
		return "", false
	}
	return "https://" + host, true
}

// localSuffix is a name only a home network resolves.
func localSuffix(name string) bool {
	for _, suffix := range []string{".local", ".lan", ".home", ".internal", ".localdomain", ".home.arpa"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// ClientAddr is where the request came from, by the trusted hop count.
func (s *Service) ClientAddr(r *http.Request) string {
	return clientAddr(r, s.proxyHops(r.Context()))
}

// HTTPS reports whether the request reached the first trusted proxy over
// HTTPS. It switches HTTPS-only behaviour on (the Secure flag,
// HSTS), and never forces anything.
func (s *Service) HTTPS(r *http.Request) bool {
	return viaHTTPS(r, s.proxyHops(r.Context()))
}

// markHTTPS tells the browser to keep to HTTPS here for a year — only on a
// request that came over HTTPS. Plain
// HTTP on a LAN is never told anything.
//
// Sent from sign-in, registration and /api/auth/me rather than from a
// middleware on every response: a browser keeps it from any one HTTPS answer,
// /me is asked on every load of the app, and the hop count is a settings read
// that belongs on human-scale events only.
func (s *Service) markHTTPS(w http.ResponseWriter, r *http.Request) {
	if s.HTTPS(r) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	}
}

// Forwarding is what the server makes of one request's forwarding headers:
// the admin's check that the hop count is right.
type Forwarding struct {
	// Address is the client, as the server will record and limit it.
	Address string `json:"address"`
	// Peer is whoever opened the connection — the nearest proxy, if any.
	Peer string `json:"peer"`
	// ForwardedFor is the X-Forwarded-For chain as it arrived, left to right.
	ForwardedFor []string `json:"forwarded_for"`
	Hops         int      `json:"hops"`
	HTTPS        bool     `json:"https"`
}

// ForwardingOf reads one request the way every other caller here does.
func (s *Service) ForwardingOf(r *http.Request) Forwarding {
	hops := s.proxyHops(r.Context())
	chain := xffChain(r)
	// Left to right, as a person reads the header.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return Forwarding{
		Address:      clientAddr(r, hops),
		Peer:         peerAddr(r),
		ForwardedFor: chain,
		Hops:         hops,
		HTTPS:        viaHTTPS(r, hops),
	}
}

// clientAddr is the client by a hop count: the trusted X-Forwarded-For entry
// (trustedEntry). With no hops trusted, no chain, or no address where it
// looks, it is the peer.
//
// Never the left-most entry of a long chain: that is exactly the part a
// client writes.
func clientAddr(r *http.Request, hops int) string {
	if addr, ok := parseForwarded(trustedEntry(xffChain(r), hops)); ok {
		return addr
	}
	return peerAddr(r)
}

// trustedEntry is the entry of a forwarding header, chain RIGHT TO LEFT, that
// a hop count believes: the hops-th from the right. When the chain is shorter
// than the count it is the leftmost entry, the one the first proxy wrote.
// "" with no hops trusted or no chain. X-Forwarded-For and X-Forwarded-Proto
// are read by this one rule, so one setting decides both the client's address
// and its scheme.
func trustedEntry(chain []string, hops int) string {
	if hops <= 0 || len(chain) == 0 {
		return ""
	}
	if len(chain) < hops {
		// A shorter road than the count: the operator's own LAN reaches
		// Traefik directly while the internet comes through Cloudflare, so
		// one setting has to serve both (PX.8). The first proxy drops a
		// forwarding header a client sends itself (Traefik does by
		// default), so every entry here is a proxy's, and the leftmost is
		// what the first one saw: the client. Reading a nearer entry would
		// give every visitor on that road the same proxy address.
		return chain[len(chain)-1]
	}
	return chain[hops-1]
}

// RequestOrigin is the scheme and host the client reached this server by, as
// "https://host": a trusted proxy's word for both, or the
// connection's own. For a link handed back to that same signed-in client to
// pass to another device beside it — a speaker — which must
// reach the server the way the phone did. Never for a link that leaves by
// email: there the configured public address is the only safe name.
func (s *Service) RequestOrigin(r *http.Request) string {
	hops := s.proxyHops(r.Context())
	scheme := "http"
	if viaHTTPS(r, hops) {
		scheme = "https"
	}
	return scheme + "://" + publicHost(r, hops)
}

// viaHTTPS is TLS on this connection, or a trusted proxy's word that the
// client's connection was: the X-Forwarded-Proto entry the hop count points
// at, as clientAddr reads X-Forwarded-For. Behind Cloudflare and Traefik that
// is Cloudflare's "https", not the "http" Traefik appends for the hop between
// them. With no hops trusted, the header is anyone's and is not read.
func viaHTTPS(r *http.Request, hops int) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(trustedEntry(headerChain(r, "X-Forwarded-Proto"), hops), "https")
}

// publicHost is the name the client used: a trusted proxy's
// X-Forwarded-Host, or the Host header.
func publicHost(r *http.Request, hops int) string {
	if hops > 0 {
		if host := lastValue(r, "X-Forwarded-Host"); host != "" && !strings.ContainsAny(host, "/\\ @") {
			return host
		}
	}
	return r.Host
}

// xffChain is every X-Forwarded-For entry, RIGHT TO LEFT.
func xffChain(r *http.Request) []string { return headerChain(r, "X-Forwarded-For") }

// headerChain is every entry of a comma-separated forwarding header, RIGHT TO
// LEFT, across however many copies of it there are. Merged in the order
// received, as RFC 7230 does, so a client cannot choose which copy is read by
// sending two.
func headerChain(r *http.Request, name string) []string {
	var out []string
	headers := r.Header.Values(name)
	for i := len(headers) - 1; i >= 0; i-- {
		parts := strings.Split(headers[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			if v := strings.TrimSpace(parts[j]); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

// lastValue is the value the nearest proxy wrote: the last entry of the last
// copy of the header.
func lastValue(r *http.Request, name string) string {
	values := r.Header.Values(name)
	if len(values) == 0 {
		return ""
	}
	last := values[len(values)-1]
	if i := strings.LastIndexByte(last, ','); i >= 0 {
		last = last[i+1:]
	}
	return strings.TrimSpace(last)
}

// parseForwarded reads one chain entry: a bare address, or one with a port
// (`203.0.113.7:4711`, `[2001:db8::1]:4711`), as some proxies write. A
// v4-mapped v6 address folds to v4 and a zone is dropped, so one client is
// one key however it is spelled.
func parseForwarded(v string) (string, bool) {
	if addr, err := netip.ParseAddr(v); err == nil {
		return addr.WithZone("").Unmap().String(), true
	}
	if ap, err := netip.ParseAddrPort(v); err == nil {
		return ap.Addr().WithZone("").Unmap().String(), true
	}
	return "", false
}

// peerAddr is whoever opened the connection, without the port, and tolerant
// of a RemoteAddr that has none.
func peerAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}
