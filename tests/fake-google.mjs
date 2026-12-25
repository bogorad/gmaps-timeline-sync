#!/usr/bin/env node
// A fake Google for the VM test and for manual tests: login, backup download,
// and Places API. All data is invented.
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';

const port = Number(process.env.PORT || 18080);
// MASTER_FILE lets a test use a token that is not in the Nix store.
const master = process.env.MASTER_FILE ? fs.readFileSync(process.env.MASTER_FILE, 'utf8').trim() : 'synthetic-master';
const key = Buffer.from(Array.from({ length: 32 }, (_, i) => i));
const now = Math.floor(Date.now() / 1000);

function varint(value) { let n = BigInt(value); const out = []; do { let b = Number(n & 0x7fn); n >>= 7n; if (n) b |= 0x80; out.push(b); } while (n); return Buffer.from(out); }
function fv(number, value) { return Buffer.concat([varint(number * 8), varint(value)]); }
function fb(number, ...parts) { const data = Buffer.concat(parts.map(part => Buffer.from(part))); return Buffer.concat([varint(number * 8 + 2), varint(data.length), data]); }
function fixed32(number, value) { const b = Buffer.alloc(4); b.writeInt32LE(value); return Buffer.concat([varint(number * 8 + 5), b]); }
function fixed64(number, value) { const b = Buffer.alloc(8); b.writeBigUInt64LE(value); return Buffer.concat([varint(number * 8 + 1), b]); }
function int32s(value) { const b = Buffer.alloc(4); b.writeInt32LE(value); return b; }

function segment(start, end, body) { return Buffer.concat([fb(1, fv(1, start)), fb(2, fv(1, end)), fb(3, body), fv(7, 0)]); }
// Data goes out 48 hours behind the newest entry, so the last row is recent.
const pathStart = now - 131 * 3600;
const visitStart = now - 130 * 3600;
const recentStart = now - 24 * 3600;
const rows = [
  { id: 'synthetic-path', type: 3, start: pathStart, end: pathStart + 600,
    body: fb(3, fb(4, int32s(123456789)), fb(5, int32s(234567890)), fb(6, [0])) },
  { id: 'synthetic-visit', type: 1, start: visitStart, end: visitStart + 600,
    body: fb(1, fb(4, fb(1, fixed64(1, 17n), fixed64(2, 18n)), fb(5, fixed32(1, 123456789), fixed32(2, 234567890)))) },
  { id: 'synthetic-recent', type: 3, start: recentStart, end: recentStart + 600,
    body: fb(3, fb(4, int32s(123456789)), fb(5, int32s(234567890)), fb(6, [0])) },
];

function snapshot() {
  const columns = ['segment_id', 'start_timestamp_seconds', 'end_timestamp_seconds', 'segment_type', 'semantic_segment'];
  return Buffer.concat([
    fb(1, 'semantic_segment_table'),
    ...columns.map(column => fb(4, column)),
    ...rows.map(row => fb(5, ...[fb(3, row.id), fv(1, row.start), fv(1, row.end), fv(1, row.type), fb(4, segment(row.start, row.end, row.body))].map(value => fb(1, value)))),
    fv(6, 1),
    fb(7, 'SyntheticPhone'),
  ]);
}

function response() {
  const inner = Buffer.concat([fb(1, 'type.googleapis.com/google.internal.ExternalDbSync'), fb(2, fb(3, snapshot()))]);
  const iv = Buffer.alloc(12, 1);
  const cipher = crypto.createCipheriv('aes-256-gcm', key, iv);
  const encrypted = Buffer.concat([iv, cipher.update(inner), cipher.final(), cipher.getAuthTag()]);
  const outer = [fb(1, 'type.googleapis.com/google.internal.GellerE2eeElement'), fb(2, fb(1, encrypted))];
  const element = [fb(2, '1;semantic_segment_table;1;1024'), fb(3, ...outer)];
  return fb(1, fb(2, fb(5, ...element)));
}
function frame(data) { const header = Buffer.alloc(5); header.writeUInt32BE(data.length, 1); return Buffer.concat([header, data]); }

http.createServer((request, reply) => {
  let body = '';
  request.on('data', chunk => { body += chunk; });
  request.on('end', () => {
    if (request.url === '/health') return reply.end('ok');
    if (request.url === '/auth') {
      if (new URLSearchParams(body).get('EncryptedPasswd') !== master) { reply.writeHead(403); return reply.end('Error=BadAuthentication\n'); }
      return reply.end('Auth=synthetic-token\n');
    }
    if (request.url === '/sync') {
      reply.writeHead(200, { 'content-type': 'application/grpc', 'grpc-status': '0' });
      return reply.end(frame(response()));
    }
    if (request.url.startsWith('/places/')) {
      if (request.headers['x-goog-api-key'] === 'refused-key') { reply.writeHead(403); return reply.end('PERMISSION_DENIED'); }
      reply.writeHead(200, { 'content-type': 'application/json' });
      return reply.end(JSON.stringify({ displayName: { text: 'Synthetic Place' }, formattedAddress: '1 Sample Road, 90210 Exampletown, Exampleland' }));
    }
    reply.writeHead(404);
    reply.end();
  });
}).listen(port, '127.0.0.1');
