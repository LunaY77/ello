import { spawn, type ChildProcess } from 'node:child_process';
import {
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
} from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import path from 'node:path';

import type { DesktopLogLevel } from '@ello/desktop-contract';

import {
  buildBundledServerEnv,
  captureLoginShellEnv,
  resolveRuntimeBinary,
} from './runtime-binaries.js';
import {
  DEFAULT_LOCAL_API_PORT,
  parseServerDiscoveryJson,
  readLocalServerDiscovery,
} from './token-store.js';

function resolveNativeRealpath(rawPath: string): string {
  const nativeFn =
    typeof realpathSync.native === 'function'
      ? realpathSync.native
      : realpathSync;
  return nativeFn(rawPath);
}

const DEFAULT_LISTEN_ADDR = `127.0.0.1:${DEFAULT_LOCAL_API_PORT}`;
const DEFAULT_INTERNAL_ADDR = '127.0.0.1:0';
const DEFAULT_HEALTH_TIMEOUT_MS = 1_500;
const DEFAULT_READY_TIMEOUT_MS = 15_000;
// 必须大于 ello-server Hertz 优雅停机排空窗口（5s），确保 SQLite WAL checkpoint 与 run/server.json 清理完整执行。
const DEFAULT_SHUTDOWN_TIMEOUT_MS = 6_500;
const MAX_STDERR_LINES = 16;

export type ManagedServerStatus =
  | {
      readonly mode: 'external';
      readonly url: string;
      readonly port: number;
      readonly pid: number;
    }
  | {
      readonly mode: 'managed';
      readonly url: string;
      readonly port: number;
      readonly pid: number;
      readonly binaryPath: string;
    }
  | {
      readonly mode: 'skipped';
      readonly reason:
        | 'not_started'
        | 'disabled_by_env'
        | 'remote_mode'
        | 'binary_not_found'
        | 'startup_failed'
        | 'disposed';
      readonly error?: string;
    };

export interface ManagedElloServerOptions {
  elloHome?: string;
  homeDirectory?: string;
  listenAddr?: string;
  internalAddr?: string;
  platform?: NodeJS.Platform;
  arch?: string;
  env?: NodeJS.ProcessEnv;
  resourcesPath?: string;
  packageRoot?: string;
  repoRoot?: string;
  readyTimeoutMs?: number;
  healthTimeoutMs?: number;
  shutdownTimeoutMs?: number;
  fetchImpl?: typeof fetch;
  isPidAlive?: (pid: number) => boolean;
  spawnProcess?: typeof spawn;
  resolveLoginEnv?: () => Promise<NodeJS.ProcessEnv>;
  fileExists?: (candidatePath: string) => boolean;
  onLog?: (
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ) => void;
}

function isLoopbackHost(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase();
  if (lower === 'localhost' || lower === '::1' || lower === '[::1]') {
    return true;
  }
  const parts = lower.split('.');
  if (parts.length !== 4) return false;
  for (const part of parts) {
    if (!/^(?:0|[1-9]\d{0,2})$/.test(part)) return false;
    const val = Number(part);
    if (val < 0 || val > 255) return false;
  }
  return Number(parts[0]) === 127;
}

/** 判断环境变量是否显式禁用了 Electron 托管拉起本机 `ello-server`。 */
export function isManagedServerDisabledByEnv(
  env: NodeJS.ProcessEnv = process.env,
): boolean {
  return (
    env.ELLO_DESKTOP_DISABLE_MANAGED_SERVER?.trim() === '1' ||
    env.ELLO_DESKTOP_MANAGED_SERVER?.trim() === '0'
  );
}

/** 判断当前启动环境是否显式指定了远端（非回环）控制面模式。 */
export function isRemoteControlPlaneConfigured(
  env: NodeJS.ProcessEnv = process.env,
): boolean {
  if (env.ELLO_DESKTOP_CONNECTION_MODE?.trim().toLowerCase() === 'remote') {
    return true;
  }
  const explicitUrl = env.ELLO_URL?.trim() || env.ELLO_BASE_URL?.trim();
  if (!explicitUrl) {
    return false;
  }
  try {
    const parsed = new URL(explicitUrl);
    return !isLoopbackHost(parsed.hostname);
  } catch {
    return false;
  }
}

/**
 * 探测本机 `ello-server` 的无鉴权 `/healthz` 端点是否可达（严格限定回环地址）。
 */
export async function probeLocalServerHealth(
  baseUrl: string,
  options?: { fetchImpl?: typeof fetch; timeoutMs?: number },
): Promise<boolean> {
  let parsed: URL;
  try {
    parsed = new URL(baseUrl.trim());
  } catch {
    return false;
  }
  if (
    (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') ||
    !isLoopbackHost(parsed.hostname)
  ) {
    return false;
  }

  const fetchFn = options?.fetchImpl ?? globalThis.fetch;
  const timeoutMs = Math.max(
    100,
    options?.timeoutMs ?? DEFAULT_HEALTH_TIMEOUT_MS,
  );
  const controller = new AbortController();
  const timer = setTimeout(() => {
    controller.abort();
  }, timeoutMs);

  try {
    const response = await fetchFn(`${parsed.origin}/healthz`, {
      method: 'GET',
      signal: controller.signal,
    });
    return response.status >= 200 && response.status < 300;
  } catch {
    return false;
  } finally {
    clearTimeout(timer);
  }
}

interface ReadyEventPayload {
  event?: unknown;
  url?: unknown;
  addr?: unknown;
}

function tryReadReadyUrl(readyFile: string): string | null {
  if (!existsSync(readyFile)) return null;
  try {
    const raw = readFileSync(readyFile, 'utf8').trim();
    if (!raw) return null;
    const parsed = JSON.parse(raw) as ReadyEventPayload;
    if (
      parsed.event === 'server_listening' &&
      typeof parsed.url === 'string' &&
      parsed.url.trim()
    ) {
      return parsed.url.trim();
    }
  } catch {
    // ready-file 尚未原子写完或不可读时继续轮询。
  }
  return null;
}

/**
 * Electron 主进程内置 `ello-server` 发现与托管守护控制器：
 * 1. 启动优先读取 `$ELLO_HOME/run/server.json`，核验 PID 存活且 `/healthz` 可达，若已在运行则以 `external` 模式直连；
 * 2. 若未运行且处于默认本机模式，继承登录 Shell `PATH` 拉起随包 `ello-server serve` 并等待就绪；
 * 3. 应用退出时仅对自身拉起的托管子进程发送优雅停机信号，绝不误杀外部已运行的守护进程。
 */
export class ManagedElloServerSupervisor {
  private readonly options: ManagedElloServerOptions;
  private readonly terminatingChildren = new WeakMap<
    ChildProcess,
    Promise<void>
  >();
  private managedChild: ChildProcess | null = null;
  private startupPromise: Promise<ManagedServerStatus> | null = null;
  private stopped = false;
  private status: ManagedServerStatus = {
    mode: 'skipped',
    reason: 'not_started',
  };

  constructor(options: ManagedElloServerOptions = {}) {
    this.options = options;
  }

  /** 返回当前本机服务发现或托管状态快照。 */
  getStatus(): ManagedServerStatus {
    return this.status;
  }

  /** 当前是否持有由本实例亲自拉起且仍在运行的托管 `ello-server` 子进程（含 `/healthz` 就绪前窗口期）。 */
  hasOwnedProcess(): boolean {
    return (
      this.managedChild !== null &&
      this.managedChild.exitCode === null &&
      this.managedChild.signalCode === null
    );
  }

  private isStopped(): boolean {
    return this.stopped;
  }

  /** 确保本机 `ello-server` 可用（若已持有存活托管子进程则幂等返回，否则优先复用外部守护进程、缺失时托管拉起）。 */
  ensureStarted(): Promise<ManagedServerStatus> {
    if (this.stopped) {
      this.status = { mode: 'skipped', reason: 'disposed' };
      return Promise.resolve(this.status);
    }
    if (this.hasOwnedProcess() && this.status.mode === 'managed') {
      return Promise.resolve(this.status);
    }
    if (!this.startupPromise) {
      this.startupPromise = this.runEnsureStarted().finally(() => {
        this.startupPromise = null;
      });
    }
    return this.startupPromise;
  }

  /**
   * 停止由当前实例托管拉起的 `ello-server` 子进程（含刚 `spawn` 尚未通过 `/healthz` 的启动期子进程）。
   * 若当前附着的是外部已运行守护进程（`mode === 'external'`），仅断开引用，绝不向外部 PID 发信号。
   */
  async stop(): Promise<void> {
    this.stopped = true;
    const inFlightChild = this.managedChild;
    if (inFlightChild) {
      this.managedChild = null;
      await this.terminateOwnedChild(inFlightChild);
    }
    if (this.startupPromise) {
      try {
        await this.startupPromise;
      } catch {
        // ignore startup failure during shutdown
      }
    }

    const child = this.managedChild;
    this.managedChild = null;
    if (!child) {
      return;
    }
    await this.terminateOwnedChild(child);
  }

  private log(
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ): void {
    if (this.options.onLog) {
      this.options.onLog(level, message, context);
      return;
    }
    const logFn =
      level === 'error'
        ? console.error
        : level === 'warn'
          ? console.warn
          : console.info;
    if (context && Object.keys(context).length > 0) {
      logFn(`[ello-desktop:server] ${message}`, context);
    } else {
      logFn(`[ello-desktop:server] ${message}`);
    }
  }

  private async tryAttachExternalServer(
    elloHome: string | undefined,
    homeDirectory: string,
  ): Promise<Extract<ManagedServerStatus, { mode: 'external' }> | null> {
    const discovered = readLocalServerDiscovery({
      elloHome,
      homeDirectory,
      isPidAlive: this.options.isPidAlive,
    });
    if (!discovered) {
      return null;
    }
    const healthy = await probeLocalServerHealth(discovered.url, {
      fetchImpl: this.options.fetchImpl,
      timeoutMs: this.options.healthTimeoutMs,
    });
    if (!healthy) {
      return null;
    }
    return {
      mode: 'external',
      url: discovered.url,
      port: discovered.port,
      pid: discovered.pid,
    };
  }

  private async runEnsureStarted(): Promise<ManagedServerStatus> {
    const env = this.options.env ?? process.env;
    if (isManagedServerDisabledByEnv(env)) {
      this.status = { mode: 'skipped', reason: 'disabled_by_env' };
      return this.status;
    }
    if (isRemoteControlPlaneConfigured(env)) {
      this.status = { mode: 'skipped', reason: 'remote_mode' };
      return this.status;
    }

    const homeDirectory = this.options.homeDirectory ?? homedir();
    const elloHomeInput =
      this.options.elloHome?.trim() ||
      env.ELLO_DATA_DIR?.trim() ||
      env.ELLO_HOME?.trim() ||
      undefined;
    const resolvedElloHome =
      elloHomeInput ??
      (homeDirectory.trim() ? path.join(homeDirectory, '.ello') : null);

    // 1. 优先复用 $ELLO_HOME/run/server.json 中存活且 /healthz 可达的本机服务
    const existing = await this.tryAttachExternalServer(
      resolvedElloHome ?? undefined,
      homeDirectory,
    );
    if (existing) {
      this.status = existing;
      this.log('info', 'Attached to running local ello-server', {
        url: existing.url,
        pid: String(existing.pid),
      });
      return this.status;
    }

    // 2. 定位随包或开发构建的 ello-server 二进制
    const platform = this.options.platform ?? process.platform;
    const arch = this.options.arch ?? process.arch;
    const serverBin = resolveRuntimeBinary('ello-server', {
      platform,
      arch,
      env,
      resourcesPath: this.options.resourcesPath,
      packageRoot: this.options.packageRoot,
      repoRoot: this.options.repoRoot,
      fileExists: this.options.fileExists,
    });
    if (!serverBin) {
      this.log(
        'warn',
        'Bundled ello-server binary not found; falling back to connection screen',
      );
      this.status = { mode: 'skipped', reason: 'binary_not_found' };
      return this.status;
    }

    if (!resolvedElloHome) {
      this.status = {
        mode: 'skipped',
        reason: 'startup_failed',
        error: 'Unable to resolve ELLO_HOME directory',
      };
      return this.status;
    }

    let canonicalElloHome: string;
    try {
      if (existsSync(resolvedElloHome)) {
        const stat = lstatSync(resolvedElloHome);
        if (stat.isSymbolicLink() || !stat.isDirectory()) {
          throw new Error(
            `Refusing unsafe ELLO_HOME path: "${resolvedElloHome}"`,
          );
        }
      } else {
        mkdirSync(resolvedElloHome, { recursive: true, mode: 0o700 });
      }
      try {
        canonicalElloHome = resolveNativeRealpath(resolvedElloHome);
      } catch {
        canonicalElloHome = resolvedElloHome;
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      this.log('error', 'Failed to prepare ELLO_HOME for managed server', {
        error: msg,
      });
      this.status = { mode: 'skipped', reason: 'startup_failed', error: msg };
      return this.status;
    }

    // 3. 继承登录 Shell PATH（发现 claude / codex / agy / gh）并注入随包 ello CLI 路径
    const resolveLoginEnv =
      this.options.resolveLoginEnv ??
      (() => captureLoginShellEnv({ platform, env }));
    const loginEnv = await resolveLoginEnv();
    if (this.isStopped()) {
      this.status = { mode: 'skipped', reason: 'disposed' };
      return this.status;
    }

    const serverEnv = buildBundledServerEnv({
      platform,
      arch,
      env: loginEnv,
      resourcesPath: this.options.resourcesPath,
      packageRoot: this.options.packageRoot,
      repoRoot: this.options.repoRoot,
      serverBinPath: serverBin,
      fileExists: this.options.fileExists,
      overrides: {
        ELLO_HOME: canonicalElloHome,
        ELLO_DATA_DIR: canonicalElloHome,
      },
    });

    const listenAddr =
      this.options.listenAddr?.trim() ||
      env.ELLO_SERVER_ADDR?.trim() ||
      DEFAULT_LISTEN_ADDR;
    const internalAddr =
      this.options.internalAddr?.trim() ||
      env.ELLO_INTERNAL_ADDR?.trim() ||
      DEFAULT_INTERNAL_ADDR;

    if (this.isStopped()) {
      this.status = { mode: 'skipped', reason: 'disposed' };
      return this.status;
    }

    const readyDir = mkdtempSync(path.join(tmpdir(), 'ello-desktop-ready-'));
    const readyFile = path.join(readyDir, 'ready.json');
    const spawnFn = this.options.spawnProcess ?? spawn;
    const stderrLines: string[] = [];
    let stderrRemainder = '';

    const pushStderrChunk = (chunk: Buffer | string) => {
      stderrRemainder +=
        typeof chunk === 'string' ? chunk : chunk.toString('utf8');
      const parts = stderrRemainder.split(/\r?\n/);
      stderrRemainder = parts.pop() ?? '';
      for (const line of parts) {
        const trimmed = line.trim();
        if (!trimmed) continue;
        stderrLines.push(trimmed);
        if (stderrLines.length > MAX_STDERR_LINES) {
          stderrLines.shift();
        }
      }
    };

    let child: ChildProcess;
    try {
      child = spawnFn(
        serverBin,
        [
          'serve',
          '--addr',
          listenAddr,
          '--internal-addr',
          internalAddr,
          '--data-dir',
          canonicalElloHome,
          '--ready-file',
          readyFile,
        ],
        {
          cwd: canonicalElloHome,
          env: serverEnv,
          stdio: ['ignore', 'pipe', 'pipe'],
          windowsHide: true,
        },
      );
    } catch (err) {
      rmSync(readyDir, { recursive: true, force: true });
      const msg = err instanceof Error ? err.message : String(err);
      this.log('error', 'Failed to spawn managed ello-server', { error: msg });
      this.status = { mode: 'skipped', reason: 'startup_failed', error: msg };
      return this.status;
    }

    // spawn 成功后立即登记托管句柄，确保在 /healthz 就绪前触发 before-quit / stop() 也能精准回收子进程。
    this.managedChild = child;
    child.once('exit', () => {
      if (this.managedChild === child) {
        this.managedChild = null;
      }
    });

    // 持续排空 stdout/stderr，避免长跑守护进程因 64KB 管道缓冲满而阻塞挂起
    child.stdout?.on('data', () => undefined);
    child.stdout?.on('error', () => undefined);
    child.stderr?.on('data', pushStderrChunk);
    child.stderr?.on('error', () => undefined);

    let spawnError: Error | null = null;
    const readSpawnError = (): Error | null => spawnError;
    child.once('error', (err) => {
      spawnError = err instanceof Error ? err : new Error(String(err));
    });

    const readyTimeoutMs = Math.max(
      200,
      this.options.readyTimeoutMs ?? DEFAULT_READY_TIMEOUT_MS,
    );
    const deadline = Date.now() + readyTimeoutMs;

    try {
      while (Date.now() < deadline) {
        if (this.isStopped()) {
          if (this.managedChild === child) {
            this.managedChild = null;
          }
          await this.terminateOwnedChild(child);
          this.status = { mode: 'skipped', reason: 'disposed' };
          return this.status;
        }
        const fatalSpawnErr = readSpawnError();
        if (fatalSpawnErr !== null) {
          throw fatalSpawnErr;
        }
        if (child.exitCode !== null || child.signalCode !== null) {
          throw new Error(
            `ello-server exited before ready (code=${String(child.exitCode)}, signal=${String(child.signalCode)})`,
          );
        }

        const readyUrl = tryReadReadyUrl(readyFile);
        if (readyUrl) {
          const discovered =
            readLocalServerDiscovery({
              elloHome: canonicalElloHome,
              homeDirectory,
              isPidAlive: this.options.isPidAlive,
            }) ??
            parseServerDiscoveryJson(
              JSON.stringify({ url: readyUrl, pid: child.pid ?? 0 }),
            );
          const candidateUrl = discovered?.url ?? readyUrl;
          const healthy = await probeLocalServerHealth(candidateUrl, {
            fetchImpl: this.options.fetchImpl,
            timeoutMs: this.options.healthTimeoutMs,
          });
          if (healthy && typeof child.pid === 'number' && child.pid > 0) {
            const parsedUrl = new URL(candidateUrl);
            const port =
              discovered?.port ??
              (parsedUrl.port
                ? Number.parseInt(parsedUrl.port, 10)
                : DEFAULT_LOCAL_API_PORT);
            if (this.isStopped()) {
              if (this.managedChild === child) {
                this.managedChild = null;
              }
              await this.terminateOwnedChild(child);
              this.status = { mode: 'skipped', reason: 'disposed' };
              return this.status;
            }
            this.status = {
              mode: 'managed',
              url: parsedUrl.origin,
              port,
              pid: child.pid,
              binaryPath: serverBin,
            };
            this.log('info', 'Started managed local ello-server', {
              url: parsedUrl.origin,
              pid: String(child.pid),
              binaryPath: serverBin,
            });
            return this.status;
          }
        }

        await new Promise((resolve) => setTimeout(resolve, 50));
      }
      throw new Error(
        `Timed out after ${String(readyTimeoutMs)}ms waiting for managed ello-server readiness`,
      );
    } catch (err) {
      if (this.managedChild === child) {
        this.managedChild = null;
      }
      await this.terminateOwnedChild(child);

      if (this.isStopped()) {
        this.status = { mode: 'skipped', reason: 'disposed' };
        return this.status;
      }

      // 若并发存在另一实例率先抢占了端口并发布了有效 run/server.json，无缝复用外部实例
      const concurrent = await this.tryAttachExternalServer(
        canonicalElloHome,
        homeDirectory,
      );
      if (concurrent) {
        this.status = concurrent;
        this.log('info', 'Attached to concurrently started local ello-server', {
          url: concurrent.url,
          pid: String(concurrent.pid),
        });
        return this.status;
      }

      if (stderrRemainder.trim()) {
        stderrLines.push(stderrRemainder.trim());
      }
      const baseMsg = err instanceof Error ? err.message : String(err);
      const detail =
        stderrLines.length > 0
          ? `${baseMsg} | stderr: ${stderrLines.slice(-4).join(' ; ')}`
          : baseMsg;
      this.log('error', 'Managed ello-server startup failed', {
        error: detail,
      });
      this.status = {
        mode: 'skipped',
        reason: 'startup_failed',
        error: detail,
      };
      return this.status;
    } finally {
      rmSync(readyDir, { recursive: true, force: true });
    }
  }

  private terminateOwnedChild(child: ChildProcess): Promise<void> {
    if (
      child.exitCode !== null ||
      child.signalCode !== null ||
      typeof child.pid !== 'number' ||
      child.pid <= 0
    ) {
      return Promise.resolve();
    }
    const existing = this.terminatingChildren.get(child);
    if (existing) {
      return existing;
    }
    const promise = this.runTerminateOwnedChild(child).finally(() => {
      this.terminatingChildren.delete(child);
    });
    this.terminatingChildren.set(child, promise);
    return promise;
  }

  private async runTerminateOwnedChild(child: ChildProcess): Promise<void> {
    const shutdownTimeoutMs = Math.max(
      100,
      this.options.shutdownTimeoutMs ?? DEFAULT_SHUTDOWN_TIMEOUT_MS,
    );

    await new Promise<void>((resolve) => {
      let settled = false;
      const finish = () => {
        if (settled) return;
        settled = true;
        clearTimeout(killTimer);
        resolve();
      };

      child.once('exit', finish);

      const killTimer = setTimeout(() => {
        try {
          child.kill('SIGKILL');
        } catch {
          // ignore if already exited
        }
        setTimeout(finish, 250);
      }, shutdownTimeoutMs);

      try {
        child.kill('SIGTERM');
      } catch {
        finish();
      }
    });
  }
}
