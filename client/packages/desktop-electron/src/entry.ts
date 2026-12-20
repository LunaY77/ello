import { existsSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { loadElectronRuntime } from './electron-types.js';
import { createElloDesktopApp } from './main.js';
import { isManagedServerDisabledByEnv } from './managed-server.js';

const DEFAULT_DEV_APP_URL = 'http://127.0.0.1:5173';

/**
 * 解析并启动真实 Electron 桌面主进程（编译产物 `dist/entry.js`，对应 `package.json#main`）。
 */
async function bootstrap(): Promise<void> {
  const currentDir = path.dirname(fileURLToPath(import.meta.url));
  const packageRoot = path.resolve(currentDir, '..');
  const repoRoot = path.resolve(packageRoot, '..', '..', '..');
  const resourcesPath = (process as NodeJS.Process & { resourcesPath?: string })
    .resourcesPath;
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
  const prewarmBrowserPool = process.env.ELLO_DESKTOP_DISABLE_PREWARM !== '1';
  const manageLocalServer = !isManagedServerDisabledByEnv(process.env);
  const autoConnectLocalHostBridge =
    process.env.ELLO_DESKTOP_DISABLE_HOST_BRIDGE !== '1';

  const runtime = loadElectronRuntime();
  const desktopApp = createElloDesktopApp({
    appUrl,
    distHtmlPath,
    preloadPath,
    hostBridgeUrl: process.env.ELLO_HOST_BRIDGE_URL?.trim() || undefined,
    hostBridgeTicket: process.env.ELLO_HOST_BRIDGE_TICKET?.trim() || undefined,
    autoConnectLocalHostBridge,
    enableTray,
    enableSingleInstanceLock,
    prewarmBrowserPool,
    manageLocalServer,
    resourcesPath,
    packageRoot,
    repoRoot,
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

  const serverStatus = desktopApp.managedServer.getStatus();
  const serverNote =
    serverStatus.mode === 'managed' || serverStatus.mode === 'external'
      ? `${serverStatus.mode}:${serverStatus.url}(pid=${String(serverStatus.pid)})`
      : `${serverStatus.mode}:${serverStatus.reason}`;

  console.info(
    `[ello-desktop] ready (cdpPort=${String(result.cdpPort)}, server=${serverNote}, source=${appUrl ?? distHtmlPath ?? 'unknown'})`,
  );
}

void bootstrap().catch((error: unknown) => {
  const message =
    error instanceof Error ? (error.stack ?? error.message) : String(error);
  console.error(`[ello-desktop] fatal startup error:\n${message}`);
  process.exitCode = 1;
});
