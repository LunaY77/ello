import {
  execFileSync,
  spawn,
  spawnSync,
  type ChildProcess,
} from 'node:child_process';
import { once } from 'node:events';
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { fileURLToPath } from 'node:url';

/**
 * 对着真外壳的端到端测试用的端口，缺省避开 8765、冒烟测试的 4199/8799 和开发时的 5173。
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

const PYTHON = fileURLToPath(new URL('../../../../../python', import.meta.url));
const HOMES = fileURLToPath(
  new URL('../.artifacts/live-home', import.meta.url),
);

/** 临时 `ELLO_HOME` 里跑着的 `ello serve`；`stop()` 结束它并删掉临时目录。 */
export interface LiveShell {
  /** 临时 `ELLO_HOME`。 */
  home: string;
  /** 外壳进程的 `HOME`：同一次测试的临时目录，不是真实主目录。 */
  userHome: string;
  token: string;
  /** 带 token 读外壳的 HTTP API。 */
  get<T>(path: string): Promise<T>;
  /** 带 token 写外壳的 HTTP API（模拟 App 之外有人改了东西，相当于 `curl -X PUT`）；返回 JSON，204 返回 null。 */
  /** 带 token 向外壳 POST（模拟主人在 App 之外回答）。返回状态码和 JSON。 */
  post(path: string, body: unknown): Promise<{ status: number; json: unknown }>;
  send<T>(method: 'PUT' | 'DELETE', path: string, body?: unknown): Promise<T>;
  /** 把一个定时器的下次触发时间改成现在，不用等（与 Python 的真实模型测试同一做法）。 */
  fireTimerNow(id: number): void;
  stop(): Promise<void>;
}

/**
 * `extra` 接在配置末尾（各用例需要的额外设置，例如委派的并发数）。`askTools` 是要先问主人的工具；
 * `[permissions]` 表只能写一次，所以单独给。
 */
function config(
  extra: readonly string[] = [],
  askTools: readonly string[] = ['edit'],
): string {
  const baseUrl = process.env.ELLO_LIVE_BASE_URL ?? 'http://127.0.0.1:3425/v1';
  const model =
    process.env.ELLO_LIVE_MODEL ?? 'fastai-deepseek/deepseek-v4.1-flash';
  const { envName } = resolveKeyEnv();
  return [
    '[models.roles]',
    'primary = "live"',
    '[models.profiles.live]',
    `api_model = ${JSON.stringify(model)}`,
    `base_url = ${JSON.stringify(baseUrl)}`,
    `api_key_env = ${JSON.stringify(envName)}`,
    'context_window = 1000000',
    '[worker]',
    // 运行中发的消息马上并入，不等合并窗口。
    'merge_window_seconds = 0',
    // 定时器每 0.2 秒检查一次到期，改了触发时间后很快就触发。
    '[timers]',
    'poll_seconds = 0.2',
    // 审批用例：touch 开头的命令和 edit 工具要先问主人。
    '[permissions]',
    'ask_bash = ["touch *"]',
    `ask_tools = ${JSON.stringify(askTools)}`,
    '[api]',
    `port = ${LIVE_SHELL_PORT}`,
    `cors_origins = ["http://127.0.0.1:${LIVE_APP_PORT}"]`,
    ...extra,
    '',
  ].join('\n');
}

export async function startLiveShell(
  extraConfig: readonly string[] = [],
  askTools?: readonly string[],
): Promise<LiveShell> {
  const { value: apiKey } = resolveKeyEnv();
  if (!apiKey)
    throw new Error(
      `需要环境变量 ${KEY_ENV} 或 ${KEY_ENV}_ENV（模型服务的 key）`,
    );
  mkdirSync(HOMES, { recursive: true });
  // 一次测试一个父目录：里面 `ello/` 是 `ELLO_HOME`，`user/` 是外壳进程的 `HOME`，同时创建、同时删除。
  // `bash` 不受工作区边界限制，只换 `ELLO_HOME` 挡不住模型去列真实的 `~`。
  const root = mkdtempSync(join(HOMES, 'run-'));
  const home = join(root, 'ello');
  const userHome = join(root, 'user');
  mkdirSync(home);
  mkdirSync(userHome);
  writeFileSync(join(home, 'config.toml'), config(extraConfig, askTools), {
    mode: 0o600,
  });
  mkdirSync(join(home, 'workspace'), { recursive: true });
  writeFileSync(join(home, 'workspace', NOTE_FILE), `暗号是 ${NOTE_SECRET}\n`);

  const env = shellEnv(home, userHome);
  // 单独的进程组：`uv run` 下面还有 Python 子进程，停的时候一起停。
  const child: ChildProcess = spawn('uv', ['run', 'ello', 'serve'], {
    cwd: PYTHON,
    env,
    detached: true,
    stdio: ['ignore', 'ignore', 'pipe'],
  });
  const pid = child.pid;
  if (pid === undefined) {
    throw new Error('ello serve failed to spawn');
  }
  let stderr = '';
  child.stderr?.on('data', (chunk: Buffer) => {
    stderr = (stderr + chunk.toString()).slice(-4000);
  });
  const exited = once(child, 'exit');

  /** 进程组里还有没有活着的进程（`kill(-pgid, 0)` 成功就是还有）。 */
  const groupAlive = () => {
    try {
      process.kill(-pid, 0);
      return true;
    } catch {
      return false;
    }
  };
  const groupGone = async (timeoutMs: number) => {
    const until = Date.now() + timeoutMs;
    while (groupAlive()) {
      if (Date.now() > until) return false;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    return true;
  };

  const stop = async () => {
    // 先 TERM 整个进程组；`uv` 退出不代表它下面的 Python 进程也退出了，所以要等整组都没了，
    // 10 秒内没有就 KILL，再确认一次。仍有残留时抛错，不留下后台进程。
    if (groupAlive()) {
      try {
        process.kill(-pid, 'SIGTERM');
      } catch {
        // 已经退出。
      }
      if (!(await groupGone(10_000))) {
        try {
          process.kill(-pid, 'SIGKILL');
        } catch {
          // 已经退出。
        }
        if (!(await groupGone(5_000))) {
          throw new Error(`ello serve 的进程组 ${pid} 没有退出`);
        }
      }
    }
    if (child.exitCode === null && child.signalCode === null) await exited;
    if (!process.env.ELLO_LIVE_KEEP)
      rmSync(root, { recursive: true, force: true });
  };

  // 等 token 文件出现、健康检查通过。
  const deadline = Date.now() + 60_000;
  let token = '';
  for (;;) {
    if (child.exitCode !== null) {
      await stop();
      throw new Error(`ello serve 退出了：\n${mask(stderr)}`);
    }
    try {
      token = readFileSync(join(home, 'run', 'api.token'), 'utf8').trim();
      const response = await fetch(`${LIVE_SHELL_URL}/v1/health`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      if (response.ok) break;
    } catch {
      // 还没起来。
    }
    if (Date.now() > deadline) {
      await stop();
      throw new Error(`ello serve 没有起来：\n${mask(stderr)}`);
    }
    await new Promise((resolve) => setTimeout(resolve, 300));
  }

  try {
    assertIsolatedHome(shellHomes(pid), userHome);
  } catch (error) {
    await stop();
    throw error;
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
          "UPDATE timers SET next_fire_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=?",
        ).run(id);
      } finally {
        db.close();
      }
    },
    stop,
  };
}

/** 外壳的报错里万一带了 key，遮掉。 */
function mask(text: string): string {
  const { value: key } = resolveKeyEnv();
  const masked = text.replace(/sk-[A-Za-z0-9_-]+/g, 'sk-***');
  return key ? masked.split(key).join('***') : masked;
}

/**
 * 外壳进程的环境变量：`ELLO_HOME` 和 `HOME` 都指向临时目录。
 * `uv` 的缓存和 Python 安装目录默认在 `HOME` 下，先取原来的位置再显式设置，否则每次都会重新下载。
 */
export function shellEnv(
  home: string,
  userHome: string,
  base: NodeJS.ProcessEnv = process.env,
): NodeJS.ProcessEnv {
  const uv = (...args: string[]) =>
    execFileSync('uv', args, { encoding: 'utf8', env: base }).trim();
  const env: NodeJS.ProcessEnv = {
    ...base,
    ELLO_HOME: home,
    HOME: userHome,
    UV_CACHE_DIR: base.UV_CACHE_DIR || uv('cache', 'dir'),
    UV_PYTHON_INSTALL_DIR: base.UV_PYTHON_INSTALL_DIR || uv('python', 'dir'),
  };
  delete env.ELLO_API_TOKEN;
  return env;
}

/**
 * 读进程组里每个进程实际拿到的 `HOME`（macOS 的 `ps eww` 会在命令后面附上环境变量）。
 * 进程组用 `pgrep -g` 按组号取，不按名字找；读不到任何一个时返回空数组，由调用方当作失败。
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

/** 外壳进程里的 `HOME` 必须是这次测试的临时目录，不能是真实主目录。 */
export function assertIsolatedHome(homes: readonly string[], userHome: string) {
  if (homes.length === 0)
    throw new Error('读不到外壳进程的 HOME，无法确认主目录已隔离');
  for (const value of homes) {
    if (value !== userHome || value === homedir())
      throw new Error(
        `外壳进程的 HOME 是 ${value}，应该是临时目录 ${userHome}，不能是真实主目录`,
      );
  }
}

/** 外壳在 workspace 边界下给子进程的环境变量白名单（契约 §6.3 的缺省值）。 */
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

/**
 * 外壳这边的 `claude` 能不能用：不能用时返回原因，能用返回 null。
 * 用和外壳给 Claude Code 一样的环境（白名单加临时 `HOME`）跑 `claude auth status`，
 * 不看测试进程自己的 `ANTHROPIC_*` 变量，也不读真实主目录里的登录状态。
 * 临时 `HOME` 里没有登录，所以这条检测在隔离下通常会返回原因；不能为了让它通过而把 `HOME` 改回去。
 */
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
    return `外壳的 PATH 里没有可用的 claude（${result.error.message}）`;
  try {
    const status = JSON.parse(result.stdout) as { loggedIn?: boolean };
    if (status.loggedIn === true) return null;
  } catch {
    return `claude auth status 的输出读不出来（退出码 ${result.status}）`;
  }
  return '外壳的 HOME 是临时目录，claude 在那里没有登录';
}
