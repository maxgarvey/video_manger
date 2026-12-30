// Desktop wrapper: runs the Go server, shows its web UI in a window and, on
// Windows, lives in the tray so the Roku can reach the library at any time.
const { app, BrowserWindow, Menu, Tray, dialog, nativeImage, powerSaveBlocker, shell } = require('electron');
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const { findPorts, request } = require('./net');
const updater = require('./updater');

const IS_WIN = process.platform === 'win32';
const CAN_UPDATE = IS_WIN && app.isPackaged;
const READY_TIMEOUT_MS = 30000;
const MAX_RESTARTS = 5; // within RESTART_WINDOW_MS
const RESTART_WINDOW_MS = 10 * 60 * 1000;

let ports = null; // { http, https }
let mainWindow = null;
let tray = null;
let goProcess = null;
let quitting = false;
let awakeBlocker = null;
let restarts = [];
let serverMode = true; // whether other devices may connect; the server remembers it

if (process.platform === 'darwin') {
  // Metal ANGLE fails to initialize on Intel Iris GPUs and silently falls back
  // to SwiftShader (pure software). OpenGL-backed ANGLE is hardware-accelerated
  // on all Intel Macs and is the correct choice here.
  app.commandLine.appendSwitch('use-angle', 'gl');

  // Bypass the GPU blocklist so hardware features aren't silently disabled.
  app.commandLine.appendSwitch('ignore-gpu-blocklist');

  // Silence Chromium's EGL device probe noise (eglQueryDeviceAttribEXT: Bad attribute).
  // Level 3 = FATAL only; doesn't affect console.log or the Go server's own logs.
  app.commandLine.appendSwitch('log-level', '3');

  // Enable VideoToolbox hardware decoding for H.264, HEVC, and VP9.
  app.commandLine.appendSwitch('enable-features',
    'VideoToolboxVideoDecoder,PlatformHEVCDecoderSupport,VideoToolboxVp9Decoding');

  // Eliminate an extra GPU memory copy per decoded video frame.
  app.commandLine.appendSwitch('enable-zero-copy');
}

// Prevent second instances — SQLite WAL doesn't tolerate two writers.
if (!app.requestSingleInstanceLock()) {
  app.quit();
  process.exit(0);
}

// ── Preferences ──────────────────────────────────────────────────────────────

const prefsPath = () => path.join(app.getPath('userData'), 'desktop.json');

function readPrefs() {
  try {
    return JSON.parse(fs.readFileSync(prefsPath(), 'utf8'));
  } catch {
    return {};
  }
}

function writePrefs(changes) {
  fs.writeFileSync(prefsPath(), JSON.stringify({ ...readPrefs(), ...changes }, null, 2));
}

// ── Go server ────────────────────────────────────────────────────────────────

function getBinaryPath() {
  const name = IS_WIN ? 'video_manger.exe' : 'video_manger';
  // Development: binary is in the repo root (built by `make build`).
  return app.isPackaged ? path.join(process.resourcesPath, name) : path.join(__dirname, '..', name);
}

function getDbPath() {
  // Explicit override via env var or --db= argv (allows pointing at an existing DB).
  if (process.env.VIDEO_MANGER_DB) return process.env.VIDEO_MANGER_DB;
  const dbArg = process.argv.find(a => a.startsWith('--db='));
  if (dbArg) return dbArg.slice('--db='.length);

  // Default: userData — ~/Library/Application Support/video-manger on macOS,
  // %APPDATA%\video-manger on Windows. cert.pem/key.pem are created beside it.
  const p = path.join(app.getPath('userData'), 'video_manger.db');
  migrateLegacyDb(p);
  return p;
}

// The product was renamed "Video Manager" → "Video Manger", which moved the
// userData dir. Copy the DB (and its WAL/SHM, if a previous run crashed) from
// the old location the first time the new location is empty.
function migrateLegacyDb(newDb) {
  if (fs.existsSync(newDb)) return;
  const oldDb = path.join(path.dirname(app.getPath('userData')), 'Video Manager', 'video_manger.db');
  if (!fs.existsSync(oldDb)) return;
  for (const suffix of ['', '-wal', '-shm']) {
    if (fs.existsSync(oldDb + suffix)) fs.copyFileSync(oldDb + suffix, newDb + suffix);
  }
}

function openLog() {
  const p = path.join(app.getPath('userData'), 'server.log');
  try {
    if (fs.statSync(p).size > 5 * 1024 * 1024) fs.renameSync(p, p + '.old');
  } catch { /* first run */ }
  return fs.createWriteStream(p, { flags: 'a' });
}

function startGoServer() {
  const bin = getBinaryPath();
  const args = [
    `--http-port=${ports.http}`,
    `--https-port=${ports.https}`,
    `--db=${getDbPath()}`,
    // The server shuts down cleanly when its stdin closes. Windows has no
    // SIGTERM, and this also covers this process crashing.
    '--exit-with-parent',
  ];
  if (IS_WIN) args.push('--enable-roku');

  // Bundled ffmpeg first, then whatever is installed. Windows environment keys
  // are case-insensitive but a copied object isn't, so reuse the existing key.
  const env = { ...process.env };
  const pathKey = Object.keys(env).find(k => k.toLowerCase() === 'path') || 'PATH';
  const extra = [path.join(process.resourcesPath, 'bin')];
  // Apps opened from Finder don't inherit the shell's PATH.
  if (process.platform === 'darwin') extra.push('/opt/homebrew/bin', '/usr/local/bin', '/opt/local/bin');
  env[pathKey] = [...extra, env[pathKey]].filter(Boolean).join(path.delimiter);

  const log = openLog();
  const child = spawn(bin, args, { env, stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
  goProcess = child;
  child.stdin.on('error', () => {}); // closed by the server exiting first
  for (const stream of [child.stdout, child.stderr]) {
    stream.on('data', d => {
      process.stdout.write(d);
      log.write(d);
    });
  }

  child.on('error', err => {
    const msg = err.code === 'ENOENT'
      ? `Binary not found at:\n${bin}\n\nRun "make build" first.`
      : err.message;
    dialog.showErrorBox('Failed to start Video Manger', msg);
    goProcess = null;
    app.quit();
  });

  child.on('exit', (code, signal) => {
    log.end();
    goProcess = null;
    if (quitting) return;
    const now = Date.now();
    restarts = restarts.filter(t => now - t < RESTART_WINDOW_MS);
    if (restarts.length >= MAX_RESTARTS) {
      dialog.showErrorBox('Video Manger keeps stopping',
        `Exit code: ${code ?? '—'}  signal: ${signal ?? '—'}\n\nDetails are in:\n${path.join(app.getPath('userData'), 'server.log')}`);
      app.quit();
      return;
    }
    restarts.push(now);
    setTimeout(async () => {
      if (quitting) return;
      startGoServer();
      if (await waitForServer() && mainWindow) mainWindow.reload();
    }, 1500);
  });
}

async function waitForServer() {
  const deadline = Date.now() + READY_TIMEOUT_MS;
  while (Date.now() < deadline) {
    try {
      const res = await request(ports.http, 'GET', '/info');
      if (res.status === 200 || res.status === 302) return true;
    } catch { /* not up yet */ }
    await new Promise(r => setTimeout(r, 250));
  }
  return false;
}

function stopGoServer() {
  return new Promise(resolve => {
    const child = goProcess;
    if (!child) return resolve();
    const timer = setTimeout(() => { child.kill(); resolve(); }, 6000);
    child.once('exit', () => { clearTimeout(timer); resolve(); });
    child.stdin.end();
  });
}

// Undoes stopping for an update that then wasn't allowed to install.
async function resumeGoServer() {
  quitting = false;
  if (!goProcess) startGoServer();
  if (await waitForServer() && mainWindow) mainWindow.reload();
}

// ── Window ───────────────────────────────────────────────────────────────────

function showWindow() {
  if (mainWindow) {
    if (mainWindow.isMinimized()) mainWindow.restore();
    mainWindow.show();
    mainWindow.focus();
    return;
  }
  mainWindow = new BrowserWindow({
    width: 1400,
    height: 900,
    title: 'Video Manger',
    autoHideMenuBar: true,
    webPreferences: {
      nodeIntegration: false,
      contextIsolation: true,
      ...(CAN_UPDATE && { preload: path.join(__dirname, 'preload.js') }),
      // Prevent Chromium from degrading media playback when the window loses focus.
      backgroundThrottling: false,
    },
  });
  mainWindow.loadURL(`http://localhost:${ports.http}`);
  mainWindow.webContents.setWindowOpenHandler(({ url }) => {
    if (/^https?:/.test(url)) shell.openExternal(url);
    return { action: 'deny' };
  });
  // Settings can change server mode too; catch up before the tray is next used.
  mainWindow.on('blur', () => { if (tray) refreshServerMode(); });
  mainWindow.on('closed', () => {
    mainWindow = null;
    if (IS_WIN && tray && !quitting && !readPrefs().toldAboutTray) {
      writePrefs({ toldAboutTray: true });
      tray.displayBalloon({
        title: 'Video Manger is still running',
        content: `${serverMode ? 'Your Roku can keep playing. ' : ''}Right-click this icon to quit.`,
      });
    }
  });

  // Cmd+Option+I / Ctrl+Alt+I — open DevTools for diagnosing GPU/media issues.
  mainWindow.webContents.on('before-input-event', (_, input) => {
    if ((input.meta || input.control) && input.alt && input.key.toLowerCase() === 'i') {
      mainWindow.webContents.toggleDevTools();
    }
  });
}

async function chooseFolder() {
  const result = await dialog.showOpenDialog({
    title: 'Choose the folder with your movies',
    buttonLabel: 'Use this folder',
    properties: ['openDirectory'],
  });
  if (result.canceled || !result.filePaths.length) return;
  try {
    const res = await request(ports.http, 'POST', '/directories',
      new URLSearchParams({ path: result.filePaths[0] }).toString());
    if (res.status !== 200) throw new Error(res.body.trim() || `status ${res.status}`);
    if (mainWindow) mainWindow.reload();
  } catch (err) {
    dialog.showErrorBox('Could not add that folder', err.message);
  }
}

async function hasFolders() {
  try {
    const res = await request(ports.http, 'GET', '/api/directories');
    return res.status !== 200 || (JSON.parse(res.body) || []).length > 0;
  } catch {
    return true; // don't nag when unsure
  }
}

// ── Always-on behaviour (Windows) ────────────────────────────────────────────

const LOGIN_ARGS = ['--hidden'];

const startsAtLogin = () => app.getLoginItemSettings({ args: LOGIN_ARGS }).openAtLogin;
const setStartAtLogin = on => app.setLoginItemSettings({ openAtLogin: on, args: LOGIN_ARGS });

async function refreshServerMode() {
  const before = serverMode;
  try {
    const res = await request(ports.http, 'GET', '/server-mode');
    if (res.status === 200) serverMode = JSON.parse(res.body).on;
  } catch { /* keep the last known state */ }
  updateKeepAwake();
  if (serverMode !== before) updateTrayMenu(); // may be open right now
}

async function setServerMode(on) {
  try {
    const res = await request(ports.http, 'POST', '/server-mode', new URLSearchParams({ on }).toString());
    if (res.status !== 200) throw new Error(res.body.trim() || `status ${res.status}`);
    mainWindow?.webContents.executeJavaScript(
      "htmx.ajax('GET', '/settings', {target: '#settings-panel', swap: 'innerHTML'}); 0").catch(() => {});
  } catch (err) {
    dialog.showErrorBox('Could not change server mode', err.message);
    updateTrayMenu(); // untick what the click ticked
  }
  await refreshServerMode();
}

// Only a PC that is serving other devices needs to stay awake.
function updateKeepAwake() {
  if (IS_WIN) setKeepAwake(serverMode && readPrefs().keepAwake !== false);
}

function setKeepAwake(on) {
  if (on && awakeBlocker === null) {
    // Stops the PC from sleeping; the screen may still turn off.
    awakeBlocker = powerSaveBlocker.start('prevent-app-suspension');
  } else if (!on && awakeBlocker !== null) {
    powerSaveBlocker.stop(awakeBlocker);
    awakeBlocker = null;
  }
}

function createTray() {
  const icon = nativeImage.createFromPath(path.join(__dirname, 'tray.png'));
  tray = new Tray(icon);
  tray.setToolTip(`Video Manger ${app.getVersion()}`);
  tray.on('click', showWindow);
  tray.on('balloon-click', () => { if (updater.isReady()) updater.check('manual'); });
  updateTrayMenu();
}

function updateTrayMenu() {
  if (!tray) return;
  tray.setContextMenu(Menu.buildFromTemplate([
    { label: 'Open Video Manger', click: showWindow },
    { label: 'Add movie folder…', click: chooseFolder },
    { type: 'separator' },
    {
      label: 'Server mode (share with my network)',
      type: 'checkbox',
      checked: serverMode,
      click: item => setServerMode(item.checked),
    },
    {
      label: 'Start when I sign in',
      type: 'checkbox',
      checked: startsAtLogin(),
      click: item => setStartAtLogin(item.checked),
    },
    {
      label: 'Keep this PC awake',
      type: 'checkbox',
      checked: readPrefs().keepAwake !== false,
      click: item => {
        writePrefs({ keepAwake: item.checked });
        updateKeepAwake();
      },
    },
    { type: 'separator' },
    ...(app.isPackaged ? [updater.menuItem()] : []),
    { label: 'Quit', click: () => app.quit() },
  ]));
}

// ── App lifecycle ────────────────────────────────────────────────────────────

// `"Video Manger.exe" --update` updates the running app without asking.
app.on('second-instance', (_, argv) => {
  if (argv.includes('--update')) {
    if (IS_WIN && app.isPackaged && tray) updater.check('install');
  } else if (ports) {
    showWindow();
  }
});

app.whenReady().then(async () => {
  // Fixed ports, so the Roku and bookmarks keep working between launches.
  ports = await findPorts();
  startGoServer();
  if (!await waitForServer()) {
    if (quitting) return;
    dialog.showErrorBox('Startup failed', `The server did not start on port ${ports.http}.`);
    app.quit();
    return;
  }

  if (IS_WIN) {
    if (app.isPackaged && !readPrefs().loginItemSet) {
      setStartAtLogin(true);
      writePrefs({ loginItemSet: true });
    }
    createTray();
    await refreshServerMode();
    if (CAN_UPDATE) {
      updater.start({
        stopServer: () => { quitting = true; return stopGoServer(); },
        resumeServer: resumeGoServer,
        notify: (title, content) => tray.displayBalloon({ title, content }),
        changed: () => {
          updateTrayMenu();
          mainWindow?.webContents.send('updates:changed', updater.state());
        },
        isOurPage: url => new URL(url).origin === `http://localhost:${ports.http}`,
      });
    }
  }

  if (!process.argv.includes('--hidden')) {
    showWindow();
    if (IS_WIN && !await hasFolders()) chooseFolder();
  }

  // macOS: re-create window when dock icon is clicked with no windows open.
  app.on('activate', () => {
    if (BrowserWindow.getAllWindows().length === 0) showWindow();
  });
});

// Closing the window leaves the server running: in the tray on Windows, in the
// Dock on macOS.
app.on('window-all-closed', () => {
  if (!IS_WIN && process.platform !== 'darwin') app.quit();
});

app.on('before-quit', event => {
  if (quitting) return;
  quitting = true;
  if (!goProcess) return;
  event.preventDefault();
  stopGoServer().then(() => app.quit());
});
