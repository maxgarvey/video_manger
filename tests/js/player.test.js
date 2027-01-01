import fs from 'fs';
import vm from 'vm';
import { beforeAll, beforeEach, expect, test, vi } from 'vitest';

const el = id => document.getElementById(id);
const range = (kind, keys, value) => keys.map(k => `<input id="${kind}-${k}-7" value="${value}"><span id="${kind}v-${k}-7"></span>`).join('');

beforeAll(() => { vm.runInThisContext(fs.readFileSync('static/js/player.js', 'utf8')); });
beforeEach(() => {
  localStorage.clear();
  window.fetch = globalThis.fetch = vi.fn(async () => ({ json: async () => ({ position: 42 }), text: async () => '<b>converting</b>' }));
  globalThis.progressBatcher = { enqueue: vi.fn() };
  globalThis.htmx = { swap: vi.fn((target, html) => { target.innerHTML = html; }) };
  document.body.innerHTML = `<div class="tab-pane"><div id="vid-wrap-7"><video id="vid-7"></video></div>
    ${range('cc', ['brightness', 'contrast', 'saturate', 'hue', 'sepia'], 100)}
    ${range('ac', ['vol', 'pan', 'comp', 'bass', 'lmid', 'mid', 'hmid', 'treble'], 0)}
    <button id="audio-btn-7"></button><div id="cc-custom-7"></div><div id="ac-custom-7"></div>
    <input type="radio" name="conv-format-7" value="mkv-copy" checked>
    <div id="conv-quality-7"><input type="radio" name="conv-quality-7" value="best" checked></div>
    <div id="convert-output-7"></div></div>`;
});

test('sets up a player: saved colours, presets and position', async () => {
  localStorage.setItem('vf-7', JSON.stringify({ b: 90, c: 100, s: 100, h: 5, p: 0 }));
  localStorage.setItem('vf-custom', JSON.stringify({ Dusk: {} }));
  initPlayer(7);
  expect(el('ccv-brightness-7').textContent).toBe('90%');
  expect(el('vid-wrap-7').style.filter).toContain('brightness(90%)');
  expect(el('cc-custom-7').textContent).toContain('Dusk');
  await new Promise(r => setTimeout(r));
  el('vid-7').dispatchEvent(new Event('loadedmetadata'));
  expect(el('vid-7').currentTime).toBe(42);
  el('vid-7').dispatchEvent(new Event('pause'));
  expect(progressBatcher.enqueue).toHaveBeenCalledWith(7, 42);
});

test('marks a video watched at its end, unless it loops', () => {
  initPlayer(7);
  fetch.mockClear();
  el('vid-7').loop = true;
  el('vid-7').dispatchEvent(new Event('ended'));
  expect(fetch).not.toHaveBeenCalled();
  el('vid-7').loop = false;
  el('vid-7').dispatchEvent(new Event('ended'));
  expect(fetch).toHaveBeenCalledWith('/videos/7/watched', { method: 'POST' });
});

test('converts with the chosen format', async () => {
  convUpdateQuality('7');
  expect(el('conv-quality-7').style.display).toBe('none');
  startConvert('7');
  const [url, req] = fetch.mock.calls[0];
  expect(url).toBe('/videos/7/convert');
  expect([req.body.get('format'), req.body.get('quality')]).toEqual(['mkv-copy', 'best']);
  await vi.waitFor(() => expect(el('convert-output-7').innerHTML).toBe('<b>converting</b>'));
});

test('reads trim times', () => {
  expect([trimParseSecs('1:02:03'), trimParseSecs('2:05'), trimParseSecs('7')]).toEqual([3723, 125, 7]);
  expect(trimParseSecs('')).toBeNaN();
  expect(trimFmt(65)).toBe('1:05');
});

// A handler calling a function no script defines fails only when it is used.
test('functions named in the page templates exist', () => {
  const scripts = ['app', 'player', 'library-extras', 'ctx-menu'].map(f => fs.readFileSync(`static/js/${f}.js`, 'utf8')).join('\n');
  const known = new Set(['if', 'function', 'for', 'fetch', 'alert', 'parseFloat', 'parseInt', 'Number', 'String', 'setTimeout', 'catch', 'confirm', 'encodeURIComponent', 'Date', 'Event', 'return', 'typeof']);
  for (const m of scripts.matchAll(/(?:function\s+|window\.)([A-Za-z_$][\w$]*)\s*(?:\(|=\s*function)/g)) known.add(m[1]);
  const missing = new Set();
  for (const page of ['index', 'player', 'video_list', 'video_group_items']) {
    const html = fs.readFileSync(`templates/${page}.html`, 'utf8');
    for (const [, code] of html.matchAll(/\son\w+="([^"]*)"/g)) {
      const local = new Set([...code.matchAll(/function\s+([\w$]+)/g)].map(m => m[1]));
      for (const [, name] of code.replace(/'[^']*'/g, "''").matchAll(/(?<![.\w$])([A-Za-z_$][\w$]*)\s*\(/g))
        if (!known.has(name) && !local.has(name)) missing.add(`${page}: ${name}`);
    }
  }
  expect([...missing]).toEqual([]);
});
