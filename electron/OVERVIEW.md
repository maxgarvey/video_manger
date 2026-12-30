# electron — Desktop App Wrapper

Wraps the Go HTTP server in an Electron window so the application launches as a native macOS app without manual terminal or port management.

## Purpose

The Go server is a headless process — users normally start it from a terminal and navigate to `localhost:8080` in a browser. Electron eliminates that friction: double-clicking the app (or running `make electron`) starts the server automatically, opens a window, and shuts the server down when the window closes.

## File

`main.js` — Electron main process (Node.js). Apart from the small bridge in `preload.js`, there is no renderer-process code; the window simply loads the Go server's existing HTML UI over HTTP.

## How It Works

### Startup

1. `app.requestSingleInstanceLock()` — prevents a second instance (two writers against the same SQLite WAL file would corrupt the database). If a second instance is launched, it focuses the existing window instead.
2. `findPorts()` (`net.js`) — uses 8080/8081, or the next free pair from a short list, so the Roku finds the server at a stable address.
3. `startGoServer()` — spawns the server with `--exit-with-parent`; its output goes to `<userData>/server.log`. It is restarted if it crashes. The bundled `resources/bin` (ffmpeg) is put first on `PATH`.
4. `waitForServer()` — polls `/info` for up to 30 s.
5. `showWindow()` — loads `http://localhost:<port>`. Plain HTTP avoids the certificate warning.

### Windows

The app lives in the tray: closing the window leaves the server running. On first launch it asks for a movie folder and registers itself to start at sign-in with `--hidden`. "Server mode" (default on) is stored by the Go server (`sharing.go`): off, it drops every connection that is not from this computer. "Keep this PC awake" (default on) uses `powerSaveBlocker`, and only applies while server mode is on. Preferences are in `<userData>/desktop.json`.

`updater.js` updates the app from this repo's GitHub Releases. The page's settings have a button for it, through `preload.js`; that bridge exists only in the packaged Windows app and answers only our own page. To publish one, bump `version` in `package.json`, commit, and push a matching tag (`git tag v1.3.0 && git push origin v1.3.0`): `windows.yml` builds, tests and releases it, and installed copies pick it up within a day. The build is not code-signed, so an update is only checked against the SHA-512 in the release itself: anyone who can publish releases here can update every installed copy. Its log is `<userData>/updater.log`. If Windows' permission prompt is refused, the server is started again and the app keeps running.

`build/installer.nsh` adds a firewall rule limited to the local subnet.

### macOS GPU / Media Switches

Set before app ready, only on `darwin`:

| Switch | Why |
|---|---|
| `use-angle=gl` | Metal ANGLE silently falls back to SwiftShader (software rendering) on Intel Iris GPUs; OpenGL ANGLE is hardware-accelerated on all Intel Macs |
| `ignore-gpu-blocklist` | Keeps hardware features from being silently disabled |
| `log-level=3` | Silences Chromium EGL probe noise |
| `enable-features=VideoToolboxVideoDecoder,PlatformHEVCDecoderSupport,VideoToolboxVp9Decoding` | Hardware decode for H.264 / HEVC / VP9 |
| `enable-zero-copy` | Removes an extra GPU memory copy per decoded frame |

Cmd+Option+I toggles DevTools for diagnosing GPU/media issues (`chrome://gpu`).

### Shutdown

`app.on('before-quit')` closes the server's stdin, which triggers its graceful shutdown (2 s drain, then close). Windows has no SIGTERM, and this also covers the wrapper crashing. The Go server saves sessions to the DB before exiting so logins persist across app restarts.

### Error Handling

| Condition | Behavior |
|---|---|
| Binary not found (`ENOENT`) | Error dialog: "Run `make build` first" |
| Server doesn't answer in 30 s | Error dialog, then quit |
| Server exits unexpectedly | Restarted; error dialog after 5 exits in 10 minutes |
| Normal shutdown | Silent |

## Binary Location

| Mode | Path |
|---|---|
| Development (`npm start`) | `../video_manger` (repo root, built by `make build`) |
| Packaged (`.app` bundle) | `Contents/Resources/video_manger` (via `extraResources` in electron-builder config) |

`app.isPackaged` distinguishes the two cases.

## DB Path

Resolution order (in `getDbPath()`):

1. `VIDEO_MANGER_DB` environment variable
2. `--db=<path>` argv passed to the Electron app
3. Default: `<userData>/video_manger.db`, i.e.

```
~/Library/Application Support/Video Manger/video_manger.db
```

The Go server generates `cert.pem` and `key.pem` in the same directory as the DB, so TLS certificates also end up in `userData` automatically.

## Build & Distribution

| Command | Result |
|---|---|
| `make electron` | Build Go binary → `npm start` (dev, requires repo) |
| `make electron-dist` | Build Go binary → `npm run dist` → `dist/Video Manger.dmg` |
| `make electron-install DEST=/Applications` | Build + dist + install `.app` to destination |

The electron-builder configuration is in `package.json` under `"build"`.

## References

- Go server entry point: [`../main.go`](../OVERVIEW.md)
- Build configuration: [`../package.json`](../package.json), [`../Makefile`](../Makefile)
