import { readFile } from 'node:fs/promises';
import http from 'node:http';
import { createRequire } from 'node:module';
import os from 'node:os';
import { extname, join, normalize, resolve, sep } from 'node:path';
import { performance } from 'node:perf_hooks';
import { fileURLToPath } from 'node:url';

import { chromium } from '@playwright/test';

const require = createRequire(import.meta.url);
const APP_DIR = fileURLToPath(new URL('..', import.meta.url));
const STATIC_DIR = resolve(APP_DIR, 'storybook-static');
const AXE_PATH = require.resolve('axe-core');

/** 每个 Worker 复页巡检该数量后重建页面，平衡复页提速与长时内存占用。 */
const RECYCLE_AFTER_STORIES = 50;
const STORY_RENDER_TIMEOUT_MS = 10_000;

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

/**
 * 解析 Storybook 巡检并发度：默认 `Math.min(os.availableParallelism(), 6)`，
 * 避免在低核 CI Runner 上启动过多 Chromium 实例互相抢核；支持经环境变量覆盖。
 */
function resolveConcurrency(totalStories) {
  const raw = process.env.VERIFY_STORYBOOK_CONCURRENCY;
  if (raw !== undefined && raw.trim() !== '') {
    const parsed = Number.parseInt(raw, 10);
    if (!Number.isInteger(parsed) || parsed < 1) {
      throw new Error(
        `VERIFY_STORYBOOK_CONCURRENCY 必须为正整数，当前为：${raw}`,
      );
    }
    return Math.min(parsed, totalStories);
  }
  const available =
    typeof os.availableParallelism === 'function'
      ? os.availableParallelism()
      : os.cpus().length;
  return Math.min(Math.max(1, available), 6, totalStories);
}

/**
 * 启动带内存缓存与强缓存头的本地静态文件服务，消除数百次并发巡检时的重复磁盘读取。
 */
function startStaticServer(rootDir) {
  const rootPrefix = rootDir.endsWith(sep) ? rootDir : `${rootDir}${sep}`;
  /** @type {Map<string, Promise<{ data: Buffer; mime: string } | null>>} */
  const cache = new Map();

  function loadAsset(fullPath) {
    let pending = cache.get(fullPath);
    if (!pending) {
      pending = readFile(fullPath)
        .then((data) => ({
          data,
          mime: MIME_TYPES[extname(fullPath)] || 'application/octet-stream',
        }))
        .catch(() => null);
      cache.set(fullPath, pending);
    }
    return pending;
  }

  const server = http.createServer(async (req, res) => {
    try {
      const urlPath = (req.url || '/').split('?')[0];
      const rel = urlPath === '/' ? 'index.html' : urlPath.replace(/^\/+/, '');
      const fullPath = resolve(rootDir, normalize(rel));
      if (!fullPath.startsWith(rootPrefix)) {
        res.writeHead(403).end('Forbidden');
        return;
      }
      const asset = await loadAsset(fullPath);
      if (!asset) {
        res.writeHead(404).end('Not found');
        return;
      }
      res
        .writeHead(200, {
          'Content-Type': asset.mime,
          'Cache-Control': 'public, max-age=3600',
        })
        .end(asset.data);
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

/**
 * 等待页面上有限时长的运行中/待启动动画（如入场 `opacity: 0 -> 1` 与组件过渡）全部落稳。
 * 配合浏览器上下文的 `reducedMotion: 'reduce'`，双重避免高速机器在半透明过渡帧即触发 `axe.run()`
 * 导致偶发对比度误报；自动跳过无限循环动画并设置上限超时，确保不阻塞巡检且不影响既有检测逻辑。
 */
async function waitForAnimationsSettled(page, maxWaitMs = 1_500) {
  await page.evaluate(async (timeoutMs) => {
    const nextFrame = () =>
      new Promise((resolveFrame) =>
        requestAnimationFrame(() => resolveFrame()),
      );

    // 等待一帧让首屏挂载或主题切换后的 CSS animation / transition 完成注册与首轮样式落位。
    await nextFrame();

    if (typeof document.getAnimations !== 'function') {
      return;
    }

    const finitePending = document.getAnimations().filter((anim) => {
      if (anim.playState !== 'running' && anim.playState !== 'pending') {
        return false;
      }
      const timing = anim.effect?.getComputedTiming();
      if (!timing) return false;
      return (
        Number.isFinite(timing.iterations) &&
        Number.isFinite(timing.activeDuration)
      );
    });

    if (finitePending.length > 0) {
      let timerId;
      try {
        await Promise.race([
          Promise.allSettled(
            finitePending.map((anim) => anim.finished.catch(() => undefined)),
          ),
          new Promise((resolveTimeout) => {
            timerId = setTimeout(resolveTimeout, timeoutMs);
          }),
        ]);
      } finally {
        if (timerId !== undefined) clearTimeout(timerId);
      }
      // 有限动画完成后再等一帧确保合成层与最终样式完成重绘。
      await nextFrame();
    }
  }, maxWaitMs);
}

/**
 * 通过 Storybook preview channel 同页切换至下一个 story 并复位为 light 主题，避免重复导航与重复注入 axe-core。
 */
async function switchStoryInPlace(page, storyId) {
  const switched = await page.evaluate(
    async ({ id, timeoutMs }) => {
      const preview = window.__STORYBOOK_PREVIEW__;
      if (!preview?.channel || !window.axe) {
        return false;
      }

      // 切 story 前静默复位 userGlobals 至 light，不触发旧 story 二次重绘；
      // 若目标 story 自身通过 `globals: { theme: 'dark' }` 固定暗色，ThemeRoot 会在渲染时恢复暗色。
      const snapStyle = document.createElement('style');
      snapStyle.id = '__verify-theme-snap';
      snapStyle.textContent =
        '*, *::before, *::after { transition: none !important; }';
      document.head.appendChild(snapStyle);

      try {
        if (preview.storyStoreValue?.userGlobals?.update) {
          preview.storyStoreValue.userGlobals.update({
            theme: 'light',
            a11y: { manual: true },
          });
        }
        document.documentElement.classList.remove('dark');
        document.documentElement.style.colorScheme = 'light';

        await new Promise((resolveStory, rejectStory) => {
          let settled = false;
          const cleanup = () => {
            clearTimeout(timer);
            preview.channel.off('storyRendered', onRendered);
            preview.channel.off('storyErrored', onErrored);
            preview.channel.off('storyThrewException', onException);
            preview.channel.off('storyMissing', onMissing);
          };
          const done = (err) => {
            if (settled) return;
            settled = true;
            cleanup();
            if (err) {
              rejectStory(err);
            } else {
              resolveStory();
            }
          };
          const onRendered = (renderedId) => {
            if (renderedId === id) {
              done(null);
            }
          };
          const onErrored = (payload) => {
            const detail =
              payload && typeof payload === 'object'
                ? `${payload.title || 'storyErrored'}: ${payload.description || ''}`
                : String(payload);
            done(new Error(detail));
          };
          const onException = (err) => {
            const msg =
              err && typeof err === 'object' && 'message' in err
                ? String(err.message)
                : String(err);
            done(new Error(`storyThrewException: ${msg}`));
          };
          const onMissing = (missingId) => {
            done(new Error(`storyMissing: ${String(missingId || id)}`));
          };
          const timer = setTimeout(() => {
            done(new Error(`storyRendered 超时（${timeoutMs}ms）：${id}`));
          }, timeoutMs);

          preview.channel.on('storyRendered', onRendered);
          preview.channel.on('storyErrored', onErrored);
          preview.channel.on('storyThrewException', onException);
          preview.channel.on('storyMissing', onMissing);

          preview.channel.emit('setCurrentStory', {
            storyId: id,
            viewMode: 'story',
          });
        });

        void document.documentElement.offsetHeight;
        await new Promise((r) =>
          requestAnimationFrame(() => requestAnimationFrame(r)),
        );
      } finally {
        snapStyle.remove();
      }
      return true;
    },
    { id: storyId, timeoutMs: STORY_RENDER_TIMEOUT_MS },
  );

  if (switched) {
    await page.waitForSelector('#storybook-root > *', {
      timeout: STORY_RENDER_TIMEOUT_MS,
    });
  }
  return switched;
}

function collectAxeViolations(axeResults, errors) {
  for (const violation of axeResults.violations) {
    const nodes = violation.nodes
      .slice(0, 2)
      .map((n) => n.target.join(' '))
      .join(', ');
    errors.push(
      `a11y[${violation.id}] (${violation.impact}): ${violation.help} [${nodes}]`,
    );
  }
}

async function main() {
  const startedAt = performance.now();
  const [indexRaw, axeSource] = await Promise.all([
    readFile(join(STATIC_DIR, 'index.json'), 'utf8'),
    readFile(AXE_PATH, 'utf8'),
  ]);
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

  const concurrency = resolveConcurrency(stories.length);
  let cursor = 0;

  async function runWorker() {
    // 启用 prefers-reduced-motion: reduce，令 CSS 入场动画（如 .ello-deck-enter）立即处于终态，
    // 防止高速机器在 opacity 过渡中间帧采样 axe 对比度产生偶发误报。
    const context = await browser.newContext({
      viewport: { width: 1280, height: 820 },
      reducedMotion: 'reduce',
    });

    /** @type {import('@playwright/test').Page | null} */
    let page = null;
    let pageReady = false;
    let storiesOnPage = 0;
    /** @type {string[]} */
    let activeErrors = [];

    const onPageError = (err) => activeErrors.push(`pageerror: ${err.message}`);
    const onConsole = (msg) => {
      if (msg.type() === 'error') {
        activeErrors.push(`console.error: ${msg.text()}`);
      }
    };

    async function resetPage() {
      if (page) {
        page.off('pageerror', onPageError);
        page.off('console', onConsole);
        await page.close();
      }
      page = await context.newPage();
      page.on('pageerror', onPageError);
      page.on('console', onConsole);
      pageReady = false;
      storiesOnPage = 0;
    }

    async function coldLoadStory(storyId) {
      if (!page) {
        await resetPage();
      }
      // 通过 `verify=1` 与 `a11y.manual:!true` 关闭 addon-a11y 自动扫描，仅由本脚本独家执行一次确定性 axe.run()。
      const targetUrl = `${server.url}/iframe.html?id=${encodeURIComponent(storyId)}&viewMode=story&verify=1&globals=theme:light;a11y.manual:!true`;
      await page.goto(targetUrl, { waitUntil: 'domcontentloaded' });
      await page.waitForSelector('#storybook-root > *', {
        timeout: STORY_RENDER_TIMEOUT_MS,
      });
      await page.addScriptTag({ content: axeSource });
      pageReady = true;
    }

    try {
      await resetPage();

      while (cursor < stories.length) {
        const story = stories[cursor];
        cursor += 1;

        if (!pageReady || storiesOnPage >= RECYCLE_AFTER_STORIES) {
          if (storiesOnPage >= RECYCLE_AFTER_STORIES) {
            await resetPage();
          }
        }

        const lightErrors = [];
        const darkErrors = [];
        activeErrors = lightErrors;
        let storyLoaded = false;

        try {
          if (!pageReady) {
            await coldLoadStory(story.id);
          } else {
            const reused = await switchStoryInPlace(page, story.id);
            if (!reused) {
              await coldLoadStory(story.id);
            }
          }
          storyLoaded = true;
          await waitForAnimationsSettled(page);

          // 1. Light 主题断言 + axe（注意：部分 story 自身通过 `globals: { theme: 'dark' }` 固定暗色，保留其原始渲染态）
          const lightResults = await page.evaluate(() =>
            window.axe.run('#storybook-root'),
          );
          collectAxeViolations(lightResults, lightErrors);
        } catch (err) {
          lightErrors.push(
            `render: ${err instanceof Error ? err.message : String(err)}`,
          );
        }

        checked += 1;
        if (lightErrors.length > 0) {
          failures.push({ id: story.id, theme: 'light', errors: lightErrors });
        }

        // 2. 同页切换至 Dark 主题（经 Storybook preview channel 更新 globals，触发 ThemeRoot 同步 html.dark 与 colorScheme）
        activeErrors = darkErrors;
        try {
          if (!storyLoaded) {
            throw new Error('前置页面加载失败，跳过 dark 主题校验');
          }
          await page.evaluate(async () => {
            // 临时屏蔽 CSS color/background transition，防止同页切主题后在 150ms 过渡中间帧被 axe 误判对比度；
            // 切换落稳后立即移除该样式表，保证 axe 扫描时的样式与冷启动暗色完全一致。
            const snapStyle = document.createElement('style');
            snapStyle.id = '__verify-theme-snap';
            snapStyle.textContent =
              '*, *::before, *::after { transition: none !important; }';
            document.head.appendChild(snapStyle);

            try {
              const preview = window.__STORYBOOK_PREVIEW__;
              if (preview && preview.channel) {
                preview.channel.emit('updateGlobals', {
                  globals: { theme: 'dark', a11y: { manual: true } },
                });
              } else {
                document.documentElement.classList.add('dark');
                document.documentElement.style.colorScheme = 'dark';
              }
              const deadline = performance.now() + 2_000;
              while (
                (!document.documentElement.classList.contains('dark') ||
                  document.documentElement.style.colorScheme !== 'dark') &&
                performance.now() < deadline
              ) {
                await new Promise((r) => requestAnimationFrame(r));
              }
              if (
                !document.documentElement.classList.contains('dark') ||
                document.documentElement.style.colorScheme !== 'dark'
              ) {
                throw new Error('同页切换 dark 主题未在 documentElement 生效');
              }
              // 强制同步样式重算，确保全部暗色 CSS 变量立即落位。
              void document.documentElement.offsetHeight;
              await new Promise((r) =>
                requestAnimationFrame(() => requestAnimationFrame(r)),
              );
            } finally {
              snapStyle.remove();
            }
            // 移除临时样式后再等一帧，确保 MutationObserver（如 xterm / visual card）完成同步。
            await new Promise((r) => requestAnimationFrame(r));
          });

          await waitForAnimationsSettled(page);
          const darkResults = await page.evaluate(() =>
            window.axe.run('#storybook-root'),
          );
          collectAxeViolations(darkResults, darkErrors);
        } catch (err) {
          darkErrors.push(
            `render: ${err instanceof Error ? err.message : String(err)}`,
          );
        }

        checked += 1;
        if (darkErrors.length > 0) {
          failures.push({ id: story.id, theme: 'dark', errors: darkErrors });
        }

        storiesOnPage += 1;
        // 遇错立即销毁并重建页面，防止单个损坏 story 污染后续巡检
        if (lightErrors.length > 0 || darkErrors.length > 0) {
          await resetPage();
        }
      }
    } finally {
      if (page) {
        page.off('pageerror', onPageError);
        page.off('console', onConsole);
      }
      await context.close();
    }
  }

  try {
    await Promise.all(Array.from({ length: concurrency }, () => runWorker()));
  } finally {
    await browser.close();
    await server.close();
  }

  const elapsedSec = ((performance.now() - startedAt) / 1000).toFixed(2);
  if (failures.length > 0) {
    console.error(
      `Storybook 巡检失败（共检查 ${checked} 个渲染态，${failures.length} 个失败，耗时 ${elapsedSec}s，并发 ${concurrency}）：`,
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
    `Storybook 巡检通过：${stories.length} 个 story × light/dark（共 ${checked} 个渲染态，耗时 ${elapsedSec}s，并发 ${concurrency}），零控制台错误与 a11y 违规。`,
  );
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
