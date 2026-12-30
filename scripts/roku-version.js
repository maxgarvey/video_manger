// Gives the Roku channel the app's version number. Run by `npm version`.
const fs = require('fs');
const path = require('path');

const root = path.join(__dirname, '..');
const { version } = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
const [major, minor, build] = version.split('.');
const file = path.join(root, 'roku', 'manifest');
const manifest = fs.readFileSync(file, 'utf8')
  .replace(/^major_version=.*$/m, `major_version=${major}`)
  .replace(/^minor_version=.*$/m, `minor_version=${minor}`)
  .replace(/^build_version=.*$/m, `build_version=${build}`);
fs.writeFileSync(file, manifest);
