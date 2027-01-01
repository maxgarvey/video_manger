```
 ╔══════════════════════════════╗
 ║  ▶  v i d e o _ m a n g e r ║
 ╚══════════════════════════════╝
```

A self-hosted Go web server that turns a directory of video files into a
browser-based media library — no external media players, no cloud, no fuss.

[![CI](https://github.com/maxgarvey/video_manger/actions/workflows/ci.yml/badge.svg)](https://github.com/maxgarvey/video_manger/actions/workflows/ci.yml)

---

## Watch your PC's movies on a Roku

1. On the Windows 10/11 PC, run `VideoManger-Setup-x.y.z.exe` and pick your
   movie folder when asked. It isn't code-signed, so SmartScreen will warn:
   choose *More info → Run anyway*.
2. Sideload the Roku channel (`make roku-deploy`, see [roku/README.md](roku/README.md)).
3. Open the channel. It finds the PC by itself, or lists the libraries if
   several are running.

The app stays in the system tray, starts when you sign in and keeps the PC
awake; both can be switched off from the tray icon. To keep the library to that
computer, turn off *Server mode* there or in Settings: the Roku and other
devices are cut off, and videos still play in the app. Formats the Roku can't play
are converted on the fly, using the graphics card when possible. On the Roku,
press `*` to switch subtitles. Tracks inside the movie, `Movie.srt`,
`Movie.en.srt` and a `Subs` folder are all recognised.

Other devices on your network can browse and watch, but the library can only be
changed on the PC itself. Start the server with `-password` to manage it from
elsewhere after logging in, or `-lan-manage` for the old open behaviour. With a
password set, the Roku can still browse and play while Roku support is enabled.

The app looks for a new version once a day and downloads it. Choose *Install
version…* from the tray icon (or *Check for updates…* there or in Settings to look right away).

To let the Roku wake a sleeping PC, enable Wake-on-LAN in the PC's BIOS and
network adapter settings (wired connections only, on most PCs).

---

## What it does

Point it at a folder. Open a browser. Watch your videos.

- **Full-window player** with MTV-style lower-third overlay (show, episode, genre, actors, air date); fades in on hover
- **Library sidebar** — directory list, tag filters (randomly shuffled, 2-row cap), search, video list
- **Full-text search** — FTS5 trigram for ≥3 chars, LIKE fallback for shorter terms
- **Quick label** — one-click modal to set title, show, season/episode, genre, actors, studio, channel, air date, type and tags without leaving the player
- **Metadata** — edit embedded file metadata (title, show, season/episode, genre, actors, air date) via ffmpeg without re-encoding
- **Watch history** — remembers where you left off; resumes on next play; mark watched / clear watched
- **Ratings** — like (♥) or favourite (★) any video; filter the library by rating
- **Video types** — categorise as Movie, TV, Short, etc.; colour-coded badges; filter by type
- **Organisation** — groups TV episodes by show and season automatically
- **Conversion** — transcode to H.264/H.265/VP9 or remux to MKV from the UI; background job with SSE progress stream
- **Trimming** — clip a time range out of any video (stream copy, no re-encode); metadata and tags are copied to the new file
- **Watermark removal** — paint a solid box over a logo region (ffmpeg delogo/drawbox)
- **USB export** — one-click H.264/AAC MP4 optimised for USB stick playback
- **File management** — move/bulk-move between directories (SSE progress), rename files and folders, drag-drop upload import, duplicate detection (same size and contents, whatever the name)
- **Subtitles** — sidecar `.srt` files served as WebVTT automatically
- **Sidecar JSON** — `film.json` next to `film.mp4` pre-populates title, fields, and tags on sync
- **Thumbnails** — auto-generated at a random seek point via ffmpeg on sync and kept in `<database name>_thumbnails` beside the database; regenerate button per video; a `<video name>_thumb.jpg` beside a video is used instead
- **Color & audio tools** — draggable floating widgets with brightness/contrast/saturation/hue/sepia sliders plus 10 colour presets (Vivid, VHS, Noir, Film, …) and 9 audio EQ presets (Bass Boost, Classical, Cinematic, …); save unlimited custom presets to localStorage
- **yt-dlp integration** — paste one or more URLs, download directly into the library with live SSE progress; metadata from `.info.json` is written into the file
- **Roku channel** — browse folders and shows/seasons/episodes with thumbnail grids, live search-as-you-type, info overlay with like/fav buttons, streams over LAN (`roku/`)
- **Cast to Roku** — push the current video from the web UI to the Roku channel (opens the channel if needed)
- **JSON API** — `/api/*` endpoints for external clients (shows, seasons, episodes, tags, search, recently watched)
- **Desktop app** — Electron wrapper (`make electron`) that bundles the Go server into a double-clickable macOS app; experimental Tauri equivalent (`make tauri`)

---

## Quick start

```bash
# build
go build -o video_manger .

# run (ffmpeg/ffprobe/yt-dlp optional but recommended)
./video_manger -db video_manger.db -dir /path/to/videos
```

Open `http://localhost:8080` (plain HTTP) or `https://localhost:8081`
(HTTP/2 with a self-signed cert — accept the one-time browser warning).
The cert/key are generated next to the DB file on first run.

| Flag | Default | Description |
|------|---------|-------------|
| `-dir` | — | Video directory to register on first run |
| `-db` | `video_manger.db` | SQLite database path |
| `-http-port` | `8080` | Plain HTTP port (Roku / LAN devices) |
| `-https-port` | `8081` | HTTPS/HTTP2 port (browser) |
| `-password` | — | Password to protect the UI (omit to disable auth) |

Directories can be added and removed from the UI at any time. Removing a
directory offers the choice to keep or delete the files on disk.

**Keyboard shortcuts:** `L` library · `I` info panel · `→` random video · `Esc` close all · `?` full list overlay

---

## Architecture

```
video_manger/
├── main.go                 entry point, flags, startup, graceful shutdown
├── server.go               server struct, route table, session auth
├── handlers.go             shared handler helpers (SSE writer, file helpers)
├── handlers_videos.go      video CRUD, quick-label, ratings, thumbnails, move/bulk-move
├── handlers_conversion.go  ffmpeg conversion, trim, delogo, USB export
├── handlers_api.go         JSON API (/api/* routes)
├── handlers_directories.go directory management, upload import, yt-dlp, fs browser
├── handlers_metadata.go    file metadata, video fields, tags list, TMDB lookup, settings
├── handlers_roku.go        cast-to-Roku queue (web UI → Roku)
├── roku_update.go          installs the built-in channel on the Roku
├── thumbnails.go           thumbnails, kept beside the database
├── duplicates.go           finds copies of the same video
├── library.go              directory sync, show/type inference, sidecar JSON
├── tls.go                  self-signed cert generation (HTTPS/HTTP2)
├── store/
│   ├── store.go            Store interface and model types
│   ├── sqlite.go           SQLite implementation (FTS5, migrations)
│   └── migrations/         SQL migration files (applied automatically)
├── metadata/               ffprobe read + ffmpeg write helpers
├── transcode/              ffmpeg conversion, trim, delogo, thumbnail generation
├── templates/              HTMX-powered HTML partials (embedded in binary)
├── static/                 the main page's scripts and styles (embedded in binary)
├── electron/               desktop app wrapper (spawns the Go server)
├── cmd/populate/           one-off TVMaze bulk-metadata CLI
└── roku/                   BrightScript Roku channel
```

**Request flow:** `chi` router → auth middleware → handler → `store.Store` →
SQLite. Partial-page updates are driven by HTMX; the server returns HTML
fragments, not JSON (except the `/api/*` routes for external clients).

**Key dependencies**

| | |
|---|---|
| [chi](https://github.com/go-chi/chi) | HTTP router |
| [htmx](https://htmx.org) | Dynamic UI without a JS framework |
| [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) | Pure-Go SQLite (no CGo) |
| [zeroconf](https://github.com/grandcat/zeroconf) | mDNS advertisement for Roku discovery |
| ffmpeg / ffprobe / yt-dlp | Optional — metadata, conversion, thumbnails, downloads |

---

## Roku channel

The `roku/` directory contains a BrightScript SceneGraph channel that streams
from the Go server over your LAN.

- Browse by show → season → episode with thumbnail grids
- Live search-as-you-type (500 ms debounce, FTS5 on server)
- Info overlay with like/fav buttons and air date
- Remembers watch progress

**Deploy:**
```bash
rm -f video_manger_roku.zip
make roku-deploy ROKU_IP=<device-ip> ROKU_PASS=rokudev
```

**Debug logs:**
```bash
nc <device-ip> 8085
```

---

## Development

```bash
make test       # go test ./... -race -count=1
make build      # go build -o video_manger .
make fmt        # gofmt -w -s .
make precommit  # fmt + test (also available as a git hook: make install-hooks)
npm test        # vitest — JS unit tests for static/js
```

Desktop app targets: `make electron`, `make electron-dist`,
`make electron-install DEST=/Applications`. The Windows installer is built by
`.github/workflows/windows.yml`.
