import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

/**
 * 冒烟测试用的前端静态服务端口，缺省避开开发时常用的 5173。
 * 几份同时跑时用环境变量 `ELLO_SMOKE_APP_PORT` 换成各自的端口；
 * 假后端（`scripts/fake-backend.ts`）默认使用 `FAKE_BACKEND_PORT=0` 动态分配空闲端口以支持 Playwright 并发。
 */
function port(name: string, fallback: number): number {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return fallback;
  const value = Number(raw);
  if (!Number.isInteger(value) || value < 1024 || value > 65535)
    throw new Error(`${name} 要是 1024 到 65535 之间的端口，现在是 ${raw}`);
  return value;
}

export const APP_PORT = port('ELLO_SMOKE_APP_PORT', 4199);
export const SHELL_TOKEN = 'smoke-token';

const SCRIPT = resolve(
  dirname(fileURLToPath(import.meta.url)),
  '../scripts/fake-backend.ts',
);
const READY_LINE_RE = /^READY (http:\/\/127\.0\.0\.1:\d+)$/;
const DEFAULT_READY_TIMEOUT_MS = 15_000;

/** 一个 `scripts/fake-backend.ts` 子进程；`url` 为动态分配的监听地址，`stop()` 结束它并等它退出。 */
export interface FakeShell {
  readonly url: string;
  stop(): Promise<void>;
}

/** `startFakeShell` 的可选启动参数。 */
export interface StartFakeShellOptions {
  /** 等待子进程输出 `READY <url>` 的超时毫秒数，默认 15_000ms。 */
  readyTimeoutMs?: number;
  /** 仅用于单测覆盖子进程入口脚本，默认指向 `scripts/fake-backend.ts`。 */
  scriptPath?: string;
  /** 仅用于单测观察子进程 PID，便于校验异常退出/超时后零孤儿进程。 */
  onSpawn?: (pid: number | undefined) => void;
}

/**
 * 终止假后端子进程并等待退出，超时后升级为 `SIGKILL` 兜底，
 * 确保任意异常或清理路径下都不会遗留孤儿 `node` 进程。
 */
async function terminateChild(
  child: ChildProcess,
  graceMs = 5_000,
): Promise<void> {
  if (
    child.pid === undefined ||
    child.exitCode !== null ||
    child.signalCode !== null
  ) {
    return;
  }
  const exited = once(child, 'exit');
  try {
    child.kill('SIGTERM');
  } catch {
    return;
  }
  const killTimer = setTimeout(() => {
    if (child.exitCode === null && child.signalCode === null) {
      try {
        child.kill('SIGKILL');
      } catch {
        // 子进程已在定时触发前退出，忽略竞态错误。
      }
    }
  }, graceMs);
  killTimer.unref();
  try {
    await exited;
  } catch {
    // 清理阶段忽略子进程额外 error 事件，避免掩盖原始启动错误。
  } finally {
    clearTimeout(killTimer);
  }
}

export async function startFakeShell(
  env: Record<string, string> = {},
  options: StartFakeShellOptions = {},
): Promise<FakeShell> {
  const readyTimeoutMs = options.readyTimeoutMs ?? DEFAULT_READY_TIMEOUT_MS;
  const scriptPath = options.scriptPath ?? SCRIPT;
  const child: ChildProcess = spawn(process.execPath, [scriptPath], {
    env: {
      ...process.env,
      FAKE_BACKEND_PORT: '0',
      FAKE_BACKEND_TOKEN: SHELL_TOKEN,
      FAKE_BACKEND_STEP_MS: '20',
      FAKE_BACKEND_CHAR_MS: '2',
      ...env,
      FAKE_BACKEND_CORS_ORIGINS: `http://127.0.0.1:${APP_PORT},http://localhost:${APP_PORT}`,
    },
    // stderr 继承父进程避免管道写满阻塞；stdout 在解析 READY 后立即 resume() 排空。
    stdio: ['ignore', 'pipe', 'inherit'],
  });
  options.onSpawn?.(child.pid);

  let url: string;
  try {
    // 逐行解析 `READY http://127.0.0.1:<port>`，避免分包截断或硬编码端口冲突。
    url = await new Promise<string>((resolve, reject) => {
      let buffer = '';
      let settled = false;
      const cleanup = () => {
        clearTimeout(readyTimer);
        child.off('exit', onExit);
        child.off('error', onError);
        child.stdout?.off('data', onData);
      };
      const fail = (err: Error) => {
        if (settled) return;
        settled = true;
        cleanup();
        reject(err);
      };
      const onExit = (code: number | null, signal: NodeJS.Signals | null) => {
        fail(
          new Error(
            `模拟服务提前退出（code=${String(code)}, signal=${String(signal)}）`,
          ),
        );
      };
      const onError = (err: Error) => {
        fail(err);
      };
      const onData = (chunk: Buffer) => {
        buffer += chunk.toString('utf8');
        let newlineIdx = buffer.indexOf('\n');
        while (newlineIdx !== -1) {
          const line = buffer.slice(0, newlineIdx).trim();
          buffer = buffer.slice(newlineIdx + 1);
          const match = READY_LINE_RE.exec(line);
          if (match?.[1]) {
            if (settled) return;
            settled = true;
            cleanup();
            // 移除 data 监听后恢复流动模式，防止后续日志塞满 stdout 缓冲区阻塞子进程。
            child.stdout?.resume();
            resolve(match[1]);
            return;
          }
          newlineIdx = buffer.indexOf('\n');
        }
      };

      const readyTimer = setTimeout(() => {
        fail(
          new Error(
            `模拟服务启动超时（${readyTimeoutMs}ms 内未输出 READY 地址）`,
          ),
        );
      }, readyTimeoutMs);
      readyTimer.unref();

      child.once('exit', onExit);
      child.once('error', onError);
      child.stdout?.on('data', onData);
    });
  } catch (err) {
    // 任意启动失败路径下强制清理已派生的子进程，防止调用方 shell 为 null 导致孤儿进程残留。
    child.stdout?.destroy();
    await terminateChild(child, 2_000);
    throw err;
  }

  return {
    url,
    stop() {
      return terminateChild(child, 5_000);
    },
  };
}
