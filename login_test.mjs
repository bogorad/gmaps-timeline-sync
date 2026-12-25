import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';

// Node cannot import a file without extension from a test on all versions, so
// the test loads the program as a module by its text.
const source = fs.readFileSync(new URL('./gmaps-timeline-login', import.meta.url), 'utf8').replace(/^#![^\n]*\n/, '')
  .replaceAll('fileURLToPath(import.meta.url)', '""');
const login = await import('data:text/javascript;base64,' + Buffer.from(source).toString('base64'));

function varint(value) { let n = BigInt(value); const out = []; do { let b = Number(n & 0x7fn); n >>= 7n; if (n) b |= 0x80; out.push(b); } while (n); return Buffer.from(out); }
function fieldBytes(number, value) { const b = Buffer.from(value); return Buffer.concat([varint(number * 8 + 2), varint(b.length), b]); }
function folsom(domain, key) {
  const domainData = fieldBytes(1, fieldBytes(1, key));
  return fieldBytes(1, Buffer.concat([fieldBytes(1, domain), fieldBytes(2, domainData)]));
}
function capture(isTTY = false) {
  let data = '';
  return { isTTY, write(value) { data += value; }, data: () => data };
}
function temporary(t) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'login-test-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  return root;
}
// fakeGoogle answers the two auth requests.
async function fakeGoogle(t, answer) {
  const received = [];
  const server = http.createServer((request, response) => {
    let body = '';
    request.on('data', chunk => { body += chunk; });
    request.on('end', () => {
      const form = new URLSearchParams(body);
      received.push({ version: request.httpVersion, agent: request.headers['user-agent'], form });
      response.end(answer(form));
    });
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  return { endpoint: `http://127.0.0.1:${server.address().port}/auth`, received };
}
const goodAnswer = form => (form.get('service') === 'ac2dm'
  ? 'Token=master-example\nEmail=sample@example.com\n'
  : 'Auth=https://accounts.example/signed-in\n');

// FakeBrowser behaves as the two pages of Google.
class FakeBrowser {
  constructor(payload) {
    this.payload = payload;
    this.listeners = new Map();
    this.sent = [];
    this.closed = false;
  }
  on(method, listener) { this.listeners.set(method, listener); }
  async send(method, params) {
    this.sent.push([method, params]);
    if (method === 'Network.getCookies') return { cookies: [{ name: 'oauth_token', value: 'oauth2_4/example', domain: '.accounts.example', path: '/' }] };
    if (method === 'Page.navigate' && params.url.endsWith('/signed-in')) {
      this.listeners.get('Runtime.bindingCalled')({ name: '__gmapsLoginCall', payload: JSON.stringify({ name: 'setVaultSharedKeys', args: ['account', JSON.stringify(this.payload)] }) });
    }
    return {};
  }
}
const material = byte => Buffer.alloc(32, byte).toString('base64');
const payload = { on_device_location_history: [{ epoch: 1, key: material(3) }, { epoch: 8, key: { keyMaterial: material(9) } }] };

test('complete login with a fake browser and a fake server', async t => {
  const google = await fakeGoogle(t, goodAnswer);
  const browser = new FakeBrowser(payload);
  let closes = 0;
  const out = path.join(temporary(t), 'credentials.json');
  const stderr = capture();
  await login.main(['--start-browser', 'unused', '--out', out, '--android-id', '0123456789abcdef'], {
    oauthEndpoint: google.endpoint, stderr,
    openBrowser: async options => { assert.equal(options.port, 0); return { cdp: browser, close: async () => { closes++; } }; },
  });
  assert.equal(closes, 1);
  assert.equal(fs.statSync(out).mode & 0o777, 0o600);
  assert.deepEqual(JSON.parse(fs.readFileSync(out, 'utf8')), {
    email: 'sample@example.com', android_id: '0123456789abcdef', master_token: 'master-example', key: material(9),
  });
  const [exchange, oauth] = google.received;
  assert.equal(exchange.version, '1.1');
  assert.equal(exchange.agent, 'GoogleAuth/1.4');
  assert.deepEqual(Object.fromEntries(exchange.form), {
    accountType: 'HOSTED_OR_GOOGLE', has_permission: '1', add_account: '1', ACCESS_TOKEN: '1', Token: 'oauth2_4/example',
    service: 'ac2dm', source: 'android', androidId: '0123456789abcdef', device_country: 'us', operatorCountry: 'us',
    lang: 'en', sdk_version: '17', google_play_services_version: '240913000',
    client_sig: '38918a453d07199354f8b19af05ec6562ced5788', callerSig: '38918a453d07199354f8b19af05ec6562ced5788',
    droidguard_results: 'dummy123',
  });
  assert.equal(oauth.form.get('EncryptedPasswd'), 'master-example');
  assert.equal(oauth.form.get('app'), 'com.google.android.gms');
  assert.match(oauth.form.get('service'), /^weblogin:continue=https%3A%2F%2Faccounts\.google\.com%2Fencryption%2Funlock%2Fandroid%3Fkdi%3D/);
  const methods = browser.sent.map(([method]) => method);
  assert.ok(methods.includes('Network.deleteCookies'), 'the oauth_token cookie stays');
  assert.ok(methods.includes('Runtime.addBinding') && methods.includes('Page.addScriptToEvaluateOnNewDocument'));
  assert.ok(!stderr.data().includes('master-example') && !stderr.data().includes(material(9)));
});

test('token file and key store need no browser', async t => {
  const google = await fakeGoogle(t, goodAnswer);
  const root = temporary(t);
  const oauth = path.join(root, 'oauth.txt');
  fs.writeFileSync(oauth, 'oauth2_4/example\n');
  const store = path.join(root, 'FolsomKeyStore.pb');
  fs.writeFileSync(store, folsom('on_device_location_history', Buffer.alloc(32, 7)));
  const stdout = capture();
  await login.main(['--email', 'other@example.com', '--oauth-token-file', oauth, '--folsom-file', store, '--stdout'], {
    oauthEndpoint: google.endpoint, stdout, stderr: capture(), openBrowser: () => assert.fail('a browser was opened'),
  });
  const credentials = JSON.parse(stdout.data());
  assert.equal(credentials.email, 'other@example.com');
  assert.equal(credentials.key, material(7));
  assert.match(credentials.android_id, /^[0-9a-f]{16}$/);
  assert.equal(google.received[0].form.get('Email'), 'other@example.com');
});

test('refusals', async t => {
  const root = temporary(t);
  const file = path.join(root, 'credentials.json');
  const credentials = { email: 'sample@example.com', android_id: '0123456789abcdef', master_token: 'master', key: material(0) };
  login.outputCredentials(credentials, { out: file }, capture(), capture());
  assert.throws(() => login.outputCredentials(credentials, { out: file }, capture(), capture()), /exists/);
  fs.chmodSync(file, 0o644);
  login.outputCredentials(credentials, { out: file, force: true }, capture(), capture());
  assert.equal(fs.statSync(file).mode & 0o777, 0o600);
  const never = () => assert.fail('a browser was opened');
  await assert.rejects(login.main(['--port', '9222', '--out', file], { openBrowser: never }), /exists/);
  await assert.rejects(login.main(['--stdout'], { stdout: capture(true), openBrowser: never }), /terminal/);
  await assert.rejects(login.main(['--stdout', '--android-id', 'x'], { stdout: capture(), openBrowser: never }), /hexadecimal/);
  assert.throws(() => login.parseArgs(['--stdout', '--out', 'x']), /exactly one/);
  assert.throws(() => login.parseArgs([]), /exactly one/);
  assert.throws(() => login.parseArgs(['--port', '0', '--stdout']), /1 to 65535/);
  assert.throws(() => login.parseArgs(['--stdout', '--bogus']), /unknown option/);
  const google = await fakeGoogle(t, () => 'Error=BadAuthentication\n');
  const oauth = path.join(root, 'oauth.txt');
  fs.writeFileSync(oauth, 'oauth2_4/used\n');
  await assert.rejects(login.main(['--stdout', '--oauth-token-file', oauth], { oauthEndpoint: google.endpoint, stdout: capture() }), /sign in again/);
});

test('key selection takes the highest epoch of the domain only', () => {
  const byteMap = Object.fromEntries([...Buffer.alloc(32, 2)].map((value, index) => [String(index), value]));
  const selected = login.selectDomainKey({
    on_device_location_history: [{ epoch: 4, key: { keyMaterial: material(1) } }, { epoch: 12, key: { keyMaterial: byteMap } }],
    other_domain: [{ epoch: 99, key: material(5) }],
  }, 'on_device_location_history');
  assert.equal(selected.epoch, 12);
  assert.deepEqual(selected.key, Buffer.alloc(32, 2));
  assert.throws(() => login.selectDomainKey({ other_domain: [{ epoch: 1, key: material(5) }] }, 'on_device_location_history'), /no 32-byte key/);
});

test('a key store without the domain is refused', () => {
  assert.throws(() => login.keyFromFolsom(folsom('other_domain', Buffer.alloc(32, 1))), /no 32-byte key/);
  assert.throws(() => login.keyFromFolsom(Buffer.from([0x08, 0x01])), /no 32-byte key/);
});

test('test addresses must be on the loopback', () => {
  process.env.TEST_ADDRESS = 'https://elsewhere.example';
  assert.equal(login.testAddress('TEST_ADDRESS', 'kept'), 'kept');
  process.env.TEST_ADDRESS = 'http://127.0.0.1:1/x';
  assert.equal(login.testAddress('TEST_ADDRESS', 'kept'), 'http://127.0.0.1:1/x');
});

test('enrollment sends the other operation', async t => {
  assert.deepEqual([...login.buildKDI('s', true)], [0x08, 3, 0x22, 0, 0x32, 1, 0x73]);
  assert.equal(login.buildKDI('s')[1], 1);
  const google = await fakeGoogle(t, goodAnswer);
  const browser = new FakeBrowser(payload);
  await login.main(['--port', '9222', '--stdout', '--enroll'], {
    oauthEndpoint: google.endpoint, stdout: capture(), stderr: capture(),
    openBrowser: async () => ({ cdp: browser, close: async () => {} }),
  });
  const target = decodeURIComponent(google.received[1].form.get('service').slice('weblogin:continue='.length));
  const kdi = Buffer.from(new URL(target).searchParams.get('kdi'), 'base64url');
  assert.deepEqual([...kdi.subarray(0, 4)], [0x08, 3, 0x22, 0]);
});

// A browser that never answers: the program ends while it waits.
for (const end of ['SIGINT', 'SIGTERM', 'SIGHUP', 'throw']) {
  test(`${end} closes the browser and deletes its profile`, { timeout: 20000 }, async t => {
    const root = temporary(t);
    const profiles = path.join(root, 'tmp');
    fs.mkdirSync(profiles);
    const pidFile = path.join(root, 'pid');
    const browser = path.join(root, 'browser');
    fs.writeFileSync(browser, `#!/bin/sh\necho $$ >${pidFile}.new\nmv ${pidFile}.new ${pidFile}\nexec sleep 60\n`, { mode: 0o700 });
    const script = `import fs from 'node:fs';
      const { openBrowser } = await import(${JSON.stringify(new URL('./gmaps-timeline-login', import.meta.url).href)});
      openBrowser({ port: 0, startPath: ${JSON.stringify(browser)} });
      if (${end === 'throw'}) setInterval(() => { if (fs.existsSync(${JSON.stringify(pidFile)})) throw new Error('defect'); }, 20);`;
    const child = spawn(process.execPath, ['--input-type=module', '-e', script], { env: { ...process.env, TMPDIR: profiles }, stdio: 'ignore' });
    const exited = new Promise(resolve => child.once('exit', resolve));
    while (!fs.existsSync(pidFile)) await new Promise(resolve => setTimeout(resolve, 20));
    assert.equal(fs.readdirSync(profiles).length, 1);
    if (end !== 'throw') child.kill(end);
    await exited;
    assert.deepEqual(fs.readdirSync(profiles), []);
    const pid = Number(fs.readFileSync(pidFile, 'utf8'));
    // The process can stay a moment until its parent reaps it.
    const running = () => {
      try { return !/^\d+ \(.*\) Z/.test(fs.readFileSync(`/proc/${pid}/stat`, 'utf8')); } catch { return false; }
    };
    for (let i = 0; i < 100 && running(); i++) await new Promise(resolve => setTimeout(resolve, 20));
    assert.ok(!running(), 'the browser still runs');
  });
}
