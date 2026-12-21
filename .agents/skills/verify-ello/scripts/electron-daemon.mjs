#!/usr/bin/env node
import { appendFileSync, existsSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { resolve } from 'node:path';

function sleep(ms) {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

function writeJsonAtomic(filePath, value) {
  const tmpPath = `${filePath}.tmp.${process.pid}`;
  writeFileSync(tmpPath, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o600 });
  renameSync(tmpPath, filePath);
}

async function closeElectronSafely(electronApp, childProc) {
  if (electronApp) {
    await Promise.race([electronApp.close().catch(() => undefined), sleep(3_500)]);
  }
  if (childProc?.pid) {
    try {
      process.kill(childProc.pid, 0);
      process.kill(childProc.pid, 'SIGTERM');
    } catch {
      return;
    }
    const deadline = Date.now() + 1_500;
    while (Date.now() < deadline) {
      try {
        process.kill(childProc.pid, 0);
      } catch {
        return;
      }
      await sleep(100);
    }
    try {
      process.kill(childProc.pid, 'SIGKILL');
    } catch {}
  }
}

async function main() {
  const configPath = process.argv[2];
  if (!configPath || !existsSync(configPath)) {
    throw new Error('Usage: electron-daemon.mjs <config.json>');
  }
  const config = JSON.parse(readFileSync(configPath, 'utf8'));
  const appDir = resolve(config.repoRoot, 'client', 'packages', 'app');
  const desktopDir = resolve(config.repoRoot, 'client', 'packages', 'desktop-electron');
  const distHtmlPath = resolve(appDir, 'dist', 'index.html');
  const desktopEntryPath = resolve(desktopDir, 'dist', 'entry.js');

  const appRequire = createRequire(resolve(appDir, 'package.json'));
  const desktopRequire = createRequire(resolve(desktopDir, 'package.json'));
  const { _electron: electron } = appRequire('@playwright/test');
  const electronBinary = desktopRequire('electron');

  if (typeof electronBinary !== 'string' || !existsSync(electronBinary)) {
    throw new Error(`Electron binary not found from ${desktopDir}`);
  }
  if (!existsSync(distHtmlPath) || !existsSync(desktopEntryPath)) {
    throw new Error('Missing built client dist artifacts; build @ello/desktop-electron and @ello/app first');
  }

  const appendTelemetry = (entry) => {
    appendFileSync(
      config.telemetryFile,
      `${JSON.stringify({ ts: new Date().toISOString(), ...entry })}\n`,
      'utf8',
    );
  };

  const launchEnv = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (typeof value === 'string') {
      launchEnv[key] = value;
    }
  }
  delete launchEnv.ELECTRON_RUN_AS_NODE;
  delete launchEnv.ELLO_DESKTOP_APP_URL;
  launchEnv.ELLO_HOME = config.elloHome;
  launchEnv.ELLO_DATA_DIR = config.elloHome;
  launchEnv.ELLO_DESKTOP_DIST_HTML = distHtmlPath;
  launchEnv.ELLO_DESKTOP_DISABLE_SINGLE_INSTANCE = '1';
  launchEnv.ELLO_DESKTOP_DISABLE_TRAY = '1';
  if (config.hostBridgeUrl) {
    launchEnv.ELLO_HOST_BRIDGE_URL = config.hostBridgeUrl;
  }
  if (config.hostBridgeTicket) {
    launchEnv.ELLO_HOST_BRIDGE_TICKET = config.hostBridgeTicket;
  }

  const electronApp = await electron.launch({
    executablePath: electronBinary,
    args: [
      '--use-mock-keychain',
      `--user-data-dir=${config.userDataDir}`,
      `--remote-debugging-port=${config.cdpPort}`,
      desktopEntryPath,
    ],
    cwd: desktopDir,
    env: launchEnv,
  });

  const childProc = electronApp.process();
  let cdpWsEndpoint = null;

  try {
    childProc.stderr?.on('data', (chunk) => {
      const text = chunk.toString('utf8');
      for (const line of text.split(/\r?\n/)) {
        const trimmed = line.trim();
        if (!trimmed) continue;
        const wsMatch = trimmed.match(/^DevTools listening on (ws:\/\/\S+)$/);
        if (wsMatch) {
          cdpWsEndpoint = wsMatch[1];
        }
        if (/fatal startup error|UnhandledPromiseRejection|Uncaught Exception|TypeError:|ReferenceError:/i.test(trimmed)) {
          appendTelemetry({ kind: 'main_process_error', text: trimmed });
        }
      }
    });

    const attachedPages = new WeakSet();
    const attachPageTelemetry = (targetPage) => {
      if (attachedPages.has(targetPage)) return;
      attachedPages.add(targetPage);
      targetPage.on('console', (msg) => {
        if (msg.type() !== 'error') return;
        appendTelemetry({
          kind: 'console_error',
          pageUrl: targetPage.url(),
          text: msg.text(),
          location: msg.location(),
        });
      });
      targetPage.on('pageerror', (err) => {
        appendTelemetry({
          kind: 'page_error',
          pageUrl: targetPage.url(),
          text: err.message,
          stack: err.stack ?? '',
        });
      });
      targetPage.on('requestfailed', (req) => {
        appendTelemetry({
          kind: 'request_failed',
          pageUrl: targetPage.url(),
          method: req.method(),
          url: req.url(),
          errorText: req.failure()?.errorText ?? 'failed',
        });
      });
    };

    electronApp.on('window', attachPageTelemetry);
    const page = await electronApp.firstWindow();
    attachPageTelemetry(page);
    await page.waitForLoadState('domcontentloaded');

    if (config.autoConnect !== false) {
      const localConnectButton = page
        .locator('[data-testid="connect-local-btn"]')
        .or(
          page.getByRole('button', {
            name: /本机服务|Local service|使用这台 Mac 上的 Ello|Use Ello on this Mac/i,
          }),
        )
        .first();
      const statusConnection = page.locator('[data-testid="status-connection"]');
      const expectedTargetUrl = `http://127.0.0.1:${config.apiPort}`;
      const expectedHostPort = `127.0.0.1:${config.apiPort}`;
      const deadline = Date.now() + 30_000;
      let connected = false;
      let lastSeenButtonText = '';
      while (Date.now() < deadline) {
        if (await statusConnection.isVisible().catch(() => false)) {
          const statusText = (await statusConnection.textContent().catch(() => '')) ?? '';
          if (/在线|Online|运行中|running/i.test(statusText)) {
            connected = true;
            break;
          }
        }
        if (await localConnectButton.isVisible().catch(() => false)) {
          const btnText = (await localConnectButton.textContent().catch(() => '')) ?? '';
          lastSeenButtonText = btnText;
          if (btnText.includes(expectedTargetUrl) || btnText.includes(expectedHostPort)) {
            await localConnectButton.click();
            await statusConnection.waitFor({ state: 'visible', timeout: 15_000 });
            connected = true;
            break;
          }
        }
        await sleep(150);
      }
      if (!connected) {
        throw new Error(
          `Timed out connecting Electron workbench to ${expectedTargetUrl} (last ConnectScreen button text: ${lastSeenButtonText || 'none'})`,
        );
      }
      await page
        .locator('[data-testid="home-canvas"], [data-testid="bot-space-workspace"]')
        .first()
        .waitFor({ state: 'visible', timeout: 15_000 });
    }

    if (config.initialScreenshotPath) {
      await page.screenshot({
        path: config.initialScreenshotPath,
        animations: 'disabled',
      });
    }

    let shuttingDown = false;
    const shutdown = async () => {
      if (shuttingDown) return;
      shuttingDown = true;
      await closeElectronSafely(electronApp, childProc);
      process.exit(0);
    };

    process.once('SIGTERM', () => {
      void shutdown();
    });
    process.once('SIGINT', () => {
      void shutdown();
    });
    childProc.once('exit', () => {
      if (!shuttingDown) {
        process.exit(0);
      }
    });

    writeJsonAtomic(config.readyFile, {
      daemonPid: process.pid,
      electronPid: childProc.pid ?? null,
      cdpPort: config.cdpPort,
      cdpEndpoint: `http://127.0.0.1:${config.cdpPort}`,
      cdpWsEndpoint,
      pageUrl: page.url(),
      readyAt: new Date().toISOString(),
    });

    setInterval(() => {}, 60_000);
  } catch (err) {
    await closeElectronSafely(electronApp, childProc);
    throw err;
  }
}

main().catch((err) => {
  process.stderr.write(`${err instanceof Error ? err.stack ?? err.message : String(err)}\n`);
  process.exit(1);
});
