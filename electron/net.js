// Port selection and loopback requests; free of Electron so it can be tested.
const http = require('http');
const net = require('net');

const CANDIDATES = [8080, 8090, 8180, 8280, 18080];

function isFree(port) {
  return new Promise(resolve => {
    const server = net.createServer();
    server.once('error', () => resolve(false));
    server.listen(port, () => server.close(() => resolve(true)));
  });
}

// First candidate where both the HTTP port and the one after it (HTTPS) are free.
async function findPorts(candidates = CANDIDATES) {
  for (const port of candidates) {
    if (await isFree(port) && await isFree(port + 1)) return { http: port, https: port + 1 };
  }
  throw new Error(`No free port among ${candidates.join(', ')}`);
}

function request(port, method, path, body) {
  return new Promise((resolve, reject) => {
    const req = http.request({
      host: '127.0.0.1', port, method, path, timeout: 10000,
      headers: body === undefined ? {} : {
        'Content-Type': 'application/x-www-form-urlencoded',
        'Content-Length': Buffer.byteLength(body),
      },
    }, res => {
      let text = '';
      res.setEncoding('utf8');
      res.on('data', d => { text += d; });
      res.on('end', () => resolve({ status: res.statusCode, body: text }));
    });
    req.on('timeout', () => req.destroy(new Error('timed out')));
    req.on('error', reject);
    req.end(body);
  });
}

module.exports = { findPorts, isFree, request };
