import { readFile } from 'node:fs/promises';
import http from 'node:http';
import { createRequire } from 'node:module';
import { extname, join, normalize, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { chromium } from '@playwright/test';

const require = createRequire(import.meta.url);
const APP_DIR = fileURLToPath(new URL('..', import.meta.url));
const STATIC_DIR = resolve(APP_DIR, 'storybook-static');
const AXE_PATH = require.resolve('axe-core');

const MIME_TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.mjs': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
};

function startStaticServer(rootDir) {
  const server = http.createServer(async (req, res) => {
    try {
      const urlPath = (req.url || '/').split('?')[0];
      const rel = urlPath === '/' ? 'index.html' : urlPath.replace(/^\/+/, '');
      const fullPath = resolve(rootDir, normalize(rel));
      if (!fullPath.startsWith(rootDir)) {
        res.writeHead(403).end('Forbidden');
        return;
      }
      const data = await readFile(fullPath);
      const mime = MIME_TYPES[extname(fullPath)] || 'application/octet-stream';
      res.writeHead(200, { 'Content-Type': mime }).end(data);
    } catch {
      res.writeHead(404).end('Not found');
    }
  });

  return new Promise((resolveServer, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      if (!addr || typeof addr === 'string') {
        reject(new Error('无法获取 Storybook 静态服务端口'));
        return;
      }
      resolveServer({
        url: `http://127.0.0.1:${addr.port}`,
        close: () => new Promise((done) => server.close(() => done())),
      });
    });
  });
}

async function main() {
  const indexRaw = await readFile(join(STATIC_DIR, 'index.json'), 'utf8');
  const index = JSON.parse(indexRaw);
  const stories = Object.values(index.entries || {}).filter(
    (entry) => entry.type === 'story',
  );
  if (stories.length === 0) {
    throw new Error('storybook-static/index.json 中未发现任何 story');
  }

  const server = await startStaticServer(STATIC_DIR);
  const browser = await chromium.launch();
  const failures = [];
  let checked = 0;

  const tasks = [];
  for (const story of stories) {
    for (const theme of ['light', 'dark']) {
      tasks.push({ id: story.id, theme });
    }
  }

  const concurrency = Math.min(6, tasks.length);
  let cursor = 0;

  async function runWorker() {
    const context = await browser.newContext({
      viewport: { width: 1280, height: 820 },
    });
    const page = await context.newPage();

    try {
      while (cursor < tasks.length) {
        const task = tasks[cursor];
        cursor += 1;
        const errors = [];
        const onPageError = (err) => errors.push(`pageerror: ${err.message}`);
        const onConsole = (msg) => {
          if (msg.type() === 'error') {
            errors.push(`console.error: ${msg.text()}`);
          }
        };
        page.on('pageerror', onPageError);
        page.on('console', onConsole);

        const targetUrl = `${server.url}/iframe.html?id=${encodeURIComponent(task.id)}&viewMode=story&globals=theme:${task.theme}`;
        try {
          await page.goto(targetUrl, { waitUntil: 'domcontentloaded' });
          await page.waitForSelector('#storybook-root > *', {
            timeout: 10_000,
          });
          await page.addScriptTag({ path: AXE_PATH });
          const axeResults = await page.evaluate(async () => {
            for (let attempt = 0; attempt < 5; attempt += 1) {
              try {
                return await window.axe.run('#storybook-root');
              } catch (err) {
                const msg = err instanceof Error ? err.message : String(err);
                if (!msg.includes('Axe is already running') || attempt === 4) {
                  throw err;
                }
                await new Promise((r) => setTimeout(r, 150));
              }
            }
            throw new Error('axe.run retry exhausted');
          });
          for (const violation of axeResults.violations) {
            const nodes = violation.nodes
              .slice(0, 2)
              .map((n) => n.target.join(' '))
              .join(', ');
            errors.push(
              `a11y[${violation.id}] (${violation.impact}): ${violation.help} [${nodes}]`,
            );
          }
        } catch (err) {
          errors.push(
            `render: ${err instanceof Error ? err.message : String(err)}`,
          );
        } finally {
          page.off('pageerror', onPageError);
          page.off('console', onConsole);
        }

        checked += 1;
        if (errors.length > 0) {
          failures.push({ id: task.id, theme: task.theme, errors });
        }
      }
    } finally {
      await context.close();
    }
  }

  try {
    await Promise.all(Array.from({ length: concurrency }, () => runWorker()));
  } finally {
    await browser.close();
    await server.close();
  }

  if (failures.length > 0) {
    console.error(
      `Storybook 巡检失败（共检查 ${checked} 个渲染态，${failures.length} 个失败）：`,
    );
    for (const item of failures) {
      console.error(`- ${item.id} [${item.theme}]:`);
      for (const err of item.errors) {
        console.error(`    * ${err}`);
      }
    }
    process.exit(1);
  }

  console.log(
    `Storybook 巡检通过：${stories.length} 个 story × light/dark（共 ${checked} 个渲染态），零控制台错误与 a11y 违规。`,
  );
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
