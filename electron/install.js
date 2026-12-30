// Starts the downloaded Windows installer; free of Electron so it can be tested.
const { spawn } = require('child_process');

// elevate.exe shows Windows' permission prompt and exits once it is answered:
// 0 if the installer started. Resolves to whether it did.
function startInstaller(elevate, installer) {
  return new Promise(resolve => {
    const child = spawn(elevate, [installer, '--updated', '/S', '--force-run'], { detached: true, stdio: 'ignore' });
    child.once('error', () => resolve(false));
    child.once('exit', code => resolve(code === 0));
  });
}

module.exports = { startInstaller };
