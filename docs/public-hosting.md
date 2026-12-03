# Hosting Fabled Librarian where the internet can reach it

Fabled Librarian is built to sit behind a proxy that holds the certificate.
It never terminates TLS itself and never sends anyone to HTTPS: on your own
network it works over plain HTTP, and the HTTPS-only behaviour below switches
on only for a request your proxy says arrived over HTTPS.

This page is for putting it on the internet, which in practice means letting
the Android app reach it from wherever the phone is.

## 1. What to expose

1. **One port: 8080, and only to your proxy.** It serves the web app, the API
   the Android app talks to, and the audiobook and ebook files. Nothing else
   listens.
   - In `deploy/docker-compose.yml` the line is `"8080:8080"`. If the proxy
     runs on the same Docker network, drop the `ports:` entry and have the
     proxy reach `app:8080`, so nothing but the proxy can.
   - Never expose Postgres. The compose file gives it no port, and it needs
     none.
2. **Expose the whole site**, not a path under it. It is served from `/`, and
   the web app, the API (`/api`) and the reader all expect that.
3. **These answer without signing in:** `/healthz`, `/readyz` and `/version`,
   for a proxy's or a monitor's health check. They say whether the server is
   up and which build it runs, and nothing about your library. Everything
   else needs a session.

## 2. The proxy

1. **Terminate TLS at the proxy**, with Traefik, Caddy, nginx or similar, and
   forward plain HTTP to port 8080.
2. **Forward these headers**, which every common proxy does by default:
   `X-Forwarded-For`, `X-Forwarded-Proto` and `X-Forwarded-Host`.
3. **Pass `Range` requests through.** Audiobooks are played, and PDFs read, a
   piece at a time. A proxy that buffers whole responses holds a reader up
   while it reads an hour of audio first.
4. **Don't put a short timeout on responses.** A long download, such as an
   audiobook saved for offline listening, runs for as long as the file takes.
   The server closes idle connections after two minutes and gives a request ten
   seconds to send its headers, so the proxy needn't guard against slow
   clients for it.

## 3. Tell the server what is in front of it

Both settings are in **Settings → People → Behind a proxy**, and take effect
at once.

1. **Proxies in front of this server** is how many proxies a request passes
   through. The server believes that many of them about who sent the request,
   and nothing further.
   - **1** (the default): one proxy, such as Traefik, Caddy or nginx.
   - **2**: Cloudflare in front of that proxy. A request from your own network
     that reaches the proxy without Cloudflare is still read correctly.
   - **0**: nothing in front. The forwarding headers are never believed.

   Check it on the same card: the address shown for you should be your own.
   Too low, and everyone shares the proxy's address, so one person's wrong
   passwords block everybody. Too high, and anyone can claim to be anyone.

2. **Public address** is the address people use to reach the server, such as
   `https://library.example.com`. An invite sent by email links there.
   - **It fills itself in** the first time an admin opens the site over HTTPS
     through the proxy, at a name rather than a LAN address. Change it only
     if the address changes. Nothing else teaches it: not an API token, not
     a reader, not a plain-HTTP visit. Once set, it stays as it is until
     you change it.
   - Until it is known, invites are **not emailed**. You still get each
     invite's link to send yourself. A link in an email is never built from
     whatever host a request happened to name.
   - Give just the address. A path, query, or user name and password are
     refused.

## 4. What switches on over HTTPS

When your proxy reports that a request came over HTTPS, using the hop count
above:

- the session cookie is marked `Secure`, so the browser never sends it over
  plain HTTP;
- sign-in, registration and every load of the app send
  `Strict-Transport-Security` for a year, so the browser keeps to HTTPS for
  this site.

Over plain HTTP, neither is sent, and nothing redirects.

These apply over HTTP and HTTPS alike:

- **Session cookie:** `HttpOnly`, `SameSite=Lax`.
- **Cross-site writes:** refused. A request that changes something must come
  from this site: `Sec-Fetch-Site`, or failing that `Origin` against the host.
  Another site cannot make your browser press a button here.
- **Content-Security-Policy:** sent on every page, along with the other
  security headers.
- **API responses:** marked `no-store`, so no proxy or shared cache keeps one.
  Audiobook files and images are `private`, and cached only by the reader's
  own browser.

## 5. The first account

On a fresh install, with no accounts at all, the first account can be made
without an invite, but only for **15 minutes after the server starts**. After
that, registration needs an invite. If you miss the window, restart the
container. Make the first account before putting the server on the internet,
or at least within the window, so a stranger cannot make it.

## 6. The Android app

- The app signs in over HTTPS to a public address. It refuses a plain
  `http://` server at a public address, in code, so a misconfigured proxy
  never sends your session in the clear. Plain HTTP works only to a server on
  your own network.
- It keeps its session under a key held in Android's Keystore and is never
  backed up.
- The server builds and serves the app itself, to signed-in people only.

## 7. Checklist

1. Port 8080 is reachable from the proxy and nothing else. Postgres is not
   reachable at all.
2. The site is served at `https://<your host>/`, and the certificate is the
   proxy's.
3. **Proxies in front of this server** is right: the address the card shows
   for you is your own.
4. **Public address** shows your public `https://` address. Open the site
   there once as an admin and it fills itself in.
5. The first account exists.
6. `https://<your host>/version` answers. Signing in sets a cookie marked
   `Secure`.
