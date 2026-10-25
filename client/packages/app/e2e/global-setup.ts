/**
 * 真实模型的 E2E 环境：/tmp 下的临时 ELLO_HOME（socket 路径不超过 103 字节），配置复制自
 * `$ELLO_HOME/config.toml`（缺省 `~/.ello`）；fixture 仓库；本机 daemon；`vite preview` 把 /ws 代理到 daemon。
 * 只在 ELLO_LIVE_TESTS=1 时运行。
 */
import { execFileSync, spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  ARTIFACTS,
  PORT,
  REMOTE_PORT,
  REMOTE_TOKEN,
  type LiveEnv,
} from './live-env';

const here = dirname(fileURLToPath(import.meta.url));
const app = resolve(here, '..');
const repo = resolve(app, '../../..');
const PROFILE = process.env.ELLO_LIVE_PROFILE ?? 'deepseek-v4.1-flash';

function writeRepo(root: string): void {
  mkdirSync(join(root, 'notes'), { recursive: true });
  writeFileSync(
    join(root, 'greeting.py'),
    'def greet(name):\n    return "Helo, " + name\n',
  );
  writeFileSync(
    join(root, 'README.md'),
    '# Demo\n\nA tiny repository for the App end-to-end tests.\n',
  );
  writeFileSync(
    join(root, 'notes', 'secret.txt'),
    'The code word is amber-heron-42.\n',
  );
  execFileSync('git', ['init', '-q'], { cwd: root });
}

async function waitForHttp(url: string, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    try {
      if ((await fetch(url)).ok) return;
    } catch {
      // 还没监听
    }
    if (Date.now() > deadline)
      throw new Error(`${url} did not come up in ${timeoutMs}ms`);
    await new Promise((done) => setTimeout(done, 250));
  }
}

export default async function globalSetup(): Promise<void> {
  if (process.env.ELLO_LIVE_TESTS !== '1') return;
  const home = mkdtempSync('/tmp/ello-e2e-');
  const source = readFileSync(
    join(process.env.ELLO_HOME || join(homedir(), '.ello'), 'config.toml'),
    'utf8',
  );
  const lines = source
    .split('\n')
    .filter((line) => !line.startsWith('primary_model'));
  writeFileSync(
    join(home, 'config.toml'),
    `primary_model = "${PROFILE}"\n${lines.join('\n')}\n`,
    { mode: 0o600 },
  );
  const work = join(home, 'work');
  writeRepo(work);

  const env = { ...process.env, ELLO_HOME: home };
  // `ello-server daemon` 幂等地确保 daemon 在运行，返回时 socket 已可连接。
  execFileSync(
    'uv',
    ['run', '--project', join(repo, 'python'), 'ello-server', 'daemon'],
    { env, stdio: 'inherit' },
  );

  const preview = spawn(
    'pnpm',
    ['exec', 'vite', 'preview', '--port', String(PORT), '--strictPort'],
    {
      cwd: app,
      env,
      stdio: 'ignore',
      detached: true,
    },
  );
  preview.unref();
  await waitForHttp(`http://127.0.0.1:${PORT}/`, 30_000);

  // 远端：另一个 ELLO_HOME，`serve --profile remote` 在 loopback 上监听，同源提供 dist/（需要先 build）。
  const remoteHome = mkdtempSync('/tmp/ello-e2e-remote-');
  const workspace = join(remoteHome, 'workspace');
  writeRepo(workspace);
  writeFileSync(
    join(remoteHome, 'config.toml'),
    `primary_model = "${PROFILE}"\n${lines.join('\n')}\n\n[remote]\nhost = "127.0.0.1"\nport = ${REMOTE_PORT}\nworkspace = "${workspace}"\napp_dir = "${join(app, 'dist')}"\n`,
    { mode: 0o600 },
  );
  const remote = spawn(
    'uv',
    [
      'run',
      '--project',
      join(repo, 'python'),
      'ello-server',
      'serve',
      '--profile',
      'remote',
    ],
    {
      env: {
        ...process.env,
        ELLO_HOME: remoteHome,
        ELLO_REMOTE_TOKEN: REMOTE_TOKEN,
      },
      stdio: 'ignore',
      detached: true,
    },
  );
  remote.unref();
  await waitForHttp(`http://127.0.0.1:${REMOTE_PORT}/`, 60_000);

  mkdirSync(ARTIFACTS, { recursive: true });
  const live: LiveEnv = {
    home,
    work,
    previewPid: preview.pid ?? 0,
    remote: {
      home: remoteHome,
      workspace,
      url: `http://127.0.0.1:${REMOTE_PORT}`,
      pid: remote.pid ?? 0,
    },
  };
  writeFileSync(join(ARTIFACTS, 'live-env.json'), JSON.stringify(live));
}
