import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { loadElectronRuntime } from './electron-types.js';
import { createElloDesktopApp } from './main.js';
import { isManagedServerDisabledByEnv } from './managed-server.js';
import { resolveDesktopEntryTarget } from './protocol-url.js';
import { isUpdateCheckDisabledByEnv } from './update-checker.js';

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

  const runtime = loadElectronRuntime();
  const { appUrl, distHtmlPath } = resolveDesktopEntryTarget({
    currentDir,
    packageRoot,
    resourcesPath,
    isPackaged: Boolean(runtime.app.isPackaged),
    env: process.env,
  });

  const enableTray = process.env.ELLO_DESKTOP_DISABLE_TRAY !== '1';
  const enableSingleInstanceLock =
    process.env.ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE !== '1';
  const enableProtocolClient =
    process.env.ELLO_DESKTOP_DISABLE_PROTOCOL_CLIENT !== '1';
  const enableUpdateCheck = !isUpdateCheckDisabledByEnv(process.env);
  const prewarmBrowserPool = process.env.ELLO_DESKTOP_DISABLE_PREWARM !== '1';
  const manageLocalServer = !isManagedServerDisabledByEnv(process.env);
  const autoConnectLocalHostBridge =
    process.env.ELLO_DESKTOP_DISABLE_HOST_BRIDGE !== '1';

  const desktopApp = createElloDesktopApp({
    appUrl,
    distHtmlPath,
    preloadPath,
    hostBridgeUrl: process.env.ELLO_HOST_BRIDGE_URL?.trim() || undefined,
    hostBridgeTicket: process.env.ELLO_HOST_BRIDGE_TICKET?.trim() || undefined,
    autoConnectLocalHostBridge,
    enableTray,
    enableSingleInstanceLock,
    enableProtocolClient,
    enableUpdateCheck,
    initialArgv: process.argv,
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
