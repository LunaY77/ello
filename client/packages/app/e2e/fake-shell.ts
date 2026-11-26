import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { fileURLToPath } from 'node:url';

/**
 * 冒烟测试用的端口，缺省避开开发时常用的 5173 和 8765。
 * 几份同时跑时用环境变量 `ELLO_SMOKE_APP_PORT`、`ELLO_SMOKE_SHELL_PORT` 换成各自的端口。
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
export const SHELL_PORT = port('ELLO_SMOKE_SHELL_PORT', 8799);
export const SHELL_URL = `http://127.0.0.1:${SHELL_PORT}`;
export const SHELL_TOKEN = 'smoke-token';

const SCRIPT = fileURLToPath(
  new URL('../scripts/fake-backend.ts', import.meta.url),
);

/** 一个 `scripts/fake-backend.ts` 子进程；`stop()` 结束它并等它退出。 */
export interface FakeShell {
  stop(): Promise<void>;
}

export async function startFakeShell(
  env: Record<string, string> = {},
): Promise<FakeShell> {
  const child: ChildProcess = spawn(process.execPath, [SCRIPT], {
    env: {
      ...process.env,
      FAKE_BACKEND_PORT: String(SHELL_PORT),
      FAKE_BACKEND_TOKEN: SHELL_TOKEN,
      FAKE_BACKEND_STEP_MS: '300',
      ...env,
      FAKE_BACKEND_CORS_ORIGINS: `http://127.0.0.1:${APP_PORT},http://localhost:${APP_PORT}`,
    },
    stdio: ['ignore', 'pipe', 'inherit'],
  });
  // 等它打印监听地址。
  await new Promise<void>((resolve, reject) => {
    child.once('exit', (code) => {
      reject(new Error(`模拟服务退出了（${code}）`));
    });
    child.stdout?.on('data', (chunk: Buffer) => {
      if (chunk.toString().includes(SHELL_URL)) resolve();
    });
  });
  return {
    async stop() {
      if (child.exitCode !== null || child.signalCode !== null) return;
      const exited = once(child, 'exit');
      child.kill('SIGTERM');
      await exited;
    },
  };
}
