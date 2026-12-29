// @vitest-environment node
import http from 'http';
import { afterEach, expect, test } from 'vitest';
import { findPorts, request } from '../../electron/net.js';

let server;
afterEach(() => server?.close());

const listen = handler => new Promise(resolve => {
  server = http.createServer(handler).listen(0, () => resolve(server.address().port));
});

test('findPorts skips a port that is in use', async () => {
  const busy = await listen(() => {});
  const free = busy > 60000 ? busy - 1000 : busy + 1000;
  const ports = await findPorts([busy, free]);
  expect(ports).toEqual({ http: free, https: free + 1 });
});

test('request posts a form body', async () => {
  const port = await listen((req, res) => {
    let b = '';
    req.on('data', d => { b += d; });
    req.on('end', () => res.end(`${req.method} ${req.url} ${b}`));
  });
  const res = await request(port, 'POST', '/directories', 'path=D%3A%5C');
  expect(res).toEqual({ status: 200, body: 'POST /directories path=D%3A%5C' });
});
