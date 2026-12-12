import { existsSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { loadElectronRuntime } from './electron-types.js';
import { createElloDesktopApp } from './main.js';
import { ELLO_PREVIEW_SCHEME } from './preview-protocol.js';

const DEFAULT_DEV_APP_URL = 'http://127.0.0.1:5173';

/**
 * 解析并启动真实 Electron 桌面主进程（编译产物 `dist/entry.js`，对应 `package.json#main`）。
 */
async function bootstrap(): Promise<void> {
  const currentDir = path.dirname(fileURLToPath(import.meta.url));
  const preloadPath = path.join(currentDir, 'preload-entry.cjs');

  const envAppUrl = process.env.ELLO_DESKTOP_APP_URL?.trim();
  const envDistHtml = process.env.ELLO_DESKTOP_DIST_HTML?.trim();
  const bundledDistHtml = path.resolve(currentDir, '../../app/dist/index.html');

  const appUrl = envAppUrl
    ? envAppUrl
    : !envDistHtml && !existsSync(bundledDistHtml)
      ? DEFAULT_DEV_APP_URL
      : undefined;
  const distHtmlPath = envDistHtml
    ? envDistHtml
    : !appUrl && existsSync(bundledDistHtml)
      ? bundledDistHtml
      : undefined;

  const enableTray = process.env.ELLO_DESKTOP_DISABLE_TRAY !== '1';
  const enableSingleInstanceLock =
    process.env.ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE !== '1';

  const runtime = loadElectronRuntime();
  runtime.protocol?.registerSchemesAsPrivileged?.([
    {
      scheme: ELLO_PREVIEW_SCHEME,
      privileges: {
        standard: true,
        secure: true,
        supportFetchAPI: false,
        corsEnabled: false,
      },
    },
  ]);
  const desktopApp = createElloDesktopApp({
    appUrl,
    distHtmlPath,
    preloadPath,
    hostBridgeUrl: process.env.ELLO_HOST_BRIDGE_URL?.trim() || undefined,
    hostBridgeTicket: process.env.ELLO_HOST_BRIDGE_TICKET?.trim() || undefined,
    enableTray,
    enableSingleInstanceLock,
    runtime,
  });

  const handleSignal = () => {
    void desktopApp.dispose().finally(() => {
      runtime.app.quit();
    });
  };
  process.once('SIGINT', handleSignal);
  process.once('SIGTERM', handleSignal);

  const result = await desktopApp.start();
  if (!result.acquiredLock) {
    return;
  }

  console.info(
    `[ello-desktop] ready (cdpPort=${result.cdpPort}, source=${appUrl ?? distHtmlPath ?? 'unknown'})`,
  );
}

void bootstrap().catch((error: unknown) => {
  const message =
    error instanceof Error ? (error.stack ?? error.message) : String(error);
  console.error(`[ello-desktop] fatal startup error:\n${message}`);
  process.exitCode = 1;
});
