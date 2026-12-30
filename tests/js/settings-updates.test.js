import fs from 'fs';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';

// The Updates section of templates/settings.html, which needs no template data.
const html = fs.readFileSync('templates/settings.html', 'utf8');
const markup = html.match(/<div id="app-updates"[\s\S]*?<\/div>/)[0];
const script = html.match(/<script>\s*(if \(window\.desktopUpdates\)[\s\S]*?)<\/script>/)[1];
const draw = () => { document.body.innerHTML = markup; window.eval(script); };
const button = () => document.getElementById('app-update-check');

let bridge, listener;
beforeEach(() => {
  bridge = {
    state: vi.fn(async () => ({ version: '1.3.1', label: 'Check for updates…', enabled: true })),
    check: vi.fn(),
    onChange: f => { listener = f; },
  };
});
afterEach(() => { delete window.desktopUpdates; });

test('a browser without the desktop app sees nothing', () => {
  draw();
  expect(document.getElementById('app-updates').hidden).toBe(true);
});

test('the desktop app shows its version and what an update is doing', async () => {
  window.desktopUpdates = bridge;
  draw();
  await vi.waitFor(() => expect(document.getElementById('app-updates').hidden).toBe(false));
  expect(document.getElementById('app-version').textContent).toBe('1.3.1');
  expect(button().disabled).toBe(false);
  listener({ version: '1.3.1', label: 'Downloading version 1.3.2…', enabled: false });
  expect(button().textContent).toBe('Downloading version 1.3.2…');
  expect(button().disabled).toBe(true);
});
