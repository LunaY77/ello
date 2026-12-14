import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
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

const SCRIPT = fileURLToPath(
  new URL('../scripts/fake-backend.ts', import.meta.url),
);
const READY_LINE_RE = /^READY (http:\/\/127\.0\.0\.1:\d+)$/;

/** 一个 `scripts/fake-backend.ts` 子进程；`url` 为动态分配的监听地址，`stop()` 结束它并等它退出。 */
export interface FakeShell {
  readonly url: string;
  stop(): Promise<void>;
}

export async function startFakeShell(
  env: Record<string, string> = {},
): Promise<FakeShell> {
  const child: ChildProcess = spawn(process.execPath, [SCRIPT], {
    env: {
      ...process.env,
      FAKE_BACKEND_PORT: '0',
      FAKE_BACKEND_TOKEN: SHELL_TOKEN,
      FAKE_BACKEND_STEP_MS: '20',
      FAKE_BACKEND_CHAR_MS: '2',
      ...env,
      FAKE_BACKEND_CORS_ORIGINS: `http://127.0.0.1:${APP_PORT},http://localhost:${APP_PORT}`,
    },
    stdio: ['ignore', 'pipe', 'inherit'],
  });

  // 逐行解析 `READY http://127.0.0.1:<port>`，避免分包截断或硬编码端口冲突。
  const url = await new Promise<string>((resolve, reject) => {
    let buffer = '';
    const cleanup = () => {
      child.off('exit', onExit);
      child.off('error', onError);
      child.stdout?.off('data', onData);
    };
    const onExit = (code: number | null, signal: NodeJS.Signals | null) => {
      cleanup();
      reject(
        new Error(
          `模拟服务提前退出（code=${String(code)}, signal=${String(signal)}）`,
        ),
      );
    };
    const onError = (err: Error) => {
      cleanup();
      reject(err);
    };
    const onData = (chunk: Buffer) => {
      buffer += chunk.toString('utf8');
      let newlineIdx = buffer.indexOf('\n');
      while (newlineIdx !== -1) {
        const line = buffer.slice(0, newlineIdx).trim();
        buffer = buffer.slice(newlineIdx + 1);
        const match = READY_LINE_RE.exec(line);
        if (match?.[1]) {
          cleanup();
          resolve(match[1]);
          return;
        }
        newlineIdx = buffer.indexOf('\n');
      }
    };

    child.once('exit', onExit);
    child.once('error', onError);
    child.stdout?.on('data', onData);
  });

  return {
    url,
    async stop() {
      if (child.exitCode !== null || child.signalCode !== null) return;
      const exited = once(child, 'exit');
      child.kill('SIGTERM');
      const killTimer = setTimeout(() => {
        if (child.exitCode === null && child.signalCode === null) {
          child.kill('SIGKILL');
        }
      }, 5_000);
      killTimer.unref();
      try {
        await exited;
      } finally {
        clearTimeout(killTimer);
      }
    },
  };
}
