<p align="center">
  <img src="docs/logo.svg" width="120" alt="Fabled Librarian logo">
</p>

<h1 align="center">Fabled Librarian</h1>

<p align="center">A self-hosted home for your audiobooks and ebooks, with a native Android app.</p>

Fabled Librarian serves the audiobooks and ebooks already in your library
folders: put a book in a folder and it appears on the shelf. It works out which
files make up each book, fills in titles, authors, narrators, series and covers,
and remembers where each reader is in every book across the web and the Android
app. It is for anyone who keeps their own book files and wants to listen to and
read them from anywhere, alone or with a household.

![The library, showing a shelf of ebooks with their covers](docs/screenshots/library.jpg)

**Status:** in active development. Expect breaking changes before 1.0.

## Quick start

You need Docker with Compose.

```sh
mkdir fabledlibrarian && cd fabledlibrarian
curl -LO https://github.com/Fabled-Sword/librarian/raw/main/deploy/docker-compose.yml
curl -L -o .env https://github.com/Fabled-Sword/librarian/raw/main/deploy/.env.example
# edit .env: set FL_DB_PASSWORD (openssl rand -hex 24), and PUID/PGID to the owner of your books
# edit docker-compose.yml: replace /srv/books with your library folder, both sides
docker compose up -d
```

Open `http://<host>:8080` and create the first account, which becomes the
administrator. A setup guide then walks you through your languages, your
libraries (point one at your audiobook folder and one at your ebook folder),
Hardcover, email and invites. Only the first two are needed to start
listening and reading. You can reopen the guide from **Settings**.

### On Docker Swarm

[`deploy/fabledlibrarian.stack.yml`](deploy/fabledlibrarian.stack.yml) reads
its passwords from Docker secrets, so there is no `.env`:

```sh
curl -LO https://github.com/Fabled-Sword/librarian/raw/main/deploy/fabledlibrarian.stack.yml
# edit it: /srv/books (both sides) and PUID/PGID
printf 'PASSWORD' | docker secret create fl_postgres_password -
printf 'postgres://fabledlibrarian:PASSWORD@db:5432/fabledlibrarian?sslmode=disable' \
  | docker secret create fl_database_url -
docker stack deploy -c fabledlibrarian.stack.yml fabledlibrarian
```

Use `printf`, not `echo`: a trailing newline makes the password not match.

## Configuration

| Setting | Where | What it is |
| --- | --- | --- |
| `FL_DB_PASSWORD` | `.env` | The Postgres password. Used both to create the database user and to connect. |
| `PUID` / `PGID` | `.env` | The user and group that own your books (`stat -c '%u:%g' /srv/books`). Default `1000:1000`. |
| Library folder | `docker-compose.yml` | Your books, mounted at **the same path** inside and out. |
| Hardcover API key | **Settings → Metadata** | Needed for titles, series, descriptions and covers from Hardcover. Copy yours from [hardcover.app/account/api](https://hardcover.app/account/api). Without it, books show what their own files say. |

Everything else lives in **Settings**, is stored in the database and applies
without a restart. Advanced: `FL_DATABASE_URL`, `FL_LISTEN`, `FL_LOG_LEVEL` and
`FL_DATA_DIR` can also be set from the environment, and each `FL_*` variable
accepts a `_FILE` form for Docker or Kubernetes secrets.

## Setup pitfalls

- **Mount the library at the same path inside and outside the container.**
  Libraries store absolute paths, so a mismatch shows up as an empty library,
  not as an error.
- **Set `PUID`/`PGID` to whoever owns your books.** The server runs as that
  account. Don't change your library's ownership to suit the container.
  Librarian writes to the library only when you ask it to: a `metadata.opf`
  from **Settings → Sidecars**, or deleting a book with its files. Mount it
  read-only (`:ro`) if you want neither.
- **Behind a reverse proxy, tell Settings how many proxies there are.**
  Fabled Librarian serves plain HTTP; terminate TLS at your proxy. **Settings → People
  → Behind a proxy** defaults to 1 (Traefik, Caddy or nginx). Set 2 behind
  Cloudflare plus your proxy, or 0 with nothing in front. The page shows the
  address the server sees for you, so you can check. See
  [docs/public-hosting.md](docs/public-hosting.md) for putting it on the
  internet.
- **Registration is open only until the first account exists.** After that,
  people join by invite from **Settings → People**.

## Updating and backups

Update with `docker compose pull && docker compose up -d`, or on Swarm with
`docker service update --image ghcr.io/fabled-sword/librarian:latest fabledlibrarian_app`.
Database migrations apply themselves at startup; there is no separate step.

Back up the Postgres volume (`fl_pgdata`). It holds your accounts, reading
positions and metadata edits. Your books stay on your own filesystem. `fl_data`
holds covers and author pictures, and needs no backup: if it is lost, the next
scan reads each book's own pictures again and the next metadata pass fetches
the rest.

## Features

| A book | A series | The reader |
| --- | --- | --- |
| ![A book page with its cover, description and play button](docs/screenshots/book.png) | ![A series page listing its books in order, with reading progress](docs/screenshots/series.png) | ![An ebook open in the browser reader](docs/screenshots/reader.png) |

The screenshots show public-domain books from
[Standard Ebooks](https://standardebooks.org) and [LibriVox](https://librivox.org).

**Your library**
- Reads audiobooks (M4B, M4A, MP3, FLAC, OGG, Opus) and ebooks (EPUB, MOBI,
  AZW3, PDF) from any number of library folders, rescanned on a schedule
  or on demand.
- Groups a book's files by what they contain rather than by folder layout:
  multi-part audiobooks, discs, and ebook and audiobook editions of the same
  work.
- Reads the library where it sits. Whatever puts books in your library
  folders (you, Calibre, a download tool) decides where they go; Librarian
  never moves, renames or rewrites them. Copies held twice, files no book
  holds, and books sharing a folder are listed under **Settings →
  Maintenance** for you to deal with.
- Reads the Calibre `metadata.opf` and Audiobookshelf `metadata.json` it
  finds. On request (**Settings → Sidecars**) it writes a Calibre-style
  `metadata.opf` beside each book that has none, and adds only what is
  missing to one another program wrote, so other tools can share the shelf.

**Metadata**
- Matches books against Hardcover and Audnexus for titles, authors, narrators,
  series order, descriptions and covers.
- Every field remembers where it came from. Edit or lock any field, and a
  later lookup won't overwrite it.
- Series pages show the books you have and the gaps between them.
- An Inbox collects everything waiting on a person: uncertain matches, possible
  duplicates and books it couldn't identify.

**Listening and reading**
- Listen in the browser or the Android app, with chapters, bookmarks, a sleep
  timer, adjustable skip lengths and silence skipping.
- Read ebooks in the browser or the app.
- Read on an e-reader app instead: KOReader, Moon+ Reader, Thorium and other
  OPDS apps can browse your ebooks by author, series or newest, search them and
  download them. **Account → Reading apps** gives you the catalogue address
  (`/api/opds` on your server) and makes a read-only password for each app.
- Home shows what you're in the middle of, what comes next in each series, and
  new arrivals.
- Browse by book, author, series or narrator.

**Android app**
- Downloads books for offline listening and reading, and sends your progress
  back when you're online again.
- Casts to Sonos and other UPnP speakers on your network.
- Shake to extend the sleep timer.
- Install it from the Android card in your account page; the server serves its
  own APK and offers updates.

**People and sharing**
- Several accounts, each with their own progress, bookmarks and ratings.
- Share libraries per person, and let chosen people manage a library.
- Invite people by link or email. Sign-in attempts are rate-limited, and you
  can see and end your sessions.
- Optionally sync reading progress and shelves with your Hardcover account.

**Running it**
- One container plus Postgres, with no outbound network needed to run.
  Metadata lookup reaches out, and says so plainly when it can't.
- A bandwidth ceiling for what the server sends, a log of everything it filed,
  and an Integrity page for checking the database's state.

## Development

The server is Go, the web client is SvelteKit, and the Android app is Kotlin
with Jetpack Compose.

```sh
make generate                          # sqlc code for internal/db/queries (runs in Docker)
(cd web && npm ci && npm run build)    # the web client, embedded into the Go binary
FL_DATABASE_URL=postgres://user:pass@localhost:5432/fabledlibrarian?sslmode=disable \
FL_DATA_DIR=./data go run ./cmd/fabledlibrarian   # needs Go 1.25+, Node 24 and a Postgres 17
```

[docs/reader-bridge.md](docs/reader-bridge.md) describes how the Android app
hosts the ebook reader.

Bug reports and ideas are welcome as issues; pull requests aren't taken here.
[CONTRIBUTING.md](CONTRIBUTING.md) says why, and what makes a useful report.

## Licence

GNU Affero General Public License v3.0. See [LICENSE](LICENSE).
