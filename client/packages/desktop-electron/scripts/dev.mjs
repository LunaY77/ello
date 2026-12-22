import { spawn, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { homedir, tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const pkgDir = fileURLToPath(new URL('..', import.meta.url));
const clientDir = resolve(pkgDir, '..', '..');
const repoRoot = resolve(clientDir, '..');
const serverDir = resolve(repoRoot, 'server');
const appDir = resolve(clientDir, 'packages', 'app');

const args = new Set(process.argv.slice(2));
const useMock = args.has('--mock');
const noBackend = args.has('--no-backend');

const appPort = Number(process.env.ELLO_DEV_APP_PORT ?? 5173);
const appUrl = `http://127.0.0.1:${appPort}`;
const backendPort = Number(
  process.env.ELLO_DEV_API_PORT ?? process.env.FAKE_BACKEND_PORT ?? 18421,
);
const backendToken = process.env.FAKE_BACKEND_TOKEN ?? 'dev-token';
const backendUrl = `http://127.0.0.1:${backendPort}`;

/** 精确记录所有子进程，退出时按 PID 逐一终止，绝不使用 pkill/killall。 */
const children = new Set();
let shuttingDown = false;
let tempReadyDir = null;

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
  if (tempReadyDir) {
    try {
      rmSync(tempReadyDir, { recursive: true, force: true });
    } catch {
      // 忽略清理临时文件失败。
    }
    tempReadyDir = null;
  }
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

async function waitForReadyFile(readyFile, child, timeoutMs = 30_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) {
      throw new Error(
        `ello-server exited early (code=${child.exitCode}, signal=${child.signalCode})`,
      );
    }
    if (existsSync(readyFile)) {
      const raw = readFileSync(readyFile, 'utf8').trim();
      if (raw) {
        const parsed = JSON.parse(raw);
        if (parsed.event === 'server_listening' && parsed.url) {
          return parsed;
        }
      }
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`Timed out waiting for ello-server ready file: ${readyFile}`);
}

function resolveElectronBinary() {
  const req = createRequire(resolve(pkgDir, 'package.json'));
  const electronPath = req('electron');
  if (typeof electronPath !== 'string' || !electronPath) {
    throw new Error('Failed to resolve Electron binary path');
  }
  return electronPath;
}

async function loadRuntimeBinaries() {
  return import(
    pathToFileURL(resolve(pkgDir, 'dist', 'runtime-binaries.js')).href
  );
}

async function resolveOrBuildGoServerBinary(runtimeBinaries) {
  const {
    resolveRuntimeBinary,
    nodePlatformToGoOS,
    nodeArchToGoArch,
    formatBinaryFilename,
  } = runtimeBinaries;

  const existing = resolveRuntimeBinary('ello-server', {
    packageRoot: pkgDir,
    repoRoot,
  });
  if (existing) {
    return existing;
  }

  const goTriple = `${nodePlatformToGoOS(process.platform)}-${nodeArchToGoArch(process.arch)}`;
  const outDir = resolve(repoRoot, 'dist', 'bin', goTriple);
  mkdirSync(outDir, { recursive: true });
  const outPath = join(outDir, formatBinaryFilename('ello-server'));

  console.log(`[ello-desktop] compiling Go ello-server -> ${outPath}`);
  const build = spawnSync(
    'go',
    [
      'build',
      '-trimpath',
      '-ldflags=-s -w',
      '-o',
      outPath,
      './cmd/ello-server',
    ],
    {
      cwd: serverDir,
      env: { ...process.env, CGO_ENABLED: '0' },
      stdio: 'inherit',
    },
  );
  if (build.status !== 0) {
    throw new Error(
      `Failed to build Go ello-server (exit ${build.status ?? 1})`,
    );
  }
  return outPath;
}

async function main() {
  // 1. 构建 @ello/desktop-electron（含 dist/entry.js、dist/preload-entry.cjs 与 runtime-binaries.js）
  const buildResult = spawnSync(
    'pnpm',
    ['--dir', clientDir, '--filter', '@ello/desktop-electron', 'build'],
    { stdio: 'inherit', shell: process.platform === 'win32' },
  );
  if (buildResult.status !== 0) {
    process.exit(buildResult.status ?? 1);
  }

  const elloHome = process.env.ELLO_HOME?.trim() || join(homedir(), '.ello');

  // 2. 启动后端：--mock 模式使用 fake-backend，默认直接拉起编译版 Go ello-server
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
  } else if (!noBackend) {
    const runtimeBinaries = await loadRuntimeBinaries();
    const serverBin = await resolveOrBuildGoServerBinary(runtimeBinaries);
    tempReadyDir = join(tmpdir(), `ello-desktop-dev-${process.pid}`);
    mkdirSync(tempReadyDir, { recursive: true });
    const readyFile = join(tempReadyDir, 'ready.json');

    const serverEnv = runtimeBinaries.buildBundledServerEnv({
      env: process.env,
      packageRoot: pkgDir,
      repoRoot,
      serverBinPath: serverBin,
      overrides: {
        ELLO_HOME: elloHome,
        ELLO_CORS_ORIGINS: `${appUrl},http://localhost:${appPort}`,
      },
    });

    console.log(
      `[ello-desktop] starting Go ello-server on ${backendUrl} (data-dir: ${elloHome})`,
    );
    const goServer = trackChild(
      spawn(
        serverBin,
        [
          'serve',
          '--addr',
          `127.0.0.1:${backendPort}`,
          '--internal-addr',
          '127.0.0.1:0',
          '--data-dir',
          elloHome,
          '--ready-file',
          readyFile,
        ],
        {
          cwd: repoRoot,
          env: serverEnv,
          stdio: 'inherit',
        },
      ),
    );
    goServer.once('exit', (code) => {
      if (!shuttingDown) {
        console.error(`[ello-desktop] ello-server exited early (${code})`);
        cleanupChildren();
        process.exit(code ?? 1);
      }
    });
    const ready = await waitForReadyFile(readyFile, goServer);
    console.log(`[ello-desktop] Go ello-server ready at ${ready.url}`);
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
      { cwd: clientDir, stdio: 'inherit', shell: process.platform === 'win32' },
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
  if (useMock || noBackend) {
    electronEnv.ELLO_DESKTOP_DISABLE_MANAGED_SERVER = '1';
  } else {
    electronEnv.ELLO_HOME = elloHome;
  }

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
