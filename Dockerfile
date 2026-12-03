# Fabled Librarian — one process, one image: API, web UI, scanner, everything.
#
# STAGE ORDER IS LOAD-BEARING. The SPA is built first and copied into the Go
# stage before `go build` runs, because `//go:embed all:build` bakes whatever is
# on disk at compile time. A Go stage that runs first embeds the committed
# placeholder and ships a binary serving an empty UI — and every check passes,
# because the binary is fine. Only a person opening the page finds out.

# ---------------------------------------------------------------------------
# Stage 1 — the SvelteKit bundle.
# ---------------------------------------------------------------------------
FROM node:24-trixie-slim AS web

WORKDIR /src/web

# Manifests first, so a source-only change reuses the cached install layer.
# `npm ci` and not `npm install`: it installs exactly the committed lockfile and
# FAILS when the two disagree, which is the check worth having in a build.
COPY web/package.json web/package-lock.json ./
RUN npm ci

COPY web/ ./
RUN npm run build

# ---------------------------------------------------------------------------
# Stage 2 — the binary.
# ---------------------------------------------------------------------------
#
# Go version tracks ci-go:1.26, the image CI compiles and vets with. Bump both
# together: a Dockerfile a minor version ahead of the lane that verifies the
# code means the artifact is built by a compiler nothing tested against.
#
# Official golang rather than the family ci-go image so this Dockerfile builds
# for anyone who clones the repo, without credentials for our registry.
FROM golang:1.26-trixie AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Replace, do not merge. COPY over an existing directory layers files on top,
# so the committed placeholder index.html would survive if a future build ever
# stopped emitting one — leaving a stale shell in the image with nothing to
# indicate it.
RUN rm -rf ./web/build
COPY --from=web /src/web/build ./web/build

# Stamped by CI with the short commit sha, so /version names the exact commit a
# running container came from. Defaults to the same value the Go source does.
ARG VERSION=dev

# CGO off: nothing here needs libc, and a static binary is what lets the runtime
# stage be chosen for what the app will GROW into rather than for what the
# compiler happened to link against.
#
# -trimpath keeps build-host paths out of panics; -s -w drop the symbol and DWARF
# tables, which are dead weight in a container nobody attaches a debugger to.
RUN CGO_ENABLED=0 GOOS=linux go build \
        -trimpath \
        -ldflags "-s -w -X main.version=${VERSION}" \
        -o /out/fabledlibrarian \
        ./cmd/fabledlibrarian

# ---------------------------------------------------------------------------
# Known vulnerabilities in what ships — built only when asked for, by
# CI's `docker build --target vulncheck`; BuildKit builds no stage that the
# image does not depend on.
# ---------------------------------------------------------------------------
#
# FROM build, so it judges the same source with the same compiler the binary
# above came from: half of what govulncheck finds is in the standard library,
# fixed by a Go patch release, and the answer is only true of the Go that did
# the compiling. Source mode, because it reports what the code can actually
# reach; binary mode on a -s -w binary cannot see symbols, falls back to
# whole modules, and condemns bcrypt for x/crypto/openpgp, which has no fix.
FROM build AS vulncheck
RUN go run golang.org/x/vuln/cmd/govulncheck@latest ./...

# ---------------------------------------------------------------------------
# Stage 3 — runtime.
# ---------------------------------------------------------------------------
#
# Debian slim, NOT scratch or alpine, and that is a decision about the future
# rather than about today. Converting MOBI/AZW3 means Calibre's `ebook-convert`,
# which is ~300 MB of Python and Qt and does not work against musl.
# A scratch base would have to be replaced the day conversion lands; this one
# grows into it.
FROM debian:trixie-slim

# ca-certificates for outbound TLS to the metadata providers.
# curl for CI's no-internet smoke, which asks the running image for /healthz,
# /readyz and /version from inside it.
# gosu to drop privileges in the entrypoint; see below.
# ffmpeg to render a book for a speaker that cannot play its file as stored,
# or at the reader's speed (internal/cast). Debian's package,
# fetched here at build time: nothing is fetched when the app runs.
#
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl ffmpeg gosu \
    && rm -rf /var/lib/apt/lists/*

# NO `USER`, and no baked-in account — deliberately, and it is the opposite of
# what this file said before.
#
# It used to create uid 10001 and run as it, on the reasoning that a high uid
# cannot collide with a human account on the host. For a media server the
# collision is the POINT: a container's uid is the host's uid, so running as
# anything other than the owner of the library means every file FL touches
# belongs to nobody, and the operator needs sudo to manage their own books.
#
# A chown at BUILD time does not survive a mount: a mounted directory takes
# the MOUNT's ownership. So the uid is PUID/PGID resolved at RUNTIME by the
# entrypoint, defaulting to 1000:1000, which is the first regular account on
# every distro this runs on and almost always what owns the media.
COPY --from=build /out/fabledlibrarian /usr/local/bin/fabledlibrarian
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

# The Android app this server offers. CI puts the signed APK and its
# version sidecar into client/ before building. A build from a plain checkout
# copies only the README, and the server then says it has no app to offer.
COPY client/ /app/client/

# DataDir's default from internal/config. Created here so it exists even when
# nothing is mounted over it; the entrypoint owns settling who owns it, because
# a volume mounted here at run time would hide anything decided now.
RUN mkdir -p /var/lib/fabledlibrarian \
    && chmod +x /usr/local/bin/docker-entrypoint.sh

WORKDIR /var/lib/fabledlibrarian

EXPOSE 8080

# No HEALTHCHECK. Migrations run on boot, before the server listens, and one
# that rewrites a large table takes minutes: a healthcheck kills it partway and
# leaves the schema marked dirty, so every restart after refuses to start. The
# app runs on Swarm's defaults instead — it waits for its database itself, and
# the default restart policy brings back any exit.

# The binary is part of the ENTRYPOINT rather than a CMD, so `docker run <image>
# --config /etc/fl.yaml` APPENDS the flag. As a CMD it would replace the command
# entirely and the container would try to exec "--config" as a program.
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh", "/usr/local/bin/fabledlibrarian"]
