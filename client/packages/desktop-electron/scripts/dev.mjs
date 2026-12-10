import { spawn, spawnSync } from 'node:child_process';
import { createRequire } from 'node:module';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const pkgDir = fileURLToPath(new URL('..', import.meta.url));
const clientDir = resolve(pkgDir, '..', '..');
const appDir = resolve(clientDir, 'packages', 'app');

const args = new Set(process.argv.slice(2));
const useMock = args.has('--mock');

const appPort = Number(process.env.ELLO_DEV_APP_PORT ?? 5173);
const appUrl = `http://127.0.0.1:${appPort}`;
const backendPort = Number(process.env.FAKE_BACKEND_PORT ?? 8765);
const backendToken = process.env.FAKE_BACKEND_TOKEN ?? 'dev-token';
const backendUrl = `http://127.0.0.1:${backendPort}`;

/** 精确记录所有子进程，退出时按 PID 逐一终止，绝不使用 pkill/killall。 */
const children = new Set();
let shuttingDown = false;

function cleanupChildren(signal = 'SIGTERM') {
  if (shuttingDown) return;
  shuttingDown = true;
  for (const child of children) {
    if (child.exitCode === null && child.signalCode === null && child.pid) {
      try {
        process.kill(child.pid, signal);
      } catch {
        // 进程已退出时忽略。
      }
    }
  }
  children.clear();
}

function trackChild(child) {
  children.add(child);
  child.once('exit', () => {
    children.delete(child);
  });
  return child;
}

async function waitForHttp(url, { timeoutMs = 30_000, headers } = {}) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url, { headers });
      if (res.status < 500) {
        return;
      }
    } catch {
      // 服务尚未监听，继续轮询。
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

function resolveElectronBinary() {
  const req = createRequire(resolve(pkgDir, 'package.json'));
  const electronPath = req('electron');
  if (typeof electronPath !== 'string' || !electronPath) {
    throw new Error('Failed to resolve Electron binary path');
  }
  return electronPath;
}

async function main() {
  // 1. 构建 @ello/desktop-electron（含 dist/entry.js 与 dist/preload-entry.cjs）
  const buildResult = spawnSync(
    'pnpm',
    ['--dir', clientDir, '--filter', '@ello/desktop-electron', 'build'],
    { stdio: 'inherit' },
  );
  if (buildResult.status !== 0) {
    process.exit(buildResult.status ?? 1);
  }

  // 2. 可选：启动 fake-backend（--mock 模式一键开箱实测）
  if (useMock) {
    console.log(
      `[ello-desktop] starting fake-backend on ${backendUrl} (token: ${backendToken})`,
    );
    const fakeBackend = trackChild(
      spawn(process.execPath, [resolve(appDir, 'scripts', 'fake-backend.ts')], {
        cwd: appDir,
        env: {
          ...process.env,
          FAKE_BACKEND_PORT: String(backendPort),
          FAKE_BACKEND_TOKEN: backendToken,
          FAKE_BACKEND_CORS_ORIGINS: appUrl,
        },
        stdio: 'inherit',
      }),
    );
    fakeBackend.once('exit', (code) => {
      if (!shuttingDown) {
        console.error(`[ello-desktop] fake-backend exited early (${code})`);
        cleanupChildren();
        process.exit(code ?? 1);
      }
    });
    await waitForHttp(`${backendUrl}/v1/health`, {
      headers: { Authorization: `Bearer ${backendToken}` },
    });
  }

  // 3. 启动 @ello/app Vite 开发服务器
  console.log(`[ello-desktop] starting Vite dev server on ${appUrl}`);
  const vite = trackChild(
    spawn(
      'pnpm',
      [
        '--dir',
        clientDir,
        '--filter',
        '@ello/app',
        'exec',
        'vite',
        '--host',
        '127.0.0.1',
        '--port',
        String(appPort),
        '--strictPort',
      ],
      { cwd: clientDir, stdio: 'inherit' },
    ),
  );
  vite.once('exit', (code) => {
    if (!shuttingDown) {
      console.error(`[ello-desktop] Vite exited early (${code})`);
      cleanupChildren();
      process.exit(code ?? 1);
    }
  });
  await waitForHttp(appUrl);

  // 4. 拉起真实 Electron 主进程（务必删除 ELECTRON_RUN_AS_NODE 防止被父环境干扰）
  const electronBinary = resolveElectronBinary();
  const electronEnv = { ...process.env };
  delete electronEnv.ELECTRON_RUN_AS_NODE;
  electronEnv.ELLO_DESKTOP_APP_URL = appUrl;

  console.log(`[ello-desktop] launching Electron -> ${appUrl}`);
  const electronArgs = [];
  if (process.env.ELLO_DESKTOP_USE_SYSTEM_KEYCHAIN !== '1') {
    electronArgs.push('--use-mock-keychain');
  }
  electronArgs.push(resolve(pkgDir, 'dist', 'entry.js'));
  const electronProc = trackChild(
    spawn(electronBinary, electronArgs, {
      cwd: pkgDir,
      env: electronEnv,
      stdio: 'inherit',
    }),
  );

  const handleSignal = () => {
    cleanupChildren('SIGTERM');
    process.exit(0);
  };
  process.on('SIGINT', handleSignal);
  process.on('SIGTERM', handleSignal);

  electronProc.once('exit', (code) => {
    cleanupChildren('SIGTERM');
    process.exit(code ?? 0);
  });
}

main().catch((err) => {
  console.error('[ello-desktop] failed to start:', err);
  cleanupChildren('SIGTERM');
  process.exit(1);
});
