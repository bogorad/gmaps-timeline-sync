import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const places = await import(new URL('./gmaps-timeline-places', import.meta.url));

const id = number => `0x${String(number).padStart(16, '0')}:0x${String(number).padStart(16, '0')}`;
const page = fields => ({ url: 'https://maps.example/maps?cid=1', title: 'Maps', text: '', h1: null, address: null, category: null, ...fields });

test('a page is a final answer, a temporary failure, or a stop', () => {
  const found = places.classify(id(1), page({ url: `https://maps.example/maps/place/Caf%C3%A9+One,+Town/@1,2/data=!1s${id(1)}`, address: 'Address: 1 Sample Road', category: 'Cafe', text: 'a review says captcha and too many requests' }), 200);
  assert.deepEqual(found.record, { name: 'Café One', ftidMatch: true, address: '1 Sample Road', category: 'Cafe' });
  // A page that surely is not a place is final; all other nameless ones are not.
  assert.equal(places.classify(id(1), page({ url: 'https://maps.example/maps/@1,2', text: 'Maps' }), 200).record.name, null);
  assert.equal(places.classify(id(1), page({ text: "Google Maps can't find this place" }), 200).record.name, null);
  assert.ok(places.classify(id(1), page({ text: 'Maps' }), 200).temporary);
  assert.ok(places.classify(id(1), page(), 200).temporary);
  assert.ok(places.classify(id(1), page({ url: 'https://maps.example/maps/@1,2' }), 200).temporary);
  assert.equal(places.classify(id(1), page(), 404).record.final, true);
  assert.ok(places.classify(id(1), page(), 503).temporary);
  assert.equal(places.classify(id(1), page(), 429).stop, 'throttling');
  assert.equal(places.classify(id(1), page({ url: 'https://maps.example/sorry/index' }), 200).stop, 'CAPTCHA');
  assert.equal(places.classify(id(1), page({ text: 'Our systems have detected unusual traffic' }), 200).stop, 'CAPTCHA');
  assert.equal(places.classify(id(1), page({ text: 'Quota exceeded' }), 200).stop, 'quota');
  assert.equal(places.classify(id(1), page({ title: 'Before you continue' }), 200).stop, 'consent page');
});

// FakeBrowser answers each navigation with the next page.
function fakeBrowser(pages) {
  const listeners = new Map();
  const visited = [];
  let current;
  const cdp = {
    on(method, listener) { listeners.set(method, listener); },
    async send(method, params) {
      if (method === 'Page.navigate') {
        visited.push(params.url);
        current = pages[visited.length - 1];
        if (current.errorText) return current;
        // The events come before the command returns, as they can in Chromium.
        listeners.get('Network.responseReceived')({ type: 'Document', frameId: 'main', response: { status: current.status || 200 } });
        listeners.get('Page.loadEventFired')({});
        return { frameId: 'main' };
      }
      if (method === 'Page.getFrameTree') return { frameTree: { frame: { id: 'main' } } };
      if (method === 'Runtime.evaluate') return { result: { value: page(current) } };
      return {};
    },
  };
  return { visited, openBrowser: async () => ({ cdp, close: async () => {} }) };
}

function run(t, pages, count) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'places-test-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const options = { cache: path.join(root, 'cache.json'), consentFile: path.join(root, 'consent.txt'), delay: 0, retryWait: 0, pageWait: 20, poll: 1, timeout: 1000 };
  fs.writeFileSync(options.consentFile, '.google.com\tTRUE\t/\tTRUE\t0\tSOCS\tCAI\n');
  const browser = fakeBrowser(pages);
  const lines = [];
  const features = Array.from({ length: count }, (_, index) => id(index + 1));
  const done = places.resolve(features, options, { openBrowser: browser.openBrowser, log: line => lines.push(line) });
  const cache = () => (fs.existsSync(options.cache) ? JSON.parse(fs.readFileSync(options.cache, 'utf8')) : {});
  return { done, cache, browser, lines, options };
}

const named = name => ({ url: `https://maps.example/maps/place/${name}/@1,2` });

test('each answer is saved; a temporary failure is not', async t => {
  const result = run(t, [named('One'), { errorText: 'net::ERR_FAILED' }, { errorText: 'net::ERR_FAILED' }, { url: 'https://maps.example/maps/,2', text: 'Maps' }, named('Four')], 4);
  await assert.rejects(result.done, /1 places are not resolved/);
  const cache = result.cache();
  assert.deepEqual(Object.keys(cache), [id(1), id(3), id(4)]);
  assert.equal(cache[id(3)].name, null);
  assert.equal(result.browser.visited.length, 5);
  assert.match(result.lines.at(-1), /resolved 4\/4 \(100%\).*ETA.*unresolved 1/);
  assert.ok(!result.lines.join('\n').includes('0x0000'), 'the log holds a place');
});

test('a CAPTCHA stops and keeps the answers before it', async t => {
  const result = run(t, [named('One'), { url: 'https://maps.example/sorry/' }, named('Three')], 3);
  await assert.rejects(result.done, /CAPTCHA: stopped/);
  assert.deepEqual(Object.keys(result.cache()), [id(1)]);
  assert.equal(result.browser.visited.length, 2);
});

test('a consent page drops the old cookie', async t => {
  const result = run(t, [{ title: 'Before you continue' }], 1);
  await assert.rejects(result.done, /consent page/);
  assert.equal(fs.existsSync(result.options.consentFile), false);
});

test('options', () => {
  assert.throws(() => places.parseArgs(['--cache', 'x']), /usage/);
  assert.throws(() => places.parseArgs(['--cache', 'x', '--consent-file', 'y', '--port', '1', '--delay', '-1']), /negative/);
  assert.equal(places.parseArgs(['--cache', 'x', '--consent-file', 'y', '--start-browser', 'b']).delay, 2500);
});

test('an error status on the first page stops or is temporary', async t => {
  const throttled = run(t, [{ status: 429, ...named('One') }], 1);
  await assert.rejects(throttled.done, /throttling/);
  assert.deepEqual(throttled.cache(), {});
  const down = run(t, [{ status: 503 }, { status: 503 }], 1);
  await assert.rejects(down.done, /not resolved/);
  assert.deepEqual(down.cache(), {});
});

test('five temporary failures in a row stop the run', async t => {
  const blank = { url: 'https://maps.example/maps?cid=1' };
  const result = run(t, Array(20).fill(blank), 8);
  await assert.rejects(result.done, /stopped after 5 failures in a row/);
  assert.equal(result.browser.visited.length, 10);
  assert.deepEqual(result.cache(), {});
});
