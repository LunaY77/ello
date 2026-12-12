import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { _electron as electron, expect, test } from '@playwright/test';

const APP_DIR = fileURLToPath(new URL('../..', import.meta.url));
const DESKTOP_DIR = resolve(APP_DIR, '..', 'desktop-electron');
const DIST_HTML_PATH = resolve(APP_DIR, 'dist', 'index.html');
const ELECTRON_ENTRY_PATH = resolve(DESKTOP_DIR, 'dist', 'entry.js');

function resolveElectronBinary(): string {
  const req = createRequire(resolve(DESKTOP_DIR, 'package.json'));
  const electronPath: unknown = req('electron');
  if (typeof electronPath !== 'string' || !electronPath) {
    throw new Error('Failed to resolve Electron binary path');
  }
  return electronPath;
}

function requiredEnv(name: string): string {
  const value = process.env[name]?.trim();
  if (!value) {
    throw new Error(
      `Missing required environment variable ${name}; run via ./scripts/run-electron-smoke.sh`,
    );
  }
  return value;
}

function prepareUserDataDir(): { dir: string; cleanup: () => void } {
  const fromEnv = process.env.ELLO_ELECTRON_SMOKE_USER_DATA_DIR?.trim();
  if (fromEnv) {
    mkdirSync(fromEnv, { recursive: true });
    return { dir: fromEnv, cleanup: () => undefined };
  }
  const created = mkdtempSync(join(tmpdir(), 'ello-electron-userdata-'));
  return {
    dir: created,
    cleanup: () => {
      rmSync(created, { recursive: true, force: true });
    },
  };
}

function buildElectronLaunchEnv(elloHome: string): Record<string, string> {
  const launchEnv: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined) {
      launchEnv[key] = value;
    }
  }
  delete launchEnv.ELECTRON_RUN_AS_NODE;
  delete launchEnv.ELLO_DESKTOP_APP_URL;
  launchEnv.ELLO_HOME = elloHome;
  launchEnv.ELLO_DESKTOP_DIST_HTML = DIST_HTML_PATH;
  launchEnv.ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE = '1';
  launchEnv.ELLO_DESKTOP_DISABLE_TRAY = '1';
  return launchEnv;
}

test('packaged Electron loads file:// app/dist/index.html, auto-discovers non-8765 port, proxies to real ello serve without CORS or white screen', async () => {
  const elloHome = requiredEnv('ELLO_ELECTRON_SMOKE_HOME');
  const shellPortRaw = requiredEnv('ELLO_ELECTRON_SMOKE_PORT');
  const shellPort = Number(shellPortRaw);
  expect(Number.isInteger(shellPort)).toBe(true);
  expect(shellPort).not.toBe(8765);

  expect(existsSync(DIST_HTML_PATH)).toBe(true);
  expect(existsSync(ELECTRON_ENTRY_PATH)).toBe(true);

  // 校验打包后的 sandbox: true Preload 产物仅含唯一 require("electron")，零外链依赖
  const preloadBundlePath = resolve(DESKTOP_DIR, 'dist', 'preload-entry.cjs');
  expect(existsSync(preloadBundlePath)).toBe(true);
  const preloadBundle = readFileSync(preloadBundlePath, 'utf8');
  const preloadRequires = [
    ...preloadBundle.matchAll(/\brequire\(\s*(['"])([^'"]+)\1\s*\)/g),
  ].map((match) => match[2]);
  expect(preloadRequires).toEqual(['electron']);

  const realLocalToken = readFileSync(
    join(elloHome, 'run', 'api.token'),
    'utf8',
  ).trim();
  expect(realLocalToken.length).toBeGreaterThan(0);

  const userData = prepareUserDataDir();
  const launchEnv = buildElectronLaunchEnv(elloHome);

  const mainProcessErrors: string[] = [];
  const consoleErrors: string[] = [];
  const pageErrors: string[] = [];
  const fileNotFoundErrors: string[] = [];
  const corsErrors: string[] = [];
  const unknownSchemeErrors: string[] = [];

  const electronApp = await electron.launch({
    executablePath: resolveElectronBinary(),
    args: [
      '--use-mock-keychain',
      `--user-data-dir=${userData.dir}`,
      ELECTRON_ENTRY_PATH,
    ],
    cwd: DESKTOP_DIR,
    env: launchEnv,
  });

  const childProc = electronApp.process();
  childProc.stderr?.on('data', (chunk: Buffer) => {
    const text = chunk.toString('utf8');
    if (
      /fatal startup error|UnhandledPromiseRejection|Uncaught Exception|TypeError:|ReferenceError:/i.test(
        text,
      )
    ) {
      mainProcessErrors.push(text.trim());
    }
  });

  try {
    const page = await electronApp.firstWindow();
    page.on('console', (msg) => {
      if (msg.type() !== 'error') return;
      const text = msg.text();
      consoleErrors.push(text);
      if (text.includes('ERR_FILE_NOT_FOUND')) {
        fileNotFoundErrors.push(text);
      }
      if (text.includes('ERR_UNKNOWN_URL_SCHEME')) {
        unknownSchemeErrors.push(text);
      }
      if (/cors|access-control-allow-origin/i.test(text)) {
        corsErrors.push(text);
      }
    });
    page.on('pageerror', (err) => {
      pageErrors.push(err.message);
    });
    page.on('requestfailed', (req) => {
      const failure = req.failure()?.errorText ?? '';
      if (failure.includes('ERR_FILE_NOT_FOUND')) {
        fileNotFoundErrors.push(`${req.url()} -> ${failure}`);
      }
      if (failure.includes('ERR_UNKNOWN_URL_SCHEME')) {
        unknownSchemeErrors.push(`${req.url()} -> ${failure}`);
      }
      if (/cors/i.test(failure)) {
        corsErrors.push(`${req.url()} -> ${failure}`);
      }
    });

    await page.waitForLoadState('domcontentloaded');

    // 1. 校验确从打包后的 file://.../app/dist/index.html 加载，非白屏，preload 桥接就绪且零明文 Token IPC
    expect(page.url()).toMatch(/^file:\/\/.*\/app\/dist\/index\.html(#.*)?$/);
    const bridgeInfo = await page.evaluate(async () => {
      const desktop = window.elloDesktop as
        | (Record<string, unknown> & {
            isElectron?: boolean;
            setZoomFactor?: unknown;
            getLocalApiPort?: unknown;
            proxyHasToken?: (source: 'local' | 'manual') => Promise<boolean>;
          })
        | undefined;
      const hasLocalToken =
        typeof desktop?.proxyHasToken === 'function'
          ? await desktop.proxyHasToken('local')
          : false;
      return {
        isElectron: desktop?.isElectron === true,
        hasSetZoom: typeof desktop?.setZoomFactor === 'function',
        hasLocalPort: typeof desktop?.getLocalApiPort === 'function',
        hasReadLocalToken: desktop ? 'readLocalToken' in desktop : false,
        hasLoadRemoteToken: desktop ? 'loadRemoteToken' in desktop : false,
        hasLocalToken,
        rootLength: document.getElementById('root')?.innerHTML.length ?? 0,
      };
    });
    expect(bridgeInfo.isElectron).toBe(true);
    expect(bridgeInfo.hasSetZoom).toBe(true);
    expect(bridgeInfo.hasLocalPort).toBe(true);
    expect(bridgeInfo.hasReadLocalToken).toBe(false);
    expect(bridgeInfo.hasLoadRemoteToken).toBe(false);
    expect(bridgeInfo.hasLocalToken).toBe(true);

    // 2. 非白屏且自动发现非 8765 本机端口
    await expect(
      page.getByRole('heading', { name: '连接 Ello' }),
    ).toBeVisible();
    const localBtn = page.getByRole('button', {
      name: /使用这台 Mac 上的 Ello/,
    });
    await expect(localBtn).toBeVisible();
    await expect(localBtn).toContainText(`http://127.0.0.1:${shellPort}`);

    // 3. 验证真实 Electron webFrame 缩放可用且限幅安全
    const zoomApplied = await page.evaluate(() => {
      const applied = window.elloDesktop?.setZoomFactor(16 / 14);
      window.elloDesktop?.setZoomFactor(1);
      return applied ?? null;
    });
    expect(zoomApplied).toBeCloseTo(16 / 14, 5);

    // 4. 点击「使用这台 Mac 上的 Ello」，经主进程 DesktopApiProxy 绕过 CORS 直连真实 ello serve 并进入主工作台
    await localBtn.click();
    await expect(
      page.getByRole('navigation', { name: '主导航' }),
    ).toBeVisible();
    await expect(page.getByRole('navigation', { name: 'Bots' })).toBeVisible();
    await expect(page.getByRole('button', { name: '在线' })).toBeVisible();

    // 4.5 断言真实本机 Token 未泄漏至渲染进程任何存储或 DOM
    const tokenLeaked = await page.evaluate((secret) => {
      const localDump = JSON.stringify(localStorage);
      const sessionDump = JSON.stringify(sessionStorage);
      const htmlDump = document.documentElement.innerHTML;
      return (
        localDump.includes(secret) ||
        sessionDump.includes(secret) ||
        htmlDump.includes(secret)
      );
    }, realLocalToken);
    expect(tokenLeaked).toBe(false);

    // 4.6 真机 Electron 40 验证 ello-preview:// 授权 IPC + 隔离 iframe 真实 HTTP 200 渲染 + 撤销
    const previewSmokeHtmlPath = join(elloHome, 'preview-smoke.html');
    const nonHtmlSecretPath = join(elloHome, 'secret.env');
    writeFileSync(
      previewSmokeHtmlPath,
      '<!doctype html><html><head><meta charset="utf-8"><title>Smoke Preview</title></head><body><h1>Ello Preview Protocol Live OK</h1><p id="status">pending</p><script>document.getElementById("status").textContent = "script-ok";</script></body></html>',
      'utf8',
    );
    writeFileSync(nonHtmlSecretPath, 'SECRET_TOKEN=blocked\n', 'utf8');

    const previewAuth = await page.evaluate(async (allowedRoot) => {
      const desktop = window.elloDesktop;
      if (!desktop) {
        throw new Error('window.elloDesktop is unavailable');
      }
      let rejectedNonHtml = false;
      try {
        await desktop.authorizeHtmlPreview({
          filePath: 'secret.env',
          allowedRoot,
        });
      } catch {
        rejectedNonHtml = true;
      }

      const auth = await desktop.authorizeHtmlPreview({
        filePath: 'preview-smoke.html',
        allowedRoot,
      });

      const iframe = document.createElement('iframe');
      iframe.dataset.testid = 'smoke-ello-preview-iframe';
      iframe.setAttribute('sandbox', 'allow-scripts');
      iframe.setAttribute('referrerpolicy', 'no-referrer');
      iframe.style.width = '400px';
      iframe.style.height = '160px';
      iframe.style.border = '0';

      await new Promise<void>((resolveLoad, rejectLoad) => {
        const timer = window.setTimeout(() => {
          rejectLoad(new Error('Timed out loading ello-preview:// iframe'));
        }, 10_000);
        iframe.addEventListener(
          'load',
          () => {
            window.clearTimeout(timer);
            resolveLoad();
          },
          { once: true },
        );
        iframe.src = auth.previewUrl;
        document.body.appendChild(iframe);
      });

      return {
        rejectedNonHtml,
        token: auth.token,
        previewUrl: auth.previewUrl,
        partition: auth.partition,
      };
    }, elloHome);

    expect(previewAuth.rejectedNonHtml).toBe(true);
    expect(previewAuth.partition).toBe('ello-doc-preview');
    expect(previewAuth.previewUrl).toMatch(
      /^ello-preview:\/\/local\/[0-9a-f]+\/preview-smoke\.html$/,
    );

    const previewFrame = page.frameLocator(
      '[data-testid="smoke-ello-preview-iframe"]',
    );
    await expect(
      previewFrame.getByRole('heading', {
        name: 'Ello Preview Protocol Live OK',
      }),
    ).toBeVisible();
    await expect(previewFrame.locator('#status')).toHaveText('script-ok');

    const revokedResult = await page.evaluate(async (token) => {
      document
        .querySelector('[data-testid="smoke-ello-preview-iframe"]')
        ?.remove();
      return await window.elloDesktop?.revokeHtmlPreview(token);
    }, previewAuth.token);
    expect(revokedResult).toEqual({ revoked: true });

    // 5. 严格零错误断言
    expect(fileNotFoundErrors).toEqual([]);
    expect(unknownSchemeErrors).toEqual([]);
    expect(corsErrors).toEqual([]);
    expect(mainProcessErrors).toEqual([]);
    expect(pageErrors).toEqual([]);
    expect(consoleErrors).toEqual([]);
  } finally {
    await electronApp.close().catch(() => undefined);
    userData.cleanup();
  }
});
