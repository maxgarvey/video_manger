const { app, BrowserWindow, dialog } = require('electron');
const { spawn } = require('child_process');
const path = require('path');
const net = require('net');
const fs = require('fs');

const READY_TIMEOUT_MS = 15000;

let httpPort = null;
let httpsPort = null;

function findFreePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.listen(0, '127.0.0.1', () => {
      const port = server.address().port;
      server.close(() => resolve(port));
    });
    server.on('error', reject);
  });
}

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

let mainWindow = null;
let goProcess = null;

function getBinaryPath() {
  if (app.isPackaged) {
    return path.join(process.resourcesPath, 'video_manger');
  }
  // Development: binary is in the repo root (built by `make build`).
  return path.join(__dirname, '..', 'video_manger');
}

function getDbPath() {
  console.log('[db] process.argv:', process.argv);
  console.log('[db] VIDEO_MANGER_DB env:', process.env.VIDEO_MANGER_DB ?? '(not set)');

  // Explicit override via env var or --db= argv (allows pointing at an existing DB).
  if (process.env.VIDEO_MANGER_DB) {
    const p = process.env.VIDEO_MANGER_DB;
    console.log('[db] using VIDEO_MANGER_DB:', p, '| exists:', fs.existsSync(p));
    return p;
  }
  const dbArg = process.argv.find(a => a.startsWith('--db='));
  if (dbArg) {
    const p = dbArg.slice('--db='.length);
    console.log('[db] using --db= arg:', p, '| exists:', fs.existsSync(p));
    return p;
  }

  // Default: userData is ~/Library/Application Support/Video Manger —
  // a writable directory. cert.pem/key.pem are derived from the same dir.
  const p = path.join(app.getPath('userData'), 'video_manger.db');
  migrateLegacyDb(p);
  console.log('[db] using default userData path:', p, '| exists:', fs.existsSync(p));
  return p;
}

// The product was renamed "Video Manager" → "Video Manger", which moved the
// userData dir. Copy the DB (and its WAL/SHM, if a previous run crashed) from
// the old location the first time the new location is empty.
function migrateLegacyDb(newDb) {
  if (fs.existsSync(newDb)) return;
  const oldDir = path.join(path.dirname(app.getPath('userData')), 'Video Manager');
  const oldDb = path.join(oldDir, 'video_manger.db');
  if (!fs.existsSync(oldDb)) return;
  console.log('[db] migrating DB from legacy userData dir:', oldDir);
  for (const suffix of ['', '-wal', '-shm']) {
    if (fs.existsSync(oldDb + suffix)) {
      fs.copyFileSync(oldDb + suffix, newDb + suffix);
    }
  }
}

function waitForPort(port) {
  return new Promise((resolve, reject) => {
    const deadline = Date.now() + READY_TIMEOUT_MS;
    function attempt() {
      const sock = net.createConnection({ port, host: '127.0.0.1' });
      sock.once('connect', () => { sock.destroy(); resolve(); });
      sock.once('error', () => {
        sock.destroy();
        if (Date.now() >= deadline) {
          reject(new Error(
            `Server did not start on port ${port} within ${READY_TIMEOUT_MS / 1000}s.\n` +
            `Port may already be in use. Check that no other instance is running.`
          ));
          return;
        }
        setTimeout(attempt, 250);
      });
    }
    attempt();
  });
}

function startGoServer() {
  const bin = getBinaryPath();
  const db = getDbPath();
  const args = [
    `--http-port=${httpPort}`,
    `--https-port=${httpsPort}`,
    `--db=${db}`,
  ];

  console.log('[server] binary:', bin, '| exists:', fs.existsSync(bin));
  console.log('[server] args:', args);

  goProcess = spawn(bin, args, { stdio: ['ignore', 'pipe', 'pipe'] });

  goProcess.stdout.on('data', (d) => process.stdout.write(d));
  goProcess.stderr.on('data', (d) => process.stderr.write(d));

  goProcess.on('error', (err) => {
    const msg = err.code === 'ENOENT'
      ? `Binary not found at:\n${bin}\n\nRun "make build" first.`
      : err.message;
    dialog.showErrorBox('Failed to start video_manger', msg);
    app.quit();
  });

  goProcess.on('exit', (code, signal) => {
    // Normal shutdown path: before-quit sends SIGTERM; Go exits 0 or with signal.
    if (signal === 'SIGTERM' || code === 0) return;
    dialog.showErrorBox(
      'video_manger stopped unexpectedly',
      `Exit code: ${code ?? '—'}  signal: ${signal ?? '—'}`
    );
    app.quit();
  });
}

function createWindow() {
  mainWindow = new BrowserWindow({
    width: 1400,
    height: 900,
    title: 'Video Manger',
    webPreferences: {
      nodeIntegration: false,
      contextIsolation: true,
      // Prevent Chromium from degrading media playback when the window loses focus.
      backgroundThrottling: false,
    },
  });

  mainWindow.loadURL(`http://localhost:${httpPort}`);
  mainWindow.on('closed', () => { mainWindow = null; });

  // Cmd+Option+I — open DevTools for diagnosing GPU/media issues (e.g. chrome://gpu).
  mainWindow.webContents.on('before-input-event', (_, input) => {
    if (input.meta && input.alt && input.key === 'i') {
      mainWindow.webContents.toggleDevTools();
    }
  });
}

// Focus existing window if a second instance is launched.
app.on('second-instance', () => {
  if (!mainWindow) return;
  if (mainWindow.isMinimized()) mainWindow.restore();
  mainWindow.focus();
});

app.whenReady().then(async () => {
  app.getGPUInfo('complete').then(info => {
    console.log('[gpu] full info:', JSON.stringify(info, null, 2));
  });

  [httpPort, httpsPort] = await Promise.all([findFreePort(), findFreePort()]);
  startGoServer();

  try {
    await waitForPort(httpPort);
  } catch (err) {
    dialog.showErrorBox('Startup failed', err.message);
    app.quit();
    return;
  }

  createWindow();

  // macOS: re-create window when dock icon is clicked with no windows open.
  app.on('activate', () => {
    if (BrowserWindow.getAllWindows().length === 0) createWindow();
  });
});

app.on('window-all-closed', () => {
  if (process.platform !== 'darwin') app.quit();
});

app.on('before-quit', () => {
  if (goProcess) goProcess.kill('SIGTERM');
});
