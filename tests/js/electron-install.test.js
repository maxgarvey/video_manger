import fs from 'fs';
import os from 'os';
import path from 'path';
import { expect, test } from 'vitest';
import { startInstaller } from '../../electron/install.js';

// Stands in for elevate.exe: node runs the "installer" script it is given.
function script(code) {
  const p = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'vm-')), 'installer.js');
  fs.writeFileSync(p, code);
  return p;
}

test('reports whether the installer was allowed to start', async () => {
  const wanted = "process.exit(process.argv.slice(2).join(' ') === '--updated /S --force-run' ? 0 : 3)";
  expect(await startInstaller(process.execPath, script(wanted))).toBe(true);
  expect(await startInstaller(process.execPath, script('process.exit(1223)'))).toBe(false); // prompt refused
  expect(await startInstaller('/no/such/elevate.exe', 'x')).toBe(false);
});
