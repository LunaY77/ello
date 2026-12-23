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

test('packaged Electron loads file:// app/dist/index.html, auto-discovers non-18421 port, proxies to compiled Go ello-server without CORS or white screen', async () => {
  const elloHome = requiredEnv('ELLO_ELECTRON_SMOKE_HOME');
  const shellPortRaw = requiredEnv('ELLO_ELECTRON_SMOKE_PORT');
  const shellPort = Number(shellPortRaw);
  expect(Number.isInteger(shellPort)).toBe(true);
  expect(shellPort).not.toBe(18421);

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

  const directTokenPath = join(elloHome, 'api.token');
  const runSubdirTokenPath = join(elloHome, 'run', 'api.token');
  const realLocalToken = readFileSync(
    existsSync(directTokenPath) ? directTokenPath : runSubdirTokenPath,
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

    // 2. 非白屏且自动发现非 18421 本机端口
    await expect(
      page.getByRole('heading', { name: '添加 Ello 主机' }),
    ).toBeVisible();
    const localBtn = page.getByTestId('connect-local-btn');
    await expect(localBtn).toBeVisible();
    await expect(localBtn).toContainText('本机服务');
    await expect(localBtn).toContainText(`127.0.0.1:${shellPort}`);

    // 3. 验证真实 Electron webFrame 缩放可用且限幅安全
    const zoomApplied = await page.evaluate(() => {
      const applied = window.elloDesktop?.setZoomFactor(16 / 14);
      window.elloDesktop?.setZoomFactor(1);
      return applied ?? null;
    });
    expect(zoomApplied).toBeCloseTo(16 / 14, 5);

    // 4. 点击「本机服务」，经主进程 DesktopApiProxy 绕过 CORS 直连真实 ello-server 并进入主工作台
    await localBtn.click();
    await expect(page.getByTestId('chrome-sidebar')).toBeVisible();
    await expect(page.getByTestId('chrome-topbar')).toBeVisible();
    await expect(page.getByTestId('all-bots-canvas')).toBeVisible();
    const hostSwitcher = page.getByTestId('chrome-host-switcher');
    await expect(hostSwitcher).toBeVisible();
    await expect(hostSwitcher).toContainText('本机服务');
    await expect(hostSwitcher.locator('.bg-success')).toBeVisible();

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

    // 4.6 真机 Electron 40 验证 WebContentsView 受控 file:// 直开本地 HTML + 敏感目录拦截
    const localWorkspaceDir = mkdtempSync(join(tmpdir(), 'ello-smoke-ws-'));
    const smokeHtmlPath = join(localWorkspaceDir, 'preview-smoke.html');
    writeFileSync(
      smokeHtmlPath,
      '<!doctype html><html><head><meta charset="utf-8"><title>Local HTML Smoke</title></head><body><h1>Ello Local HTML Live OK</h1></body></html>',
      'utf8',
    );
    try {
      const localBrowserCheck = await page.evaluate(
        async ({ htmlPath, workspaceRoot, sensitiveHome }) => {
          const desktop = window.elloDesktop;
          if (!desktop) {
            throw new Error('window.elloDesktop is unavailable');
          }
          const htmlUrl = `file://${htmlPath}`;
          let rejectedSensitiveRoot = false;
          try {
            await desktop.createBrowserTab({
              browserTabId: 'btab_smoke_bad',
              profileId: 'default',
              url: htmlUrl,
              allowedLocalRoot: sensitiveHome,
            });
          } catch {
            rejectedSensitiveRoot = true;
          }

          const snap = await desktop.createBrowserTab({
            browserTabId: 'btab_smoke_local',
            profileId: 'default',
            url: htmlUrl,
            allowedLocalRoot: workspaceRoot,
          });
          const hasFreezeFrameApi =
            typeof desktop.captureBrowserFreezeFrame === 'function';
          if (hasFreezeFrameApi) {
            await desktop.captureBrowserFreezeFrame?.('btab_smoke_local');
          }
          await desktop.closeBrowserTab('btab_smoke_local');
          return {
            rejectedSensitiveRoot,
            openedUrl: snap.url,
            hasFreezeFrameApi,
          };
        },
        {
          htmlPath: smokeHtmlPath,
          workspaceRoot: localWorkspaceDir,
          sensitiveHome: elloHome,
        },
      );

      expect(localBrowserCheck.rejectedSensitiveRoot).toBe(true);
      expect(localBrowserCheck.openedUrl).toContain('preview-smoke.html');
      expect(localBrowserCheck.hasFreezeFrameApi).toBe(true);
    } finally {
      rmSync(localWorkspaceDir, { recursive: true, force: true });
    }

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
