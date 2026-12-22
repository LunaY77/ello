import { EventEmitter } from 'node:events';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { createServer, type Server } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { PassThrough } from 'node:stream';
import type { ChildProcess } from 'node:child_process';

import { afterEach, describe, expect, it } from 'vitest';

import { createElloDesktopApp } from './main.js';
import { ManagedElloServerSupervisor } from './managed-server.js';
import {
  buildBundledServerEnv,
  captureLoginShellEnv,
  formatBinaryFilename,
  listRuntimeBinaryCandidates,
  nodeArchToGoArch,
  nodePlatformToGoOS,
  parsePosixLoginShellEnv,
  resetLoginShellEnvCacheForTests,
  resolveRuntimeBinary,
} from './runtime-binaries.js';
import { createMockElectronRuntime } from './test-helpers.js';
import { resolveElloHomeDir } from './token-store.js';

const tempDirs: string[] = [];
const httpServers: Server[] = [];

afterEach(async () => {
  resetLoginShellEnvCacheForTests();
  while (httpServers.length > 0) {
    const srv = httpServers.pop();
    if (srv) {
      await new Promise<void>((resolve) => {
        srv.close(() => {
          resolve();
        });
      });
    }
  }
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop();
    if (dir) {
      rmSync(dir, { recursive: true, force: true });
    }
  }
});

describe('runtime-binaries', () => {
  it('maps Node platform and arch identifiers to Go targets', () => {
    expect(nodePlatformToGoOS('win32')).toBe('windows');
    expect(nodePlatformToGoOS('darwin')).toBe('darwin');
    expect(nodePlatformToGoOS('linux')).toBe('linux');
    expect(nodeArchToGoArch('x64')).toBe('amd64');
    expect(nodeArchToGoArch('arm64')).toBe('arm64');
    expect(formatBinaryFilename('ello-server', 'win32')).toBe(
      'ello-server.exe',
    );
    expect(formatBinaryFilename('ello', 'darwin')).toBe('ello');
  });

  it('prefers explicit env override over staged and dist binaries', () => {
    const customBin = path.posix.join('/custom', 'ello-server');
    const stagedBin = path.posix.join(
      '/pkg',
      'resources',
      'bin',
      'linux-x64',
      'ello-server',
    );
    const resolved = resolveRuntimeBinary('ello-server', {
      platform: 'linux',
      arch: 'x64',
      env: { ELLO_SERVER_BIN: customBin },
      packageRoot: '/pkg',
      repoRoot: '/repo',
      fileExists: (candidate) =>
        candidate === customBin || candidate === stagedBin,
    });
    expect(resolved).toBe(customBin);
  });

  it('resolves Electron extraResources and universal macOS fallback cleanly', () => {
    const universalBin = path.posix.join(
      '/app.asar.unpacked',
      'bin',
      'darwin-universal',
      'ello-server',
    );
    const candidates = listRuntimeBinaryCandidates('ello-server', {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      resourcesPath: '/app.asar.unpacked',
      repoRoot: '/repo',
    });
    expect(candidates[0]).toBe(
      path.posix.join(
        '/app.asar.unpacked',
        'bin',
        'darwin-arm64',
        'ello-server',
      ),
    );
    expect(candidates).toContain(universalBin);
    expect(candidates).toContain(
      path.posix.join('/repo', 'dist', 'bin', 'darwin-arm64', 'ello-server'),
    );

    const resolved = resolveRuntimeBinary('ello-server', {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      resourcesPath: '/app.asar.unpacked',
      repoRoot: '/repo',
      fileExists: (candidate) => candidate === universalBin,
    });
    expect(resolved).toBe(universalBin);
  });

  it('resolves Windows .exe binaries from repo dist/bin/windows-amd64 with pure Windows separators', () => {
    const distExe = path.win32.join(
      'E:/code/ello',
      'dist',
      'bin',
      'windows-amd64',
      'ello.exe',
    );
    expect(distExe).toBe('E:\\code\\ello\\dist\\bin\\windows-amd64\\ello.exe');
    const resolved = resolveRuntimeBinary('ello', {
      platform: 'win32',
      arch: 'x64',
      env: {},
      repoRoot: 'E:/code/ello',
      fileExists: (candidate) => candidate === distExe,
    });
    expect(resolved).toBe(distExe);
  });

  it('returns null when no compiled binary exists', () => {
    expect(
      resolveRuntimeBinary('ello-server', {
        platform: 'linux',
        arch: 'x64',
        env: {},
        repoRoot: '/missing',
        fileExists: () => false,
      }),
    ).toBeNull();
  });

  describe('buildBundledServerEnv', () => {
    it('prepends bundled ello bin dir to POSIX PATH with deduplication, sets ELLO_CLI_BIN, and preserves input env', () => {
      const bundledDir = path.posix.join(
        '/pkg',
        'resources',
        'bin',
        'darwin-arm64',
      );
      const bundledCli = path.posix.join(bundledDir, 'ello');
      const inputEnv: NodeJS.ProcessEnv = {
        PATH: `/usr/local/bin:${bundledDir}/:/usr/bin`,
        KEEP_ME: '1',
      };

      const env = buildBundledServerEnv({
        platform: 'darwin',
        arch: 'arm64',
        env: inputEnv,
        packageRoot: '/pkg',
        overrides: {
          ELLO_HOME: '/tmp/ello-home',
        },
        fileExists: (candidate) => candidate === bundledCli,
      });

      expect(env.ELLO_CLI_BIN).toBe(bundledCli);
      expect(env.PATH).toBe(`${bundledDir}:/usr/local/bin:/usr/bin`);
      expect(env.ELLO_HOME).toBe('/tmp/ello-home');
      expect(env.KEEP_ME).toBe('1');
      // Never mutates caller's env object
      expect(inputEnv.ELLO_CLI_BIN).toBeUndefined();
      expect(inputEnv.PATH).toBe(`/usr/local/bin:${bundledDir}/:/usr/bin`);
    });

    it('resolves Windows packageRoot bundled ello without mixed slashes on any host OS', () => {
      const expectedDir = 'C:\\Ello\\resources\\bin\\win32-x64';
      const expectedCli = `${expectedDir}\\ello.exe`;

      const env = buildBundledServerEnv({
        platform: 'win32',
        arch: 'x64',
        env: { Path: 'C:\\Windows\\System32' },
        packageRoot: 'C:\\Ello',
        fileExists: (candidate) => candidate === expectedCli,
      });

      expect(env.ELLO_CLI_BIN).toBe(expectedCli);
      expect(env.Path).toBe(`${expectedDir};C:\\Windows\\System32`);
      expect(env.ELLO_CLI_BIN).not.toContain('/');
      expect(env.Path).not.toContain('/');
    });

    it('falls back to sibling ello next to serverBinPath, and prepends server dir even if ello is absent', () => {
      const serverDir = '/opt/ello/bin';
      const serverBin = `${serverDir}/ello-server`;
      const siblingCli = `${serverDir}/ello`;

      const withSibling = buildBundledServerEnv({
        platform: 'linux',
        arch: 'x64',
        env: { PATH: '/usr/bin' },
        serverBinPath: serverBin,
        fileExists: (candidate) =>
          candidate === serverBin || candidate === siblingCli,
      });
      expect(withSibling.ELLO_CLI_BIN).toBe(siblingCli);
      expect(withSibling.PATH).toBe(`${serverDir}:/usr/bin`);

      const withoutCli = buildBundledServerEnv({
        platform: 'linux',
        arch: 'x64',
        env: { PATH: '/usr/bin' },
        serverBinPath: serverBin,
        fileExists: (candidate) => candidate === serverBin,
      });
      expect(withoutCli.ELLO_CLI_BIN).toBeUndefined();
      expect(withoutCli.PATH).toBe(`${serverDir}:/usr/bin`);
    });

    it('handles Windows Path/PATH casing, semicolon delimiter, and case-insensitive deduplication', () => {
      const serverDir = 'C:\\Ello\\resources\\bin\\win32-x64';
      const serverExe = `${serverDir}\\ello-server.exe`;
      const cliExe = `${serverDir}\\ello.exe`;

      const env = buildBundledServerEnv({
        platform: 'win32',
        arch: 'x64',
        env: {
          Path: 'C:\\Windows\\System32;c:\\ello\\resources\\bin\\win32-x64\\',
          PATH: 'C:\\Tools',
        },
        serverBinPath: serverExe,
        fileExists: (candidate) =>
          candidate === serverExe || candidate === cliExe,
      });

      expect(env.ELLO_CLI_BIN).toBe(cliExe);
      expect(env.Path).toBe(`${serverDir};C:\\Windows\\System32;C:\\Tools`);
      expect(Object.prototype.hasOwnProperty.call(env, 'PATH')).toBe(false);
    });

    it('leaves PATH and ELLO_CLI_BIN untouched when no bundled binary exists', () => {
      const env = buildBundledServerEnv({
        platform: 'darwin',
        arch: 'arm64',
        env: { PATH: '/usr/bin' },
        packageRoot: '/missing',
        repoRoot: '/missing',
        serverBinPath: '/missing/ello-server',
        fileExists: () => false,
      });

      expect(env.PATH).toBe('/usr/bin');
      expect(env.ELLO_CLI_BIN).toBeUndefined();
    });

    it('initializes PATH cleanly when base env has no PATH key', () => {
      const serverBin = '/bundled/bin/ello-server';
      const cliBin = '/bundled/bin/ello';
      const env = buildBundledServerEnv({
        platform: 'darwin',
        arch: 'arm64',
        env: {},
        serverBinPath: serverBin,
        fileExists: (candidate) => candidate === cliBin,
      });

      expect(env.PATH).toBe('/bundled/bin');
      expect(env.ELLO_CLI_BIN).toBe(cliBin);
    });
  });

  describe('captureLoginShellEnv & ManagedElloServerSupervisor', () => {
    it('parses POSIX login shell env dump, prioritizes login PATH for claude/codex/agy/gh, and preserves ELLO_* overrides', async () => {
      const framed = Buffer.from(
        'banner noise\0__ELLO_LOGIN_SHELL_ENV_START__\0PATH=/opt/homebrew/bin:/Users/alice/.local/bin:/usr/bin\0ELLO_HOME=/rc/ignored\0GH_CONFIG_DIR=/Users/alice/.config/gh\0\0__ELLO_LOGIN_SHELL_ENV_END__\0trailing',
        'utf8',
      );
      expect(parsePosixLoginShellEnv(framed)).toEqual({
        PATH: '/opt/homebrew/bin:/Users/alice/.local/bin:/usr/bin',
        ELLO_HOME: '/rc/ignored',
        GH_CONFIG_DIR: '/Users/alice/.config/gh',
      });

      const merged = await captureLoginShellEnv({
        platform: 'darwin',
        skipCache: true,
        env: {
          SHELL: '/bin/zsh',
          PATH: '/usr/bin:/bin:/custom/gui-only',
          ELLO_HOME: '/explicit/ello-home',
        },
        shellProbeRunner: () =>
          Promise.resolve({
            PATH: '/opt/homebrew/bin:/Users/alice/.local/bin:/usr/bin',
            ELLO_HOME: '/from-zshrc',
          }),
      });

      expect(merged.PATH).toBe(
        '/opt/homebrew/bin:/Users/alice/.local/bin:/usr/bin:/bin:/custom/gui-only',
      );
      expect(merged.ELLO_HOME).toBe('/explicit/ello-home');
    });

    it('attaches to live external ello-server via run/server.json + /healthz and never kills external PID on stop()', async () => {
      const elloHome = mkdtempSync(path.join(tmpdir(), 'ello-ext-srv-'));
      tempDirs.push(elloHome);
      mkdirSync(path.join(elloHome, 'run'), { recursive: true });

      const srv = createServer((req, res) => {
        if (req.url === '/healthz') {
          res.writeHead(200, { 'content-type': 'application/json' });
          res.end(JSON.stringify({ ok: true }));
          return;
        }
        res.writeHead(404);
        res.end();
      });
      httpServers.push(srv);
      await new Promise<void>((resolve) => {
        srv.listen(0, '127.0.0.1', () => {
          resolve();
        });
      });
      const addr = srv.address();
      if (!addr || typeof addr === 'string') {
        throw new Error('Expected bound TCP port');
      }
      const externalUrl = `http://127.0.0.1:${String(addr.port)}`;

      writeFileSync(
        path.join(elloHome, 'run', 'server.json'),
        JSON.stringify({
          url: externalUrl,
          pid: 77889,
          started_at: '2026-12-20T01:00:00Z',
        }),
        'utf8',
      );

      let spawnCalled = false;
      const supervisor = new ManagedElloServerSupervisor({
        elloHome,
        env: {},
        isPidAlive: (pid) => pid === 77889,
        spawnProcess: (() => {
          spawnCalled = true;
          throw new Error('Must not spawn when external server is healthy');
        }) as unknown as typeof import('node:child_process').spawn,
      });

      const status = await supervisor.ensureStarted();
      expect(status).toEqual({
        mode: 'external',
        url: externalUrl,
        port: addr.port,
        pid: 77889,
      });
      expect(spawnCalled).toBe(false);

      // stop() 绝不杀外部守护进程，外部服务仍保持在线
      await supervisor.stop();
      const postStopRes = await fetch(`${externalUrl}/healthz`);
      expect(postStopRes.status).toBe(200);
    });

    it('spawns managed ello-server on 127.0.0.1:18421 when not running and sends graceful SIGTERM only to owned child on stop()', async () => {
      const elloHome = mkdtempSync(path.join(tmpdir(), 'ello-mgd-srv-'));
      tempDirs.push(elloHome);

      const srv = createServer((req, res) => {
        if (req.url === '/healthz') {
          res.writeHead(200, { 'content-type': 'application/json' });
          res.end(JSON.stringify({ ok: true }));
          return;
        }
        res.writeHead(404);
        res.end();
      });
      httpServers.push(srv);
      await new Promise<void>((resolve) => {
        srv.listen(0, '127.0.0.1', () => {
          resolve();
        });
      });
      const addr = srv.address();
      if (!addr || typeof addr === 'string') {
        throw new Error('Expected bound TCP port');
      }
      const boundUrl = `http://127.0.0.1:${String(addr.port)}`;

      let spawnedArgs: readonly string[] = [];
      let spawnedEnv: NodeJS.ProcessEnv | undefined;
      const receivedSignals: string[] = [];

      const fakeChild = new EventEmitter() as ChildProcess & {
        exitCode: number | null;
        signalCode: NodeJS.Signals | null;
        pid: number;
      };
      fakeChild.stdout = new PassThrough();
      fakeChild.stderr = new PassThrough();
      fakeChild.exitCode = null;
      fakeChild.signalCode = null;
      fakeChild.pid = 54321;
      fakeChild.kill = (signal?: NodeJS.Signals | number) => {
        const sigName: NodeJS.Signals =
          typeof signal === 'string' ? signal : 'SIGTERM';
        receivedSignals.push(sigName);
        fakeChild.signalCode = sigName;
        setImmediate(() => {
          fakeChild.emit('exit', null, sigName);
        });
        return true;
      };

      const supervisor = new ManagedElloServerSupervisor({
        elloHome,
        platform: 'darwin',
        arch: 'arm64',
        env: { ELLO_SERVER_BIN: '/bundled/bin/ello-server' },
        fileExists: (p) =>
          p === '/bundled/bin/ello-server' || p === '/bundled/bin/ello',
        isPidAlive: (pid) => pid === 54321 && fakeChild.signalCode === null,
        resolveLoginEnv: () =>
          Promise.resolve({
            PATH: '/opt/homebrew/bin:/usr/bin',
          }),
        spawnProcess: ((
          _cmd: string,
          args: readonly string[],
          opts: { env?: NodeJS.ProcessEnv },
        ) => {
          spawnedArgs = args;
          spawnedEnv = opts.env;
          const readyIdx = args.indexOf('--ready-file');
          const readyFile = readyIdx >= 0 ? args[readyIdx + 1] : undefined;
          mkdirSync(path.join(elloHome, 'run'), { recursive: true });
          writeFileSync(
            path.join(elloHome, 'run', 'server.json'),
            JSON.stringify({ url: boundUrl, pid: 54321 }),
            'utf8',
          );
          if (readyFile) {
            writeFileSync(
              readyFile,
              JSON.stringify({ event: 'server_listening', url: boundUrl }),
              'utf8',
            );
          }
          return fakeChild;
        }) as unknown as typeof import('node:child_process').spawn,
      });

      const status = await supervisor.ensureStarted();
      expect(status).toEqual({
        mode: 'managed',
        url: boundUrl,
        port: addr.port,
        pid: 54321,
        binaryPath: '/bundled/bin/ello-server',
      });
      const canonicalElloHome = realpathSync.native(elloHome);
      expect(spawnedArgs.slice(0, 7)).toEqual([
        'serve',
        '--addr',
        '127.0.0.1:18421',
        '--internal-addr',
        '127.0.0.1:0',
        '--data-dir',
        canonicalElloHome,
      ]);
      expect(spawnedEnv?.PATH).toBe('/bundled/bin:/opt/homebrew/bin:/usr/bin');
      expect(spawnedEnv?.ELLO_CLI_BIN).toBe('/bundled/bin/ello');
      expect(spawnedEnv?.ELLO_HOME).toBe(canonicalElloHome);

      // 顺序二次调用 ensureStarted() 必须幂等保持 mode='managed'，绝不误覆盖为 external 或重复 spawn
      const secondStatus = await supervisor.ensureStarted();
      expect(secondStatus).toEqual(status);
      expect(supervisor.hasOwnedProcess()).toBe(true);

      await supervisor.stop();
      expect(receivedSignals).toEqual(['SIGTERM']);
      expect(supervisor.hasOwnedProcess()).toBe(false);
    });

    it('falls through empty ELLO_DATA_DIR="" to ELLO_HOME without split-brain fallback to ~/.ello', async () => {
      const fakeUserHome = mkdtempSync(path.join(tmpdir(), 'ello-fake-home-'));
      const isolatedHome = mkdtempSync(path.join(tmpdir(), 'ello-iso-home-'));
      tempDirs.push(fakeUserHome, isolatedHome);

      const prevDataDir = process.env.ELLO_DATA_DIR;
      const prevElloHome = process.env.ELLO_HOME;
      process.env.ELLO_DATA_DIR = '   ';
      process.env.ELLO_HOME = isolatedHome;
      try {
        expect(resolveElloHomeDir('', fakeUserHome)).toBe(isolatedHome);
        expect(resolveElloHomeDir(undefined, fakeUserHome)).toBe(isolatedHome);
      } finally {
        if (prevDataDir === undefined) {
          delete process.env.ELLO_DATA_DIR;
        } else {
          process.env.ELLO_DATA_DIR = prevDataDir;
        }
        if (prevElloHome === undefined) {
          delete process.env.ELLO_HOME;
        } else {
          process.env.ELLO_HOME = prevElloHome;
        }
      }

      const srv = createServer((req, res) => {
        if (req.url === '/healthz') {
          res.writeHead(200, { 'content-type': 'application/json' });
          res.end(JSON.stringify({ ok: true }));
          return;
        }
        res.writeHead(404);
        res.end();
      });
      httpServers.push(srv);
      await new Promise<void>((resolve) => {
        srv.listen(0, '127.0.0.1', () => {
          resolve();
        });
      });
      const addr = srv.address();
      if (!addr || typeof addr === 'string') {
        throw new Error('Expected bound TCP port');
      }
      const boundUrl = `http://127.0.0.1:${String(addr.port)}`;

      let spawnedArgs: readonly string[] = [];
      let spawnedEnv: NodeJS.ProcessEnv | undefined;
      const fakeChild = new EventEmitter() as ChildProcess & {
        exitCode: number | null;
        signalCode: NodeJS.Signals | null;
        pid: number;
      };
      fakeChild.stdout = new PassThrough();
      fakeChild.stderr = new PassThrough();
      fakeChild.exitCode = null;
      fakeChild.signalCode = null;
      fakeChild.pid = 65432;
      fakeChild.kill = (signal?: NodeJS.Signals | number) => {
        const sigName: NodeJS.Signals =
          typeof signal === 'string' ? signal : 'SIGTERM';
        fakeChild.signalCode = sigName;
        setImmediate(() => {
          fakeChild.emit('exit', null, sigName);
        });
        return true;
      };

      const supervisor = new ManagedElloServerSupervisor({
        elloHome: '   ',
        homeDirectory: fakeUserHome,
        platform: 'darwin',
        arch: 'arm64',
        env: {
          ELLO_DATA_DIR: '',
          ELLO_HOME: isolatedHome,
          ELLO_SERVER_BIN: '/bundled/bin/ello-server',
        },
        fileExists: (p) => p === '/bundled/bin/ello-server',
        isPidAlive: (pid) => pid === 65432 && fakeChild.signalCode === null,
        resolveLoginEnv: () => Promise.resolve({ PATH: '/usr/bin' }),
        spawnProcess: ((
          _cmd: string,
          args: readonly string[],
          opts: { env?: NodeJS.ProcessEnv },
        ) => {
          spawnedArgs = args;
          spawnedEnv = opts.env;
          const readyIdx = args.indexOf('--ready-file');
          const readyFile = readyIdx >= 0 ? args[readyIdx + 1] : undefined;
          mkdirSync(path.join(isolatedHome, 'run'), { recursive: true });
          writeFileSync(
            path.join(isolatedHome, 'run', 'server.json'),
            JSON.stringify({ url: boundUrl, pid: 65432 }),
            'utf8',
          );
          if (readyFile) {
            writeFileSync(
              readyFile,
              JSON.stringify({ event: 'server_listening', url: boundUrl }),
              'utf8',
            );
          }
          return fakeChild;
        }) as unknown as typeof import('node:child_process').spawn,
      });

      const status = await supervisor.ensureStarted();
      expect(status.mode).toBe('managed');
      const canonicalIsolated = realpathSync.native(isolatedHome);
      expect(spawnedArgs[spawnedArgs.indexOf('--data-dir') + 1]).toBe(
        canonicalIsolated,
      );
      expect(spawnedEnv?.ELLO_HOME).toBe(canonicalIsolated);
      expect(spawnedEnv?.ELLO_DATA_DIR).toBe(canonicalIsolated);
      expect(existsSync(path.join(fakeUserHome, '.ello'))).toBe(false);

      await supervisor.stop();
    });

    it('registers managedChild immediately after spawn so before-quit/stop() before /healthz ready cleanly terminates the child', async () => {
      const elloHome = mkdtempSync(path.join(tmpdir(), 'ello-preready-'));
      tempDirs.push(elloHome);

      const receivedSignals: string[] = [];
      let notifySpawned: (() => void) | null = null;
      const spawnedPromise = new Promise<void>((resolve) => {
        notifySpawned = resolve;
      });

      const fakeChild = new EventEmitter() as ChildProcess & {
        exitCode: number | null;
        signalCode: NodeJS.Signals | null;
        pid: number;
      };
      fakeChild.stdout = new PassThrough();
      fakeChild.stderr = new PassThrough();
      fakeChild.exitCode = null;
      fakeChild.signalCode = null;
      fakeChild.pid = 99123;
      fakeChild.kill = (signal?: NodeJS.Signals | number) => {
        const sigName: NodeJS.Signals =
          typeof signal === 'string' ? signal : 'SIGTERM';
        receivedSignals.push(sigName);
        fakeChild.signalCode = sigName;
        setImmediate(() => {
          fakeChild.emit('exit', null, sigName);
        });
        return true;
      };

      const mock = createMockElectronRuntime();
      const appHandle = createElloDesktopApp({
        runtime: mock.runtime,
        platform: 'darwin',
        elloHome,
        appUrl: 'http://127.0.0.1:4198',
        enableSingleInstanceLock: false,
        enableTray: false,
        manageLocalServer: true,
        managedServerOptions: {
          arch: 'arm64',
          env: { ELLO_SERVER_BIN: '/bundled/bin/ello-server' },
          fileExists: (p) => p === '/bundled/bin/ello-server',
          resolveLoginEnv: () => Promise.resolve({ PATH: '/usr/bin' }),
          // 不写 readyFile，模拟子进程刚 spawn 完尚未到达 /healthz 就绪窗口期
          spawnProcess: (() => {
            setImmediate(() => {
              notifySpawned?.();
            });
            return fakeChild;
          }) as unknown as typeof import('node:child_process').spawn,
        },
      });

      const startPromise = appHandle.start();
      await spawnedPromise;

      // 在 /healthz 尚未就绪时已登记托管句柄，触发 before-quit 必须 preventDefault 并发送且仅发送一次 SIGTERM
      expect(appHandle.managedServer.hasOwnedProcess()).toBe(true);
      const quitDecision = mock.triggerBeforeQuit();
      expect(quitDecision.prevented).toBe(true);

      await startPromise;
      await appHandle.dispose();
      expect(receivedSignals).toEqual(['SIGTERM']);
      expect(appHandle.managedServer.hasOwnedProcess()).toBe(false);
      expect(appHandle.managedServer.getStatus()).toEqual({
        mode: 'skipped',
        reason: 'disposed',
      });
    });
  });
});
