# roku — Roku SceneGraph Channel

A sideloaded Roku channel that browses and streams videos from the Go server over the local network.

## Purpose

Enables playback directly on a Roku-connected TV without needing a browser or screen mirroring. The channel communicates with the Go server's JSON API (`/api/*`) and can receive "cast" commands pushed from the web UI.

## Directory Structure

```
roku/
├── manifest                  ← Channel metadata (title, icons, firmware version)
├── source/
│   ├── main.brs              ← Channel entry point (Roku firmware calls this)
│   └── api.brs               ← HTTP/JSON helpers shared by all components
├── components/               ← SceneGraph XML + BrightScript component files
│   ├── MainScene.xml/.brs    ← Root scene; owns the navigation stack, routes navAction
│   ├── ServerSetup.xml/.brs  ← Typing a server's address, checked before it is saved
│   ├── ContentList.xml/.brs  ← Browse screen: shows → seasons → episodes (thumbnail grid)
│   ├── Search.xml/.brs       ← Live search-as-you-type (500 ms debounce)
│   ├── Player.xml/.brs       ← Video playback + 10 s progress POSTs + info overlay
│   ├── VideoItem.xml/.brs    ← ItemComponent for the MarkupGrid cells
│   └── HttpTask.xml/.brs     ← Task node for background HTTP (never blocks render thread)
└── images/                   ← Channel icons (SD and HD)
```

## Architecture

The channel uses the **Roku SceneGraph** framework (XML component trees + BrightScript). Components communicate through `m.top` fields (the public interface of a node) and tasks (`Task` nodes for background HTTP work).

### Component Hierarchy

```
MainScene (owns m.stack — array of pushed component nodes)
    ├── ServerSetup       ← typing an address (from Connect, `*`)
    ├── ContentList       ← /api/shows → seasons → episodes (one component, three modes)
    ├── Search            ← /api/videos?q=…
    └── Player            ← native Video node + progress reporting
```

### Data Flow: Browse

1. `MainScene` pushes `Connect`, which finds the saved server (or lists several) and then opens `ContentList`
2. `ContentList` fetches `/api/shows` via `HttpTask` (background Task thread) → renders thumbnail grid
3. Selecting a show/season re-fetches into the same `ContentList` (mode switch), drilling down to episodes
4. Selecting an episode fires `navAction` → `MainScene` pushes `Player` with the video data
5. `Player` streams `/video/{id}` and POSTs the playback position every 10 s; on finish it marks the video watched (which resets progress) and pops back

### Data Flow: Cast (Web UI → Roku)

1. User clicks "Cast" on the web UI → `POST /roku/cast/{id}` (Go server)
   - If the channel hasn't polled lately, the server opens it with `POST :8060/launch/dev?server=<its address>`, after checking that the Roku's serial number is the known one. `main.brs` passes the address to `MainScene`, which connects there.
2. Roku channel polls `GET /roku/poll` every 2 seconds
3. On first poll with a pending video, server returns video JSON and clears the queue
4. Channel immediately loads the video in the player without navigating menus

The web UI shows the Cast button by polling `GET /roku/connected`, which returns 200 if the Roku has polled within the last 6 seconds or, checked every 30 seconds, is on.

## Source Files

### source/main.brs

Channel entry point called by Roku firmware at launch:

1. Creates `roSGScreen` (the SceneGraph compositor)
2. Instantiates `MainScene` and attaches it to the screen
3. Runs the standard Roku message loop (blocks on `wait()`, exits on screen close)

### source/api.brs

Shared HTTP utilities used by all SceneGraph components:

| Function | Description |
|---|---|
| `httpGetJSON(url)` | Synchronous GET → parsed JSON object/array, or `Invalid` on error |
| `httpPost(url, body)` | Synchronous POST with `application/x-www-form-urlencoded` body |
| `urlEncode(s)` | Percent-encodes a string for use in URLs |
| `formatDuration(secs)` | Formats seconds as `H:MM:SS` or `M:SS` for display |

All requests include `Accept-Encoding: gzip` and `Accept: application/json`. Both HTTP and HTTPS are supported (the Roku CA bundle is trusted). The channel always connects to the plain HTTP port (8080) since Roku devices cannot accept self-signed TLS certificates.

## Server API Endpoints Used

| Endpoint | Used by |
|---|---|
| `GET /api/shows` | ContentList — full show list with thumbnails |
| `GET /api/shows/{show}/seasons` | ContentList — season list |
| `GET /api/shows/{show}/seasons/{season}/episodes` | ContentList — episode list |
| `GET /api/videos?q=…` | Search — live full-text search |
| `GET /api/home` | ContentList — shelves beside the menu |
| `GET /api/videos/{id}/next` | Player — next episode |
| `GET /info` | DiscoveryTask — checks a server and gets its library id and name |
| `GET /api/random` | Quick-play random video |
| `GET /roku/poll` | Cast queue polling (every 2 s) |
| `GET`, `POST /roku/update` | ContentList — check for and start an update of the channel |
| `GET /roku/connected` | Liveness check from web UI |
| `GET /video/{id}` | Video stream (HTTP range requests) |
| `GET /videos/{id}/thumbnail` | Thumbnail images |

## Deployment

The channel is sideloaded (not distributed through the Roku Channel Store):

```
make roku-deploy ROKU_IP=192.168.86.35 ROKU_PASS=rokudev
```

This zips the channel directory and uploads it to the Roku device's developer installer. The device must be in developer mode (`Settings → System → Advanced → Developer mode`).

`make roku` alone builds the zip without deploying.

### Updates from the PC

The server binary contains this channel (`roku_update.go`) and can install it, so after the first install nobody needs `make roku-deploy`:

- The channel sends its version with every `/roku/poll`. The server remembers the first Roku it sees by serial number.
- The developer password is entered once in Settings on the PC, checked with the Roku, and stored in the server's database.
- When the built-in channel is newer, Settings shows **Update Roku app** and the channel's menu shows **Update Available**. Nothing installs until one of them is chosen.
- `POST /roku/update` is only accepted from the PC itself and from that Roku.

The channel always has the same version number as the app: `npm version` sets both (`scripts/roku-version.js`), and `TestRokuVersionMatchesApp` checks it.

## Known BrightScript Gotchas

These are documented because they caused real bugs and are non-obvious:

| Symptom | Root Cause | Fix |
|---|---|---|
| Channel crashes with `&hf4` | `m.top.Exit()` is not a valid call | Set the `exitChannel` field, which `main.brs` observes (only possible after `screen.Show()`) |
| Top-level assignments crash compilation | SceneGraph prohibits top-level code outside functions | Move all initialization into `Sub init()` |
| `type="dynamic"` field invalid in XML | Not a valid SceneGraph field type | Use `type="string"` and pass raw JSON, parse with `ParseJSON()` |
| Task node does nothing | Missing `functionName` assignment | Set `m.top.functionName = "runCPUTask"` in `Sub init()` |
| Widgets lose focus after `popView()` | Restored node is not re-activated | Toggle `isActive` False → True on the restored node |
| SSE events never arrive | Gzip middleware buffers the response | Register SSE routes outside the `Compress` middleware group |

## Finding Servers

With `roku_enabled=true`, each server listens on the first free UDP port from 8089 to 8098 (`access.go`) and answers the channel's broadcast with its HTTP port. `/info` then gives a library id and name. The id is how `DiscoveryTask` recognises the saved library at a new address, or notices that another one has taken over the old address.

A view that gets no answer fires `navAction` `{type: "lost"}`. `MainScene` then looks for the same library, wakes the PC once, and sets `reload` on the view when it is back. The view stack is left alone, so nobody loses their place.

The server also registers `_http._tcp.local.` over mDNS for other devices; Rokus can't use it.
