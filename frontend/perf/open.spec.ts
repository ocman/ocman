import { createServer } from 'node:http';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { resolve, extname, sep } from 'node:path';
import { gzipSync } from 'node:zlib';
import { chromium, devices, expect, test } from '@playwright/test';
import { buildSession, SIDEBAR } from './fixtures';
import defaultKeybindings from '../../internal/keybindings/defaults.json' with { type: 'json' };
import { MOCK_PROJECT } from '../e2e/fixtures';

const marker = 'Conversation ready: the reducer tests passed.';
const root = resolve(process.env.OPEN_DIST ?? '../internal/webui/static');
const output = resolve('../tmp/perf');
const runs = Number(process.env.OPEN_RUNS ?? 7);
if (!Number.isSafeInteger(runs) || runs < 1) throw new Error('OPEN_RUNS must be a positive safe integer');
const label = process.env.PERF_LABEL ?? 'open';
const cpu = 4;
const latency = 150;
const download = 1_600_000 / 8;
const upload = 750_000 / 8;

interface OpenResult {
  start: number;
  content: number;
  composer: number;
  resources: { path: string; start: number; end: number; bytes: number }[];
}

function fixture(size: number) {
  const { id, title } = SIDEBAR[size === 12 ? 0 : 1];
  const f = buildSession(id, title);
  const messages = f.messages.slice(0, size);
  const keys = new Set(messages.map(m => m.id));
  const parts = f.parts.filter(p => keys.has(p.messageId));
  for (const p of parts) {
    if (p.messageId === messages.at(-1)?.id && String(p.id).endsWith('_0')) p.data = { type: 'text', text: marker };
  }
  return { ...f, session: { ...f.session, messageCount: size }, messages, parts };
}

const fixtures = [fixture(12), fixture(150)];
const now = Date.now();
const list = [...fixtures.map(f => f.session), ...SIDEBAR.slice(2)].map((s, i) => ({
  ...s, timeCreated: now - 3600_000, timeUpdated: now - i * 60_000,
}));

const mime: Record<string, string> = {
  '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml',
  '.woff2': 'font/woff2', '.png': 'image/png', '.webmanifest': 'application/manifest+json',
};
const staticBodies = new Map<string, Buffer>();

function startServer() {
  return createServer((req, res) => {
    const url = new URL(req.url!, 'http://localhost');
    const path = url.pathname;
    function json(body: unknown, status = 200) {
      res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store', 'Content-Encoding': 'gzip' });
      res.end(gzipSync(JSON.stringify(body)));
    }
    if (path === '/api/events' || /^\/api\/session\/[^/]+\/stream$/.test(path)) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' });
      res.write(': connected\n\n');
      return;
    }
    if (path.startsWith('/api/')) {
      switch (path) {
        case '/api/auth/me': return json({ authenticated: true, authRequired: false });
        case '/api/mcp/config': return json({ configured: true });
        case '/api/inbox': return json({ items: [], unreadTotal: 0 });
        case '/api/doctor': return json({ checks: [] });
        case '/api/keybindings': return json(defaultKeybindings);
        case '/api/settings/link-preview-rules': return json({ rules: [] });
        case '/api/worktree/list': return json({ worktrees: [] });
        case '/api/projects': return json([MOCK_PROJECT]);
        case '/api/capabilities': return json({ hosts: [], platforms: [{
          id: 'opencode', displayName: 'OpenCode', available: true, capabilities: { composer: true, events: true },
        }] });
        case '/api/sessions': return json(list);
      }
      const f = fixtures.find(f => path === `/api/session/${f.session.id}`);
      if (f) {
        const totalMessages = f.messages.length;
        const offset = Number(url.searchParams.get('offset') ?? 0);
        const limit = Number(url.searchParams.get('limit') ?? 0);
        const end = Math.max(0, totalMessages - offset);
        const messages = f.messages.slice(limit ? Math.max(0, end - limit) : 0, end);
        const ids = new Set(messages.map(m => m.id));
        return json({ session: f.session, messages, parts: f.parts.filter(p => ids.has(p.messageId)),
          totalMessages, defaultAgent: 'build', defaultModel: 'anthropic/claude' });
      }
      if (path === '/api/previews/providers') return json({ providers: [] });
      if (path === '/api/project/upstreams') return json({ upstreams: [] });
      if (path.startsWith('/api/session/') && path.endsWith('/tasks')) return json({ tasks: {} });
      return json([]);
    }
    const file = resolve(root, `.${extname(path) ? path : '/index.html'}`);
    if (!file.startsWith(`${root}${sep}`)) { res.writeHead(404).end(); return; }
    try {
      const type = mime[extname(file)] ?? 'application/octet-stream';
      const gzip = !/\.(woff2|png)$/.test(file);
      let body = staticBodies.get(file);
      if (!body) {
        const bytes = readFileSync(file);
        body = gzip ? gzipSync(bytes) : bytes;
        staticBodies.set(file, body);
      }
      res.writeHead(200, {
        'Content-Type': type, 'Content-Length': body.length,
        'Cache-Control': path.startsWith('/assets/') ? 'public, max-age=31536000, immutable' : 'no-cache',
        ...(gzip ? { 'Content-Encoding': 'gzip' } : {}),
      });
      res.end(body);
    } catch { res.writeHead(404).end(); }
  });
}

test('mobile conversation open', async () => {
  test.setTimeout(300_000);
  const server = startServer();
  await new Promise<void>(done => server.listen(0, '127.0.0.1', done));
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('No fixture server port');
  const origin = `http://127.0.0.1:${address.port}`;
  const browser = await chromium.launch();
  mkdirSync(output, { recursive: true });
  const results = [];
  const trials = Array.from({ length: runs }, (_, i) => fixtures.flatMap(f =>
    (['direct', 'home'] as const).map(scenario => ({ i, f, scenario })))).flat();
  try {
    for (const { i, f, scenario } of trials) {
      const context = await browser.newContext({ ...devices['Pixel 7'], serviceWorkers: 'block' });
      try {
        const page = await context.newPage();
        page.on('pageerror', error => console.error(error.message));
        const cdp = await context.newCDPSession(page);
        await cdp.send('Network.enable');
        await cdp.send('Network.emulateNetworkConditions', { offline: false, latency, downloadThroughput: download, uploadThroughput: upload });
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
        const profile = process.env.OPEN_PROFILE === '1' && i === 0;
        if (profile) { await cdp.send('Profiler.enable'); await cdp.send('Profiler.start'); }
        await page.addInitScript(({ marker, scenario }) => {
          performance.setResourceTimingBufferSize(1500);
          let start = scenario === 'direct' ? 0 : Infinity;
          let content: number | undefined;
          let composer: number | undefined;
          window.addEventListener('click', event => {
            if (start === Infinity && event.target instanceof Element && event.target.closest('a[href^="/session/"]')) start = performance.now();
          }, { capture: true });
          const visible = (el: Element | null, clip?: Element | null) => {
            if (!el || !el.checkVisibility({ checkVisibilityCSS: true, checkOpacity: true })) return false;
            const r = el.getBoundingClientRect();
            const box = clip?.getBoundingClientRect();
            return r.width > 0 && r.height > 0 && r.right > 0 && r.left < innerWidth &&
              r.bottom > Math.max(0, box?.top ?? 0) && r.top < Math.min(innerHeight, box?.bottom ?? innerHeight);
          };
          const tick = () => {
            if (Number.isFinite(start)) {
              const viewport = document.querySelector('[data-testid="conversation-viewport"]');
              if (content === undefined && viewport?.textContent?.includes(marker)) {
                const text = [...viewport.querySelectorAll('p')].find(el => el.textContent === marker);
                if (visible(text ?? null, viewport)) content = performance.now();
              }
              const box = document.querySelector('[data-testid="conversation-composer"] textarea');
              if (composer === undefined && visible(box) && box?.matches(':enabled:not([readonly])')) composer = performance.now();
              if (content !== undefined && composer !== undefined) {
                const end = Math.max(content, composer);
                const resources = [...performance.getEntriesByType('navigation'), ...performance.getEntriesByType('resource')]
                  .map(r => r as PerformanceResourceTiming)
                  .filter(r => r.responseEnd <= end)
                  .map(r => ({ path: new URL(r.name).pathname + new URL(r.name).search, start: r.startTime, end: r.responseEnd, bytes: r.transferSize }));
                Object.assign(window, { openResult: { start, content, composer, resources } });
                return;
              }
            }
            requestAnimationFrame(tick);
          };
          requestAnimationFrame(tick);
        }, { marker, scenario });
        const path = `/session/${f.session.id}`;
        await page.goto(origin + (scenario === 'direct' ? path : '/'), { waitUntil: 'commit' });
        if (scenario === 'home') await page.getByRole('link', { name: String(f.session.title) }).tap();
        const handle = await page.waitForFunction(() => (window as Window & { openResult?: OpenResult }).openResult, null, { timeout: 15_000 }).catch(async error => {
          console.error((await page.locator('body').innerText()).slice(-1800));
          throw error;
        });
        if (profile) {
          const { profile: data } = await cdp.send('Profiler.stop');
          writeFileSync(resolve(output, `${label}-${scenario}-${f.messages.length}.cpuprofile`), JSON.stringify(data));
        }
        const composer = page.getByTestId('conversation-composer').getByRole('textbox');
        await composer.fill('Can you check this?');
        await expect(composer).toHaveValue('Can you check this?');
        await expect(composer).toBeFocused();
        await expect(page.getByRole('button', { name: 'Send message', exact: true })).toBeEnabled();
        const result = (await handle.jsonValue())!;
        results.push({ scenario, messages: f.messages.length, result });
        console.log(`${scenario} ${f.messages.length}: content ${Math.round(result.content - result.start)} ms, composer ${Math.round(result.composer - result.start)} ms`);
      } finally { await context.close(); }
    }
    writeFileSync(resolve(output, `${label}.json`), JSON.stringify({ browser: browser.version(), cpu, latency, download, upload, runs: results }, null, 2));
  } finally {
    await browser.close();
    server.close();
  }
});
