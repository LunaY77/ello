import {
  execFileSync,
  spawn,
  spawnSync,
  type ChildProcess,
} from 'node:child_process';
import { once } from 'node:events';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { fileURLToPath } from 'node:url';

/**
 * 对着编译版 Go `ello-server` 的端到端测试用的端口，缺省避开 8765、冒烟测试的 4199/8799 和开发时的 5173。
 * 几个 worktree 同时跑时用环境变量 `ELLO_LIVE_APP_PORT`、`ELLO_LIVE_SHELL_PORT` 换成各自的端口。
 */
function port(name: string, fallback: number): number {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return fallback;
  const value = Number(raw);
  if (!Number.isInteger(value) || value < 1024 || value > 65535)
    throw new Error(`${name} 要是 1024 到 65535 之间的端口，现在是 ${raw}`);
  return value;
}

export const LIVE_APP_PORT = port('ELLO_LIVE_APP_PORT', 4198);
export const LIVE_SHELL_PORT = port('ELLO_LIVE_SHELL_PORT', 18798);
export const LIVE_SHELL_URL = `http://127.0.0.1:${LIVE_SHELL_PORT}`;
/** 模型 key 从这个环境变量读，不写进配置文件、不打印；支持通过 `ELLO_LIVE_API_KEY_ENV` 间接指定变量名。 */
export const KEY_ENV = 'ELLO_LIVE_API_KEY';

function resolveKeyEnv(): { envName: string; value: string } {
  const direct = process.env[KEY_ENV];
  if (direct) return { envName: KEY_ENV, value: direct };
  const indirectName = process.env.ELLO_LIVE_API_KEY_ENV?.trim();
  if (indirectName && process.env[indirectName]) {
    return { envName: indirectName, value: process.env[indirectName] };
  }
  return { envName: KEY_ENV, value: '' };
}

/** 事先放进工作区、让模型用工具读的文件和里面的暗号。 */
export const NOTE_FILE = 'note.txt';
export const NOTE_SECRET = '青柠-4721';

const SERVER_DIR = fileURLToPath(
  new URL('../../../../../server', import.meta.url),
);
const ARTIFACTS_ROOT = fileURLToPath(new URL('../.artifacts', import.meta.url));
const HOMES = join(ARTIFACTS_ROOT, 'live-home');
const BIN_DIR = join(ARTIFACTS_ROOT, 'go-server-bin');

/** 临时 `ELLO_HOME` 里跑着的 Go `ello-server`；`stop()` 结束它并删掉临时目录。 */
export interface LiveShell {
  /** 临时 `ELLO_HOME`。 */
  home: string;
  /** 服务进程的 `HOME`：同一次测试的临时目录，不是真实主目录。 */
  userHome: string;
  token: string;
  /** 带 Token 读服务的 HTTP API。 */
  get<T>(path: string): Promise<T>;
  /** 带 Token 向服务 POST（模拟你在 App 之外批复）。返回状态码和 JSON。 */
  post(path: string, body: unknown): Promise<{ status: number; json: unknown }>;
  /** 带 Token 写服务的 HTTP API；返回 JSON，204 返回 null。 */
  send<T>(method: 'PUT' | 'DELETE', path: string, body?: unknown): Promise<T>;
  /** 把一个定时器的下次触发时间改成现在，不用等待轮询周期。 */
  fireTimerNow(id: number): void;
  stop(): Promise<void>;
}

function resolveGoServerBinary(): string {
  const prebuilt =
    process.env.ELLO_SERVER_BIN?.trim() ||
    process.env.ELLO_GO_SERVER_BIN?.trim();
  if (prebuilt && existsSync(prebuilt)) {
    return prebuilt;
  }
  mkdirSync(BIN_DIR, { recursive: true });
  const ext = process.platform === 'win32' ? '.exe' : '';
  const outputPath = resolve(BIN_DIR, `ello-server${ext}`);
  if (existsSync(outputPath)) {
    return outputPath;
  }
  const built = spawnSync(
    'go',
    [
      'build',
      '-trimpath',
      '-ldflags=-s -w',
      '-o',
      outputPath,
      './cmd/ello-server',
    ],
    {
      cwd: SERVER_DIR,
      env: { ...process.env, CGO_ENABLED: '0' },
      encoding: 'utf8',
    },
  );
  if (built.status !== 0) {
    throw new Error(
      `Failed to build ello-server (${built.status ?? -1}): ${built.stderr || built.stdout}`,
    );
  }
  return outputPath;
}

export async function startLiveShell(
  _extraConfig: readonly string[] = [],
  _askTools?: readonly string[],
): Promise<LiveShell> {
  const { value: apiKey } = resolveKeyEnv();
  if (!apiKey)
    throw new Error(
      `需要环境变量 ${KEY_ENV} 或 ${KEY_ENV}_ENV（模型服务的 key）`,
    );
  const serverBin = resolveGoServerBinary();
  mkdirSync(HOMES, { recursive: true });
  const root = mkdtempSync(join(HOMES, 'run-'));
  const home = join(root, 'ello');
  const userHome = join(root, 'user');
  const workspaceDir = join(home, 'workspace');
  const readyFile = join(root, 'ready.json');
  mkdirSync(home, { recursive: true });
  mkdirSync(userHome, { recursive: true });
  mkdirSync(workspaceDir, { recursive: true });
  writeFileSync(join(workspaceDir, NOTE_FILE), `暗号是 ${NOTE_SECRET}\n`);

  const env = shellEnv(home, userHome);
  const child: ChildProcess = spawn(
    serverBin,
    [
      'serve',
      '--addr',
      `127.0.0.1:${LIVE_SHELL_PORT}`,
      '--internal-addr',
      '127.0.0.1:0',
      '--data-dir',
      home,
      '--ready-file',
      readyFile,
    ],
    {
      cwd: workspaceDir,
      env,
      stdio: ['ignore', 'ignore', 'pipe'],
    },
  );
  const pid = child.pid;
  if (pid === undefined) {
    throw new Error('ello-server failed to spawn');
  }
  let stderr = '';
  child.stderr?.on('data', (chunk: Buffer) => {
    stderr = (stderr + chunk.toString()).slice(-4000);
  });
  const exited = once(child, 'exit');

  const stop = async () => {
    if (child.exitCode === null && child.signalCode === null) {
      try {
        child.kill('SIGTERM');
      } catch {
        // 已经退出。
      }
      const killTimer = setTimeout(() => {
        if (child.exitCode === null && child.signalCode === null) {
          try {
            child.kill('SIGKILL');
          } catch {
            // 已经退出。
          }
        }
      }, 8_000);
      killTimer.unref();
      try {
        await exited;
      } finally {
        clearTimeout(killTimer);
      }
    }
    if (!process.env.ELLO_LIVE_KEEP)
      rmSync(root, { recursive: true, force: true });
  };

  // 等 ready-file、token 文件出现且健康检查通过。
  const deadline = Date.now() + 60_000;
  let token = '';
  for (;;) {
    if (child.exitCode !== null) {
      await stop();
      throw new Error(`ello-server 退出了：\n${mask(stderr)}`);
    }
    try {
      if (existsSync(readyFile) && existsSync(join(home, 'api.token'))) {
        token = readFileSync(join(home, 'api.token'), 'utf8').trim();
        const response = await fetch(`${LIVE_SHELL_URL}/v1/health`, {
          headers: { Authorization: `Bearer ${token}` },
        });
        if (response.ok) break;
      }
    } catch {
      // 还没起来。
    }
    if (Date.now() > deadline) {
      await stop();
      throw new Error(`ello-server 没有起来：\n${mask(stderr)}`);
    }
    await new Promise((resolveWait) => setTimeout(resolveWait, 200));
  }

  return {
    home,
    userHome,
    token,
    async get<T>(path: string): Promise<T> {
      const response = await fetch(`${LIVE_SHELL_URL}/v1${path}`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      if (!response.ok) throw new Error(`GET ${path}: HTTP ${response.status}`);
      return (await response.json()) as T;
    },
    async post(path: string, body: unknown) {
      const response = await fetch(`${LIVE_SHELL_URL}/v1${path}`, {
        method: 'POST',
        headers: {
          Authorization: `Bearer ${token}`,
          'Content-Type': 'application/json',
        },
        body: JSON.stringify(body),
      });
      return { status: response.status, json: await response.json() };
    },
    async send<T>(method: 'PUT' | 'DELETE', path: string, body?: unknown) {
      const response = await fetch(`${LIVE_SHELL_URL}/v1${path}`, {
        method,
        headers: {
          Authorization: `Bearer ${token}`,
          'Content-Type': 'application/json',
        },
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      if (!response.ok)
        throw new Error(`${method} ${path}: HTTP ${response.status}`);
      return (response.status === 204 ? null : await response.json()) as T;
    },
    fireTimerNow(id: number) {
      const db = new DatabaseSync(join(home, 'ello.db'));
      try {
        db.prepare(
          "UPDATE workflows SET next_run_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=?",
        ).run(id);
      } finally {
        db.close();
      }
    },
    stop,
  };
}

/** 服务的报错里万一带了 key，遮掉。 */
function mask(text: string): string {
  const { value: key } = resolveKeyEnv();
  const masked = text.replace(/sk-[A-Za-z0-9_-]+/g, 'sk-***');
  return key ? masked.split(key).join('***') : masked;
}

/**
 * 服务进程的环境变量：`ELLO_HOME`、`HOME` 与 `USERPROFILE` 都指向临时目录。
 */
export function shellEnv(
  home: string,
  userHome: string,
  base: NodeJS.ProcessEnv = process.env,
): NodeJS.ProcessEnv {
  const { value: apiKey } = resolveKeyEnv();
  const baseUrl = base.ELLO_LIVE_BASE_URL ?? 'http://127.0.0.1:3425/v1';
  const model = base.ELLO_LIVE_MODEL ?? 'kimi-code-cn/k3.1-pro[1m]';
  const env: NodeJS.ProcessEnv = {
    ...base,
    ELLO_HOME: home,
    HOME: userHome,
    USERPROFILE: userHome,
    ELLO_CORS_ORIGINS: `http://127.0.0.1:${LIVE_APP_PORT},http://localhost:${LIVE_APP_PORT}`,
    OPENAI_API_KEY: apiKey,
    OPENAI_BASE_URL: baseUrl,
    ELLO_OPENAI_MODEL: model,
  };
  delete env.ELLO_API_TOKEN;
  return env;
}

/**
 * 读进程组里每个进程实际拿到的 `HOME`（POSIX 诊断辅助）。
 */
export function shellHomes(pgid: number): string[] {
  let pids: string[];
  try {
    pids = execFileSync('pgrep', ['-g', String(pgid)], { encoding: 'utf8' })
      .split('\n')
      .filter(Boolean);
  } catch {
    return [];
  }
  const out = execFileSync('ps', ['eww', '-p', pids.join(',')], {
    encoding: 'utf8',
  });
  const homes: string[] = [];
  for (const line of out.split('\n')) {
    const match = / HOME=(\S+)/.exec(line);
    if (match?.[1]) homes.push(match[1]);
  }
  return homes;
}

/** 服务进程里的 `HOME` 必须是这次测试的临时目录，不能是真实主目录。 */
export function assertIsolatedHome(homes: readonly string[], userHome: string) {
  if (homes.length === 0)
    throw new Error('读不到服务进程的 HOME，无法确认主目录已隔离');
  for (const value of homes) {
    if (value !== userHome || value === homedir())
      throw new Error(
        `服务进程的 HOME 是 ${value}，应该是临时目录 ${userHome}，不能是真实主目录`,
      );
  }
}

const ENV_ALLOW = [
  'PATH',
  'HOME',
  'LANG',
  'LC_ALL',
  'TZ',
  'TERM',
  'USER',
  'SHELL',
  'TMPDIR',
] as const;

export function claudeUnavailableReason(userHome: string): string | null {
  const env: NodeJS.ProcessEnv = {};
  for (const name of ENV_ALLOW) {
    const value = process.env[name];
    if (value !== undefined) env[name] = value;
  }
  env.HOME = userHome;
  const result = spawnSync('claude', ['auth', 'status'], {
    env,
    encoding: 'utf8',
    timeout: 30_000,
  });
  if (result.error)
    return `服务的 PATH 里没有可用的 claude（${result.error.message}）`;
  try {
    const status = JSON.parse(result.stdout) as { loggedIn?: boolean };
    if (status.loggedIn === true) return null;
  } catch {
    return `claude auth status 的输出无法解析（退出码 ${result.status}）`;
  }
  return '服务的 HOME 是临时目录，claude 在那里没有登录';
}
