<p align="center"><img src="web/public/icon-192.png" width="96" alt=""></p>

<h1 align="center">Llibro</h1>

<p align="center">A small audiobook requester for the *arr stack: search Audible, request, and get one clean, chaptered <code>.m4b</code> per book in your library.</p>

<p align="center">
  <img src="docs/screenshots/library.webp" width="68%" alt="The Library page: a grid of audiobook covers with filters">
  <img src="docs/screenshots/book-phone.webp" width="24%" alt="A book's details on a phone, with the rest of its series">
</p>

- **One copy per book.** Editions (different ASINs/ISBNs) of the same book are recognized as one book, so a book is never requested or stored twice. Full-cast, dramatized and abridged productions count as versions of the book, like a second narration you keep on purpose: each copy's folder and album tag carry its edition or narrator (`Book 1 - … (Full Cast)`, `… (Andy Serkis)`), so Plex and other players keep them apart.
- **Audible metadata.** Search and tags come from Audible's catalog; chapter names from Audnexus when the recording matches.
- **Discover.** The next book in each series you have, books like the ones in your library, picks based on what each person is listening to (Audiobookshelf progress, Plex history), and popular new releases in your genres.
- **Indexers and clients.** Prowlarr (all its indexers at once), Jackett/Torznab or Newznab; qBittorrent and SABnzbd. Releases are scored, and wrong books, ebooks, other languages, other narrations and incomplete uploads are rejected with a reason. A download that stalls is blocklisted and the next release tried. Box sets are split into their books.
- **Processing.** Files are merged into one `.m4b` (AAC copied when possible, otherwise re-encoded in parallel), tagged for Plex and Audiobookshelf, with cover and `metadata.json`. Narration can be compressed to a bitrate you choose. Nothing is moved or deleted until the new file is verified.
- **Clean-up.** Finds duplicates, empty leftovers, split books, stray ebooks, copies whose length doesn't match any Audible edition, and damaged audio; fixes what you approve, with a 14-day trash.
- **Requests for a household.** Sign in with Plex (like Seerr), Audiobookshelf or local accounts. Approval, per-user request limits, and notifications through ntfy, Discord, Pushover, Telegram, Gotify, email, Slack, Matrix or a webhook.
- **Small.** One static Go binary plus a trimmed ffmpeg on an empty base image (~37 MB), ~25 MB of RAM idle. Images for `linux/amd64` and `linux/arm64`.

<p align="center">
  <img src="docs/screenshots/discover.webp" width="68%" alt="Discover: the next book in your series and books like yours">
  <img src="docs/screenshots/requests-phone.webp" width="24%" alt="Requests on a phone, filtered by status">
</p>

## Run

```yaml
services:
  llibro:
    image: ghcr.io/jbuxxy/llibro:stable
    restart: unless-stopped
    ports: [ "3040:3040" ]
    environment:
      PUID: 1000
      PGID: 1000
      TZ: America/New_York
      PUBLIC_URL: https://llibro.example.com
    volumes:
      - ./llibro:/config
      - /path/to/downloads:/downloads   # at the same path as in your download clients
      - /path/to/audiobooks:/media
```

[`deploy/compose.example.yml`](deploy/compose.example.yml) has every option, commented: Postgres, prefilled indexers and clients, Plex server lock.

Llibro opens finished downloads at the path the client reports, so mount your downloads folder at the same path your clients use (qBittorrent's `/downloads/…` must be `/downloads/…` here too).

### First run

Open `http://<host>:3040`. Nobody is an admin yet, so the first sign-in sets Llibro up:

- **With Plex:** sign in with the account that owns your Plex server; it becomes the admin, and the people you share that server with can sign in too.
- **Without Plex:** choose *No Plex? Use a Username and Password* to create the admin account.

Then add an indexer and a download client in **Settings**, and request a book from **Discover**.

If Llibro is reachable from the internet before you've signed in, anyone could be first. Set `PLEX_SERVER_ID` (your server's `machineIdentifier`, from `http://<plex>:32400/identity`) so only that server's owner can set it up, or finish setup before exposing it.

### Reverse proxy

Llibro serves plain HTTP on one port; put it behind your usual proxy (Caddy, Traefik, nginx, NPM) for HTTPS, and set `PUBLIC_URL` to the address people open. No sub-path support: give it its own host name. Sign-in cookies are marked secure when `PUBLIC_URL` is `https://` or the proxy sends `X-Forwarded-Proto: https`.

### Updating and backups

`:stable` is the latest release (nightly when something changed); `:latest` follows every change to `main`; `:YYYY.M.N` pins a release. Updates migrate the database on start.

Back up `/config` (the SQLite database and its key), or the Postgres database if you use one. Llibro's state is small: requests, settings and what it knows about your library; your audiobooks stay plain files.

## Configuration

Most settings live in **Settings** in the app and apply without a restart: app URL, log level, library folder, Audible store, rescan interval, trash retention, damage checks, Audiobookshelf, indexers, download clients, stall/retry/attempt limits, seeding after import, work folder, bitrate and compression, Audnexus chapters, approval, request limits, notifications, sign-in methods and users. **Settings → General** shows what is fixed by the container.

Only what Llibro needs before it starts must be set in the container:

| Variable | Default | |
|---|---|---|
| `PORT` | `3040` | |
| `PUID`, `PGID` | | User and group Llibro runs as |
| `TZ` | `UTC` | Time zone for times shown in the app and logs |
| `CONFIG_DIR` | `/config` | Database (SQLite) and generated keys |
| `LLIBRO_SECRET_KEY` | generated | 32 bytes, base64. Encrypts stored passwords and API keys. Without it a key is generated and kept in the database |
| `PLEX_SERVER_ID` | | Lock setup and Plex sign-in to this server (its `machineIdentifier`). Without it, the first Plex owner to sign in picks the server |
| `GOMEMLIMIT` | | Optional Go memory target for small hosts, like `96MiB` |

**Postgres** (optional). Without these Llibro uses SQLite at `/config/llibro.db`; with a host set it uses only Postgres. Both the *arr-style names and the short names work; the *arr-style ones win.

| Variable | Short name | Default |
|---|---|---|
| `LLIBRO__POSTGRES__HOST` | `DB_HOST` | |
| `LLIBRO__POSTGRES__PORT` | `DB_PORT` | `5432` |
| `LLIBRO__POSTGRES__USER` | `DB_USER` | `llibro` |
| `LLIBRO__POSTGRES__PASSWORD` | `DB_PASS` | |
| `LLIBRO__POSTGRES__MAINDB` | `DB_NAME` | `llibro` |
| `LLIBRO__POSTGRES__SSLMODE` | `DB_SSLMODE` | `disable` |

**Starting values** for a new install (optional); anything saved in Settings replaces them:

| Variable | Default | Settings section |
|---|---|---|
| `PUBLIC_URL` | | General → App URL |
| `LOG_LEVEL` | `info` | General |
| `MEDIA_DIR` | `/media` | Library |
| `AUDIBLE_REGION` | `us` | Library → Audible Store |
| `LIBRARY_SCAN_INTERVAL` | `6h` | Library → Rescan Every |
| `ABS_URL`, `ABS_API_KEY` | | Audiobookshelf |
| `STALL_TIMEOUT` | `60m` | Downloads → Stalled After |
| `WORK_DIR` | `/downloads/.llibro-work` | Processing → Work Folder |
| `PROWLARR_URL`, `PROWLARR_API_KEY` | | Indexers (created once if none exist) |
| `QBITTORRENT_URL`, `QBITTORRENT_USERNAME`, `QBITTORRENT_PASSWORD` | | Downloads (created once if none exist) |
| `SABNZBD_URL`, `SABNZBD_API_KEY` | | Downloads (created once if none exist) |
| `DOWNLOAD_CATEGORY` | `llibro` | The category prefilled clients download into |

### For other apps

`GET /api/recommendations` returns the Discover shelves as JSON, for a dashboard's "recommended" row. Pass the API key from **Settings → General** as an `X-Api-Key` header (or `Authorization: Bearer`, or `?apikey=`); `?plexId=` gives one Plex user's shelves.

### Commands

`llibro health`, `llibro version`, `llibro api-key` (print the API key), `llibro cleanup-plan` (print the clean-up plan), `llibro import-requests FILE` (take over requests exported from ReadMeABook). Run them with `docker exec llibro /llibro <command>`.

## Develop

No Go or Node needed on the host: `scripts/test.sh` builds the web app (bun) and runs the Go tests in a container against SQLite and a throwaway Postgres, using the same trimmed ffmpeg the image ships. `scripts/go.sh <args>` runs any `go` command the same way. See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE)
