// Updates from GitHub Releases (Windows). Downloads happen in the background;
// installing restarts the app, so it waits for a click.
const { app, dialog, ipcMain } = require('electron');
const { autoUpdater } = require('electron-updater');
const fs = require('fs');
const path = require('path');
const { startInstaller } = require('./install');

const CHECK_EVERY_MS = 24 * 60 * 60 * 1000;

let hooks = null; // { stopServer, resumeServer, notify, changed, isOurPage }
let status = 'idle'; // idle | checking | downloading | ready | installing
let version = '';
let installer = ''; // path of the downloaded installer

function log(level, msg) {
  const line = `${new Date().toISOString()} ${level} ${msg && msg.stack ? msg.stack : msg}\n`;
  fs.appendFile(path.join(app.getPath('userData'), 'updater.log'), line, () => {});
}

function setStatus(s) {
  status = s;
  hooks.changed();
}

function info(message, detail) {
  return dialog.showMessageBox({ type: 'info', title: 'Video Manger', message, detail });
}

async function install() {
  setStatus('installing');
  await hooks.stopServer(); // the installer replaces the server's files
  // autoUpdater.quitAndInstall() would quit without waiting for the answer to
  // Windows' permission prompt, leaving nothing running after a No.
  if (await startInstaller(path.join(process.resourcesPath, 'elevate.exe'), installer)) {
    app.quit();
    return;
  }
  log('warn', 'the installer was not allowed to start');
  await hooks.resumeServer();
  setStatus('ready');
  await info('The update was not installed', 'Windows did not get permission to install it. Video Manger is still running, and you can try again whenever you like.');
}

async function offer() {
  const { response } = await dialog.showMessageBox({
    type: 'question',
    title: 'Video Manger',
    message: `Version ${version} is ready to install`,
    detail: 'Video Manger will restart, which stops anything playing on the Roku. Windows will ask for permission.',
    buttons: ['Install now', 'Later'],
    defaultId: 0,
    cancelId: 1,
  });
  if (response === 0) await install();
}

// mode: 'background' stays quiet unless there is an update, 'manual' always
// answers, 'install' updates without asking.
async function check(mode) {
  if (status === 'ready') return mode === 'install' ? install() : mode === 'manual' ? offer() : undefined;
  if (status !== 'idle') {
    if (mode === 'manual') await info('Already looking for updates', "You'll be told when one is ready.");
    return;
  }
  setStatus('checking');
  try {
    const result = await autoUpdater.checkForUpdates();
    if (!result || !result.isUpdateAvailable) {
      setStatus('idle');
      if (mode === 'manual') await info('You have the latest version', `Version ${app.getVersion()}`);
      return;
    }
    version = result.updateInfo.version;
    setStatus('downloading');
    if (mode === 'manual') hooks.notify('Downloading an update', `Version ${version} is on its way.`);
    [installer] = await result.downloadPromise;
    setStatus('ready');
  } catch (err) {
    log('error', err);
    setStatus('idle');
    if (mode === 'manual') {
      await info("Couldn't get updates", 'Check your internet connection and try again.\n\nDetails are in updater.log, next to server.log.');
    }
    return;
  }
  if (mode === 'install') await install();
  else if (mode === 'manual') await offer();
  else hooks.notify(`Version ${version} is ready`, 'Click here to install it.');
}

function menuItem() {
  const labels = {
    idle: 'Check for updates…',
    checking: 'Checking for updates…',
    downloading: `Downloading version ${version}…`,
    ready: `Install version ${version}…`,
    installing: 'Installing…',
  };
  return { label: labels[status], enabled: status === 'idle' || status === 'ready', click: () => check('manual') };
}

// For the button in the page's settings (preload.js).
const state = () => {
  const { label, enabled } = menuItem();
  return { version: app.getVersion(), label, enabled };
};

function start(h) {
  hooks = h;
  const answer = (channel, f) => ipcMain.handle(channel, e => {
    if (!e.senderFrame || !hooks.isOurPage(e.senderFrame.url)) throw new Error('not allowed');
    return f();
  });
  answer('updates:state', state);
  answer('updates:check', () => { check('manual'); });
  autoUpdater.autoDownload = true;
  autoUpdater.autoInstallOnAppQuit = false; // would raise a prompt during shutdown
  autoUpdater.logger = {
    info: m => log('info', m), warn: m => log('warn', m), error: m => log('error', m), debug: () => {},
  };
  autoUpdater.on('error', () => {}); // reported by check()
  setTimeout(() => check('background'), 60 * 1000);
  setInterval(() => check('background'), CHECK_EVERY_MS);
}

module.exports = { start, check, menuItem, state, isReady: () => status === 'ready' };
