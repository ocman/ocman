// Run from frontend after pnpm build: pnpm exec node perf/idle-traffic.mjs
// To measure the old build, set BASELINE=1 and BUNDLE_DIR to its static files.
// IDLE_MS can shorten local smoke runs; leave it unset for five-minute samples.
import { createServer } from 'node:http';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { extname, resolve, sep } from 'node:path';
import { chromium } from '@playwright/test';

const root = resolve(process.env.BUNDLE_DIR ?? resolve(import.meta.dirname, '../../internal/webui/static'));
const legacy = process.env.BASELINE === '1';
const mime = { '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html', '.json': 'application/json' };
const wait = (ms) => new Promise((done) => setTimeout(done, ms));
const duration = Number(process.env.IDLE_MS ?? 300_000);

async function sample(ownerCount, browser) {
  const owners = ['local', 'laptop', 'workstation', 'build-box'].slice(0, ownerCount);
  const items = Array.from({ length: 10 }, (_, n) => ({
    id: `item-${n}`, title: `Fixture message ${n}`, body: 'A completed fixture task is ready for review.',
    category: 'general', remoteId: owners[n % ownerCount], createdAt: 100 + n, readAt: 200,
  }));
  const streams = new Set();
  const active = new Map();
  let measure = false;
  let connected = true;
  let pulse = true;
  let count = 1;
  let remoteOnline = true;
  let latency = 0;
  let reopenedAt = 0;
  let lastInboxRead = 0;
  let preReconnectRead = 0;
  let firstReconnectRead = 0;
  let awaitingReconnect = false;
  const totals = {};
  const tally = (path, requests, bytes) => {
    if (!measure) return;
    const row = totals[path] ??= { requests: 0, bytes: 0, wireBytes: 0, peakPerURL: 0 };
    row.requests += requests;
    row.bytes += bytes;
    return row;
  };
  const emit = (event, data = {}) => {
    const frame = `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
    for (const stream of streams) stream.write(frame);
    const bytes = Buffer.byteLength(frame);
    const row = tally('/api/events', 0, bytes * streams.size);
    if (row) row.wireBytes += (bytes + bytes.toString(16).length + 4) * streams.size;
  };
  const badgePulse = () => { if (!legacy && pulse) emit('b', count); };
  const server = createServer(async (req, res) => {
    const url = new URL(req.url, 'http://localhost');
    const path = url.pathname;
    const owner = url.searchParams.get('ownerId');
    if (path === '/api/events' && connected) {
      if (awaitingReconnect) {
        awaitingReconnect = false;
        reopenedAt = performance.now();
        preReconnectRead = lastInboxRead;
        delete items[2].readAt;
      }
      res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
      res.flushHeaders();
      if (!legacy) res.write('event: ocman.inbox.changed\ndata: {}\n\n');
      streams.add(res);
      res.on('close', () => streams.delete(res));
      tally(path, 1, 0);
      return;
    }
    if (path.startsWith('/api/')) {
      if (path === '/api/inbox') {
        lastInboxRead = performance.now();
        if (reopenedAt && !firstReconnectRead) firstReconnectRead = lastInboxRead;
      }
      const payload = {
        '/api/events': {},
        '/api/auth/me': { authenticated: true, authRequired: false },
        '/api/mcp/config': { configured: true },
        '/api/capabilities': { hosts: owners.map(remoteId => ({ remoteId, remoteName: remoteId, pluginManagement: true, capabilities: {} })), platforms: [] },
        '/api/inbox': { items, unreadTotal: items.filter(item => !item.readAt).length },
        '/api/plugins/pages': [{ ownerId: owner, pluginId: 'fixture', pluginLabel: `Plugin ${owner}`, navBadge: true, page: { id: 'main', label: 'Fixture' } }],
        '/api/plugins/nav-badges': { fixture: { kind: 'count', count } },
        '/api/doctor': { checks: [] },
        '/api/settings/beta-features': { factory: false },
        '/api/keybindings': {},
      }[path] ?? [];
      const body = JSON.stringify(payload);
      const etag = !legacy && path === '/api/inbox' ? `"${createHash('sha256').update(body).digest('hex')}"` : null;
      const ownerOffline = path === '/api/plugins/nav-badges' && owner !== 'local' && !remoteOnline;
      const status = path === '/api/events' || ownerOffline ? 503 : etag && req.headers['if-none-match'] === etag ? 304 : 200;
      const row = tally(path, 1, status === 304 ? 0 : Buffer.byteLength(body));
      if (row && etag) {
        // Include validator overhead on both sides, even though other headers
        // are omitted. Use response body counts for the comparable entity size.
        row.validatorBytes = (row.validatorBytes ?? 0) + `ETag: ${etag}\r\n`.length +
          (req.headers['if-none-match'] ? `If-None-Match: ${req.headers['if-none-match']}\r\n`.length : 0);
      }
      const pending = (active.get(req.url) ?? 0) + 1;
      active.set(req.url, pending);
      if (row) row.peakPerURL = Math.max(row.peakPerURL, pending);
      if (path === '/api/inbox' || path === '/api/plugins/nav-badges') await wait(latency);
      active.set(req.url, active.get(req.url) - 1);
      if (row && res.socket) {
        const socket = res.socket;
        const before = socket.bytesWritten;
        res.once('finish', () => {
          const head = req.rawHeaders.reduce((sum, s, i) => sum + Buffer.byteLength(s) + 2 * (i % 2), 0);
          row.wireBytes += socket.bytesWritten - before + Buffer.byteLength(`${req.method} ${req.url} HTTP/${req.httpVersion}\r\n\r\n`) + head + req.rawHeaders.length;
        });
      }
      res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store', ...(etag ? { ETag: etag } : {}) }).end(status === 304 ? undefined : body);
      return;
    }
    const file = resolve(root, `.${path === '/' ? '/index.html' : path}`);
    if (!file.startsWith(`${root}${sep}`)) return res.writeHead(404).end();
    try { res.writeHead(200, { 'Content-Type': mime[extname(file)] ?? 'application/octet-stream' }).end(await readFile(file)); }
    catch { res.writeHead(404).end(); }
  });
  await new Promise((done) => server.listen(0, '127.0.0.1', done));
  const context = await browser.newContext({ serviceWorkers: 'block' });
  const page = await context.newPage();
  const origin = `http://127.0.0.1:${server.address().port}`;
  let heartbeat;
  let badgeHeartbeat;
  try {
    // Virtual time for the five-minute cadence; use real monotonic time for latency.
    await page.clock.install();
    await page.goto(origin);
    await page.getByRole('link', { name: 'Plugin local, 1 notification' }).waitFor();
    await page.getByRole('link', { name: 'Inbox', exact: true }).waitFor();
    badgePulse();
    await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 750));
    measure = true;
    for (let elapsed = 0; elapsed < duration; elapsed += 250) {
      if (elapsed % 15_000 === 0) emit('ocman.keepalive');
      if (elapsed % 1_000 === 0) badgePulse();
      await page.clock.runFor(250);
      // Let the real HTTP fixture finish requests before advancing again.
      await wait(3);
    }
    measure = false;
    console.log(JSON.stringify({ ownerCount, duration, totals }));
    await page.clock.resume();
    heartbeat = setInterval(() => emit('ocman.keepalive'), 15_000);
    badgeHeartbeat = setInterval(badgePulse, 1000);
    async function visible(label, locator, mutate) {
      const start = performance.now();
      await mutate();
      await locator.waitFor({ timeout: 15_000 });
      console.log(JSON.stringify({ ownerCount, scenario: label, ms: Math.round(performance.now() - start) }));
    }
    await visible('inbox event', page.getByRole('link', { name: 'Inbox, 1 unread messages' }), () => {
      delete items[0].readAt;
      emit('ocman.inbox.changed');
    });
    await visible('badge update', page.getByRole('link', { name: 'Plugin local, 2 notifications' }), () => { count = 2; });
    await visible('badge on silent stream', page.getByRole('link', { name: 'Plugin local, 3 notifications' }), () => { pulse = false; count = 3; });
    pulse = true;
    connected = false;
    for (const stream of streams) stream.end();
    await visible('inbox without stream', page.getByRole('link', { name: 'Inbox, 2 unread messages' }), () => { delete items[1].readAt; });
    await visible('reconnect after unannounced change', page.getByRole('link', { name: 'Inbox, 3 unread messages' }), async () => {
      awaitingReconnect = true;
      connected = true;
      // Reopen just after the disconnected poll above, rather than let
      // exponential backoff run into the next scheduled Inbox poll.
      await page.evaluate(() => window.dispatchEvent(new Event('online')));
    });
    const sinceLastRead = firstReconnectRead - preReconnectRead;
    if (!reopenedAt || !firstReconnectRead || (!legacy && sinceLastRead >= 9_000)) {
      throw new Error('Inbox result did not come from a read before the next fallback poll');
    }
    console.log(JSON.stringify({ ownerCount, scenario: 'new stream to Inbox GET', ms: Math.round(firstReconnectRead - reopenedAt), sinceLastReadMs: Math.round(sinceLastRead) }));
    latency = 400;
    measure = true;
    await visible('events overlapping a slow inbox read', page.getByRole('link', { name: 'Inbox, 4 unread messages' }), () => {
      emit('ocman.inbox.changed');
      setTimeout(() => {
        delete items[3].readAt;
        emit('ocman.inbox.changed');
        emit('ocman.inbox.changed');
      }, 200);
    });
    console.log(JSON.stringify({ ownerCount, overlapPeak: totals['/api/inbox'].peakPerURL }));
    measure = false;
    latency = 0;
    if (ownerCount > 1) {
      await visible('remote badge hides when owner is offline', page.getByRole('link', { name: 'Plugin laptop', exact: true }), () => { remoteOnline = false; });
      await visible('remote badge returns when owner reconnects', page.getByRole('link', { name: 'Plugin laptop, 3 notifications' }), () => { remoteOnline = true; });
    }
    const second = await page.context().newPage();
    try {
      await second.goto(origin);
      await second.getByRole('link', { name: 'Inbox, 4 unread messages' }).waitFor();
      const start = performance.now();
      items[0].readAt = Date.now();
      emit('ocman.inbox.changed');
      await Promise.all([page, second].map(tab => tab.getByRole('link', { name: 'Inbox, 3 unread messages' }).waitFor({ timeout: 15_000 })));
      console.log(JSON.stringify({ ownerCount, scenario: 'read state visible in both tabs', ms: Math.round(performance.now() - start) }));
    } finally { await second.close(); }
  } finally {
    clearInterval(heartbeat);
    clearInterval(badgeHeartbeat);
    await context.close();
    server.closeAllConnections();
    await new Promise((done) => server.close(done));
  }
}

const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL });
try { for (const count of [1, 4]) await sample(count, browser); }
finally { await browser.close(); }
