// The only thing the page can ask of the desktop app: its version, and to look
// for updates. Loaded where the app can update itself (see main.js).
const { contextBridge, ipcRenderer } = require('electron');

let changed = null; // the settings panel is drawn again on Save; only its latest version listens
ipcRenderer.on('updates:changed', (_, state) => changed?.(state));

contextBridge.exposeInMainWorld('desktopUpdates', {
  state: () => ipcRenderer.invoke('updates:state'),
  check: () => ipcRenderer.invoke('updates:check'),
  onChange: f => { changed = f; },
});
