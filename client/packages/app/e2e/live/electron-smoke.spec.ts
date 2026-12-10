import { existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs';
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

  const userData = prepareUserDataDir();
  const launchEnv = buildElectronLaunchEnv(elloHome);

  const mainProcessErrors: string[] = [];
  const consoleErrors: string[] = [];
  const pageErrors: string[] = [];
  const fileNotFoundErrors: string[] = [];
  const corsErrors: string[] = [];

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
      if (/cors/i.test(failure)) {
        corsErrors.push(`${req.url()} -> ${failure}`);
      }
    });

    await page.waitForLoadState('domcontentloaded');

    // 1. 校验确从打包后的 file://.../app/dist/index.html 加载，非白屏，preload 桥接就绪
    expect(page.url()).toMatch(/^file:\/\/.*\/app\/dist\/index\.html(#.*)?$/);
    const bridgeInfo = await page.evaluate(() => {
      const desktop = window.elloDesktop;
      return {
        isElectron: desktop?.isElectron === true,
        hasSetZoom: typeof desktop?.setZoomFactor === 'function',
        hasLocalPort: typeof desktop?.getLocalApiPort === 'function',
        rootLength: document.getElementById('root')?.innerHTML.length ?? 0,
      };
    });
    expect(bridgeInfo.isElectron).toBe(true);
    expect(bridgeInfo.hasSetZoom).toBe(true);
    expect(bridgeInfo.hasLocalPort).toBe(true);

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

    // 5. 严格零错误断言
    expect(fileNotFoundErrors).toEqual([]);
    expect(corsErrors).toEqual([]);
    expect(mainProcessErrors).toEqual([]);
    expect(pageErrors).toEqual([]);
    expect(consoleErrors).toEqual([]);
  } finally {
    await electronApp.close().catch(() => undefined);
    userData.cleanup();
  }
});
