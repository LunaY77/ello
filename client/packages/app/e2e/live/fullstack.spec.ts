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
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { expect, test } from '@playwright/test';

function port(name: string, fallback: number): number {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return fallback;
  const value = Number(raw);
  if (!Number.isInteger(value) || value < 1024 || value > 65535) {
    throw new Error(`${name} must be a valid port`);
  }
  return value;
}

const APP_PORT = port('ELLO_FULLSTACK_APP_PORT', 4197);
const SHELL_PORT = port('ELLO_FULLSTACK_SHELL_PORT', 18797);
const SHELL_URL = `http://127.0.0.1:${SHELL_PORT}`;

const SERVER_DIR = fileURLToPath(
  new URL('../../../../../server', import.meta.url),
);
const ARTIFACT_ROOT = fileURLToPath(new URL('../.artifacts', import.meta.url));
const ARTIFACT_HOMES = join(ARTIFACT_ROOT, 'fullstack-home');
const BIN_DIR = join(ARTIFACT_ROOT, 'go-server-bin');

interface FullstackServer {
  home: string;
  repoDir: string;
  token: string;
  pid: number;
  stop: () => Promise<void>;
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

async function startRealServer(): Promise<FullstackServer> {
  const serverBin = resolveGoServerBinary();
  mkdirSync(ARTIFACT_HOMES, { recursive: true });
  const root = mkdtempSync(join(ARTIFACT_HOMES, 'fullstack-'));
  const home = join(root, 'ello');
  const userHome = join(root, 'user');
  const repoDir = join(userHome, 'code', 'demo-repo');
  const readyFile = join(root, 'ready.json');
  mkdirSync(home, { recursive: true });
  mkdirSync(userHome, { recursive: true });
  mkdirSync(repoDir, { recursive: true });

  // 初始化一个干净的本地 Git 仓库，供真实 Go 控制面项目接入与 Worktree 探测
  writeFileSync(join(repoDir, 'README.md'), '# Demo Repo\n', 'utf8');
  execFileSync('git', ['init', '-b', 'main'], {
    cwd: repoDir,
    stdio: 'ignore',
  });
  execFileSync('git', ['config', 'user.email', 'smoke@ello.local'], {
    cwd: repoDir,
    stdio: 'ignore',
  });
  execFileSync('git', ['config', 'user.name', 'Ello Smoke'], {
    cwd: repoDir,
    stdio: 'ignore',
  });
  execFileSync('git', ['add', 'README.md'], { cwd: repoDir, stdio: 'ignore' });
  execFileSync('git', ['commit', '-m', 'chore: init demo repo'], {
    cwd: repoDir,
    stdio: 'ignore',
  });

  const env: NodeJS.ProcessEnv = {
    ...process.env,
    ELLO_HOME: home,
    HOME: userHome,
    USERPROFILE: userHome,
    ELLO_CORS_ORIGINS: `http://127.0.0.1:${APP_PORT},http://localhost:${APP_PORT}`,
  };
  delete env.ELLO_API_TOKEN;
  delete env.ELLO_LIVE_API_KEY;
  delete env.OPENAI_API_KEY;
  delete env.ANTHROPIC_API_KEY;
  delete env.GEMINI_API_KEY;

  const child: ChildProcess = spawn(
    serverBin,
    [
      'serve',
      '--addr',
      `127.0.0.1:${SHELL_PORT}`,
      '--internal-addr',
      '127.0.0.1:0',
      '--data-dir',
      home,
      '--ready-file',
      readyFile,
    ],
    {
      cwd: repoDir,
      env,
      stdio: ['ignore', 'ignore', 'pipe'],
    },
  );
  const pid = child.pid;
  if (pid === undefined) {
    rmSync(root, { recursive: true, force: true });
    throw new Error('Failed to spawn Go ello-server');
  }

  let stderr = '';
  child.stderr?.on('data', (chunk: Buffer) => {
    stderr = (stderr + chunk.toString()).slice(-6000);
  });
  const exited = once(child, 'exit');

  const stop = async (): Promise<void> => {
    if (child.exitCode === null && child.signalCode === null) {
      try {
        child.kill('SIGTERM');
      } catch {
        // already exited
      }
      const killTimer = setTimeout(() => {
        if (child.exitCode === null && child.signalCode === null) {
          try {
            child.kill('SIGKILL');
          } catch {
            // already exited
          }
        }
      }, 5_000);
      killTimer.unref();
      try {
        await exited;
      } finally {
        clearTimeout(killTimer);
      }
    }
    rmSync(root, { recursive: true, force: true });
  };

  // 等待 ready-file 与 api.token 落盘且 /v1/health 返回 200
  const deadline = Date.now() + 30_000;
  let token: string;
  for (;;) {
    if (child.exitCode !== null) {
      await stop();
      throw new Error(
        `ello-server exited early (${child.exitCode}):\n${stderr}`,
      );
    }
    try {
      if (existsSync(readyFile) && existsSync(join(home, 'api.token'))) {
        const candidate = readFileSync(join(home, 'api.token'), 'utf8').trim();
        if (candidate) {
          const res = await fetch(`${SHELL_URL}/v1/health`, {
            headers: { Authorization: `Bearer ${candidate}` },
          });
          if (res.ok) {
            token = candidate;
            break;
          }
        }
      }
    } catch {
      // still starting
    }
    if (Date.now() > deadline) {
      await stop();
      throw new Error(`ello-server did not become healthy in time:\n${stderr}`);
    }
    await new Promise((r) => setTimeout(r, 150));
  }

  return { home, repoDir, token, pid, stop };
}

let server: FullstackServer | null = null;

test.afterEach(async () => {
  await server?.stop();
  server = null;
});

test('compiled Go ello-server full-stack smoke (bootstrap, create Bot, add/switch Project, UsageDialog, Settings, Global SSE, zero LLM spend)', async ({
  page,
}) => {
  server = await startRealServer();

  const consoleErrors: string[] = [];
  const pageErrors: string[] = [];
  const httpFailures: string[] = [];
  const workbenchHits: string[] = [];

  let bootstrapOk = false;
  let globalSseOk = false;
  let botCreatedOk = false;
  let projectCreatedOk = false;
  let usageOk = false;
  let settingsPatchedOk = false;

  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      consoleErrors.push(msg.text());
    }
  });
  page.on('pageerror', (err) => {
    pageErrors.push(err.message);
  });
  page.on('response', (res) => {
    const url = res.url();
    if (!url.startsWith(SHELL_URL)) return;
    const status = res.status();
    const path = new URL(url).pathname;
    if (path.includes('/v1/workbench')) {
      workbenchHits.push(`${res.request().method()} ${path} -> ${status}`);
    }
    if (status >= 400) {
      httpFailures.push(`${res.request().method()} ${path} -> ${status}`);
    }
    if (path === '/v1/bootstrap' && status === 200) bootstrapOk = true;
    if (path === '/v1/events/stream' && status === 200) globalSseOk = true;
    if (
      path === '/v1/bots' &&
      res.request().method() === 'POST' &&
      status >= 200 &&
      status < 300
    ) {
      botCreatedOk = true;
    }
    if (
      path === '/v1/projects' &&
      res.request().method() === 'POST' &&
      status >= 200 &&
      status < 300
    ) {
      projectCreatedOk = true;
    }
    if (path === '/v1/usage' && status === 200) usageOk = true;
    if (
      path === '/v1/settings' &&
      res.request().method() === 'PATCH' &&
      status === 200
    ) {
      settingsPatchedOk = true;
    }
  });

  // 1. 连接编译版 Go ello-server，核验 /v1/bootstrap 与 Global Delta SSE (/v1/events/stream)
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(server.token);
  await page.getByRole('button', { name: '连接' }).click();

  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await expect(nav).toBeVisible();
  await expect.poll(() => bootstrapOk).toBe(true);
  await expect.poll(() => globalSseOk).toBe(true);

  // 2. 通过前端 UI 创建 Bot（POST /v1/bots）
  const botsRegion = nav.getByRole('region', { name: 'Bots' });
  await botsRegion.getByRole('button', { name: '新建 Bot' }).first().click();
  const botDialog = page.getByRole('dialog');
  await expect(botDialog).toBeVisible();
  await botDialog.getByLabel('名称').fill('smoke-bot');
  await botDialog.getByRole('button', { name: '创建 Bot' }).click();
  await expect(botDialog).toBeHidden();
  await expect.poll(() => botCreatedOk).toBe(true);
  await expect(botsRegion.getByText('smoke-bot')).toBeVisible();

  // 3. 接入真实本地 Git 项目并切换项目会话（GET /v1/fs/dirs + POST /v1/projects）
  const projectsRegion = nav.getByRole('region', { name: '项目' });
  await projectsRegion.getByRole('button', { name: '添加项目' }).last().click();
  const projDialog = page.getByRole('dialog');
  await expect(projDialog).toBeVisible();
  await projDialog
    .getByRole('button', { name: /demo-repo/ })
    .first()
    .click();
  await projDialog.getByRole('button', { name: '添加', exact: true }).click();
  await expect(projDialog).toBeHidden();
  await expect.poll(() => projectCreatedOk).toBe(true);
  await expect(
    projectsRegion.getByText('demo-repo', { exact: true }),
  ).toBeVisible();
  await projectsRegion.getByText('demo-repo', { exact: true }).click();

  // 4. 打开 UsageDialog 消费真实 GET /v1/usage
  await nav.getByRole('button', { name: '用量', exact: true }).click();
  const usageDialog = page.getByRole('dialog');
  await expect(usageDialog).toBeVisible();
  await expect.poll(() => usageOk).toBe(true);
  await page.keyboard.press('Escape');
  await expect(usageDialog).toBeHidden();

  // 5. 修改 Settings（PATCH /v1/settings）
  await nav.getByRole('button', { name: '设置', exact: true }).click();
  const settingsDialog = page.getByRole('dialog');
  await expect(settingsDialog).toBeVisible();
  await settingsDialog.getByRole('button', { name: '全放行' }).click();
  await expect.poll(() => settingsPatchedOk).toBe(true);
  await page.keyboard.press('Escape');
  await expect(settingsDialog).toBeHidden();

  // 6. 零 /v1/workbench 请求、零控制台报错、零页面异常、零 4xx/5xx 响应
  expect(workbenchHits).toEqual([]);
  expect(httpFailures).toEqual([]);
  expect(consoleErrors).toEqual([]);
  expect(pageErrors).toEqual([]);
});
