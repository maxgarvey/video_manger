import fs from 'fs';
import { afterEach, expect, test, vi } from 'vitest';

// The Roku app section of templates/settings.html, which needs no template data.
const html = fs.readFileSync('templates/settings.html', 'utf8').match(/<div id="roku-app"[\s\S]*?{{end}}/)[0];
const markup = html.match(/^[\s\S]*?(?=<script>)/)[0];
const script = html.match(/<script>([\s\S]*?)<\/script>/)[1];
const el = id => document.getElementById(id);
const reply = (status, body) => ({ ok: status < 400, json: async () => body, text: async () => body });
const old = { address: '192.168.1.5', installed: '0', latest: '1.3.1', available: true, ready: true, updating: false, error: '' };

async function draw(...replies) {
  window.fetch = vi.fn();
  replies.forEach(r => window.fetch.mockResolvedValueOnce(r));
  document.body.innerHTML = markup;
  window.eval(script);
  await vi.waitFor(() => expect(el('roku-app').style.display).toBe('flex'));
}
afterEach(() => { delete window.fetch; vi.restoreAllMocks(); });

test('asks for the password first, and shows why it was refused', async () => {
  await draw(reply(200, { ...old, ready: false }), reply(422, "The Roku didn't accept that password."), reply(200, old));
  expect(el('roku-app-update').hidden).toBe(true);
  expect(el('roku-app-setup').style.display).toBe('flex');
  el('roku-app-password').value = 'x';
  el('roku-app-setup').onsubmit(new Event('submit'));
  await vi.waitFor(() => expect(el('roku-app-note').textContent).toContain("didn't accept"));
  el('roku-app-setup').onsubmit(new Event('submit'));
  await vi.waitFor(() => expect(el('roku-app-update').hidden).toBe(false));
  expect(el('roku-app-setup').style.display).toBe('none');
});

test('updates only after a yes', async () => {
  window.confirm = vi.fn(() => false);
  await draw(reply(200, old), reply(202, { ...old, updating: true }));
  el('roku-app-update').click();
  expect(window.fetch).toHaveBeenCalledTimes(1);
  window.confirm.mockReturnValue(true);
  el('roku-app-update').click();
  await vi.waitFor(() => expect(el('roku-app-update').textContent).toBe('Updating…'));
  expect(window.fetch.mock.calls[1]).toEqual(['/roku/update', { method: 'POST' }]);
});
