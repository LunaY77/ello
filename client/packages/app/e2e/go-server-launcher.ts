import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { once } from 'node:events';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { expect, test, type Page } from '@playwright/test';

import { connectToShell } from './connect-helper';

function parsePort(name: string, fallback: number): number {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return fallback;
  const value = Number(raw);
  if (!Number.isInteger(value) || value < 1024 || value > 65535) {
    throw new Error(
      `${name} must be a port between 1024 and 65535, got ${raw}`,
    );
  }
  return value;
}

/**
 * Vite dev server port dedicated to Go `ello-server` Playwright Smoke E2E.
 * Defaults to 4196 so it never collides with 4199 (fake-backend), 4198 (live),
 * or 5173 (local dev).
 */
export const GO_SERVER_APP_PORT = parsePort('ELLO_GO_E2E_APP_PORT', 4196);

const E2E_DIR = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(E2E_DIR, '../../../../');
const SERVER_MODULE_DIR = join(REPO_ROOT, 'server');
const ARTIFACTS_ROOT = resolve(E2E_DIR, '.artifacts');
const BIN_DIR = join(ARTIFACTS_ROOT, 'go-server-bin');
const TMP_ROOT = join(ARTIFACTS_ROOT, 'go-server-tmp');
const DEFAULT_READY_TIMEOUT_MS = 20_000;

const STRIPPED_ENV_KEYS = new Set<string>([
  'OPENAI_API_KEY',
  'ANTHROPIC_API_KEY',
  'GEMINI_API_KEY',
  'GOOGLE_API_KEY',
  'KIMI_API_KEY',
  'MOONSHOT_API_KEY',
  'DEEPSEEK_API_KEY',
  'OPENROUTER_API_KEY',
  'LANGFUSE_PUBLIC_KEY',
  'LANGFUSE_SECRET_KEY',
  'LANGFUSE_BASE_URL',
  'ELLO_TRACING_EXPORTER',
  'ELLO_TRACING_FILE',
  'ELLO_DB_PATH',
  'ELLO_DATA_DIR',
  'ELLO_CONFIG',
  'ELLO_SERVER_ADDR',
  'ELLO_INTERNAL_ADDR',
  'ELLO_API_TOKEN',
]);

interface ReadyFilePayload {
  event: string;
  addr: string;
  url: string;
  internal_addr?: string;
  internal_url?: string;
  api_token_path?: string;
  database_path?: string;
  version?: string;
}

/** Running isolated Go `ello-server` instance used by Playwright E2E tests. */
export interface GoServerHandle {
  readonly url: string;
  readonly token: string;
  readonly dataDir: string;
  readonly homeDir: string;
  readonly workDir: string;
  readonly pid: number | undefined;
  apiJson(
    method: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE',
    path: string,
    body?: unknown,
  ): Promise<{ status: number; data: unknown }>;
  stop(): Promise<void>;
}

/** Optional configuration overrides for {@link startGoServer}. */
export interface StartGoServerOptions {
  binaryPath?: string;
  readyTimeoutMs?: number;
  extraEnv?: Record<string, string>;
}

let cachedBinaryPath: string | null = null;

/**
 * Compiles `server/cmd/ello-server` once into an isolated artifacts directory
 * (or returns `ELLO_GO_SERVER_BIN` when prebuilt).
 */
export function buildGoServerBinary(): string {
  const prebuilt = process.env.ELLO_GO_SERVER_BIN?.trim();
  if (prebuilt && existsSync(prebuilt)) {
    return prebuilt;
  }
  if (cachedBinaryPath && existsSync(cachedBinaryPath)) {
    return cachedBinaryPath;
  }
  mkdirSync(BIN_DIR, { recursive: true });
  const ext = process.platform === 'win32' ? '.exe' : '';
  const outputPath = join(BIN_DIR, `ello-server${ext}`);
  const result = spawnSync(
    'go',
    ['build', '-o', outputPath, './cmd/ello-server'],
    {
      cwd: SERVER_MODULE_DIR,
      env: { ...process.env, CGO_ENABLED: '0' },
      encoding: 'utf8',
    },
  );
  if (result.status !== 0) {
    throw new Error(
      `Failed to build ello-server (exit ${result.status ?? -1}): ${result.stderr || result.stdout}`,
    );
  }
  cachedBinaryPath = outputPath;
  return outputPath;
}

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
        // Process already exited before kill timer fired.
      }
    }
  }, graceMs);
  killTimer.unref();
  try {
    await exited;
  } catch {
    // Ignore secondary teardown errors.
  } finally {
    clearTimeout(killTimer);
  }
}

async function waitForReadyFile(
  readyPath: string,
  child: ChildProcess,
  timeoutMs: number,
  stderrChunks: string[],
): Promise<ReadyFilePayload> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) {
      throw new Error(
        `ello-server exited early (code=${child.exitCode ?? 'null'}, signal=${child.signalCode ?? 'null'}): ${stderrChunks.join('')}`,
      );
    }
    if (existsSync(readyPath)) {
      const raw = readFileSync(readyPath, 'utf8').trim();
      if (raw.length > 0) {
        const parsed = JSON.parse(raw) as ReadyFilePayload;
        if (parsed.event === 'server_listening' && parsed.url) {
          return parsed;
        }
      }
    }
    await new Promise<void>((resolveWait) => {
      setTimeout(resolveWait, 50);
    });
  }
  throw new Error(
    `Timed out waiting for ello-server ready file (${timeoutMs}ms): ${stderrChunks.join('')}`,
  );
}

/**
 * Launches a fresh Go `ello-server` instance bound to dynamic `127.0.0.1:0`
 * inside a dedicated temporary home/data directory with zero host `~/.ello`
 * pollution.
 */
export async function startGoServer(
  options: StartGoServerOptions = {},
): Promise<GoServerHandle> {
  const binaryPath = options.binaryPath ?? buildGoServerBinary();
  const readyTimeoutMs = options.readyTimeoutMs ?? DEFAULT_READY_TIMEOUT_MS;

  mkdirSync(TMP_ROOT, { recursive: true });
  const rootDir = mkdtempSync(join(TMP_ROOT, 'run-'));
  const homeDir = join(rootDir, 'home');
  const dataDir = join(rootDir, 'data');
  const workDir = join(rootDir, 'workspace');
  const readyFile = join(rootDir, 'ready.json');
  const token = `go-e2e-${randomBytes(12).toString('hex')}`;

  mkdirSync(homeDir, { recursive: true });
  mkdirSync(dataDir, { recursive: true });
  mkdirSync(workDir, { recursive: true });

  // Seed one isolated user skill so GET /v1/skills returns deterministic data.
  const skillDir = join(homeDir, '.ello', 'skills', 'go-e2e-skill');
  mkdirSync(skillDir, { recursive: true });
  writeFileSync(
    join(skillDir, 'SKILL.md'),
    [
      '---',
      'name: go-e2e-skill',
      'description: Deterministic skill seeded for Go ello-server E2E',
      '---',
      '# Go E2E Skill',
      '',
    ].join('\n'),
    'utf8',
  );

  const env: NodeJS.ProcessEnv = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (!STRIPPED_ENV_KEYS.has(key) && value !== undefined) {
      env[key] = value;
    }
  }
  env.HOME = homeDir;
  env.USERPROFILE = homeDir;
  env.ELLO_HOME = dataDir;
  env.XDG_CONFIG_HOME = join(homeDir, '.config');
  env.ELLO_CORS_ORIGINS = `http://127.0.0.1:${GO_SERVER_APP_PORT},http://localhost:${GO_SERVER_APP_PORT}`;
  if (options.extraEnv) {
    Object.assign(env, options.extraEnv);
  }

  const stderrChunks: string[] = [];
  const child = spawn(
    binaryPath,
    [
      'serve',
      '--addr',
      '127.0.0.1:0',
      '--internal-addr',
      '127.0.0.1:0',
      '--data-dir',
      dataDir,
      '--ready-file',
      readyFile,
      '--token',
      token,
      '--sse-heartbeat-ms',
      '250',
    ],
    {
      cwd: workDir,
      env,
      stdio: ['ignore', 'ignore', 'pipe'],
    },
  );
  child.stderr.on('data', (chunk: Buffer) => {
    if (stderrChunks.length < 32) {
      stderrChunks.push(chunk.toString('utf8'));
    }
  });

  let ready: ReadyFilePayload;
  try {
    ready = await waitForReadyFile(
      readyFile,
      child,
      readyTimeoutMs,
      stderrChunks,
    );
    const healthResp = await fetch(`${ready.url}/healthz`);
    if (!healthResp.ok) {
      throw new Error(`/healthz returned HTTP ${healthResp.status}`);
    }
  } catch (err) {
    await terminateChild(child);
    rmSync(rootDir, { recursive: true, force: true });
    throw err;
  }

  const baseUrl = ready.url;
  const apiJson = async (
    method: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE',
    path: string,
    body?: unknown,
  ): Promise<{ status: number; data: unknown }> => {
    const headers: Record<string, string> = {
      Authorization: `Bearer ${token}`,
    };
    let serialized: string | undefined;
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      serialized = JSON.stringify(body);
    }
    const resp = await fetch(`${baseUrl}${path}`, {
      method,
      headers,
      body: serialized,
    });
    const text = await resp.text();
    const data: unknown = text.length > 0 ? JSON.parse(text) : null;
    return { status: resp.status, data };
  };

  let stopped = false;
  const stop = async (): Promise<void> => {
    if (stopped) return;
    stopped = true;
    await terminateChild(child);
    rmSync(rootDir, { recursive: true, force: true });
  };

  return {
    url: baseUrl,
    token,
    dataDir,
    homeDir,
    workDir,
    pid: child.pid,
    apiJson,
    stop,
  };
}

const UNIMPLEMENTED_STAGE_ROUTE_PREFIXES = [
  '/v1/connectors',
  '/v1/workflows',
] as const;

function isUnimplementedStageRoute(url: string, serverUrl: string): boolean {
  if (!url.startsWith(serverUrl)) return false;
  const path = url.slice(serverUrl.length);
  return UNIMPLEMENTED_STAGE_ROUTE_PREFIXES.some((prefix) =>
    path.startsWith(prefix),
  );
}

function trackBrowserErrors(page: Page, serverUrl: string): string[] {
  const failures: string[] = [];
  let sawKnownPending404 = false;
  page.on('pageerror', (err) => {
    failures.push(`pageerror: ${err.message}`);
  });
  page.on('response', (resp) => {
    if (!resp.url().startsWith(serverUrl) || resp.status() < 400) return;
    if (
      resp.status() === 404 &&
      isUnimplementedStageRoute(resp.url(), serverUrl)
    ) {
      sawKnownPending404 = true;
      return;
    }
    failures.push(
      `HTTP ${resp.status()} ${resp.request().method()} ${resp.url()}`,
    );
  });
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const text = msg.text();
    if (
      sawKnownPending404 &&
      text.includes(
        'Failed to load resource: the server responded with a status of 404',
      )
    ) {
      return;
    }
    failures.push(`console.error: ${text}`);
  });
  return failures;
}

interface HarnessListPayload {
  items: {
    harness_id: string;
    installed: boolean;
    healthy: boolean;
    models: { id: string }[];
  }[];
}

interface SkillListPayload {
  items: { name: string; slash_command: string; source: string }[];
  problems: unknown[];
}

interface ObservabilityStatusPayload {
  exporter: string;
  content_policy: string;
  langfuse_configured: boolean;
  export_health: {
    exported_spans: number;
    failed_exports: number;
    dropped_spans: number;
  };
}

interface RunScorePayload {
  score_id: string;
  recorded_locally: boolean;
}

interface BotCreatePayload {
  id: string;
  name: string;
}

interface WorkItemCreatePayload {
  id: string;
  title: string;
}

let activeServer: GoServerHandle | null = null;

test.beforeAll(() => {
  buildGoServerBinary();
});

test.afterEach(async () => {
  await activeServer?.stop();
  activeServer = null;
});

test('Go ello-server Smoke E2E: ConnectScreen auth, bootstrap, Global SSE, CORS, native harnesses, skills, and observability', async ({
  page,
}) => {
  activeServer = await startGoServer();
  const failures = trackBrowserErrors(page, activeServer.url);

  await connectToShell(page, activeServer.url, activeServer.token);
  await expect(page.getByTestId('top-chrome-left')).toContainText('Ello');

  // Verify browser-origin authenticated CORS calls against Go ello-server.
  const apiProbe = await page.evaluate(
    async ({ baseUrl, bearer }) => {
      const headers = { Authorization: `Bearer ${bearer}` };
      const [hResp, sResp, oResp, scoreResp] = await Promise.all([
        fetch(`${baseUrl}/v1/harnesses`, { headers }),
        fetch(`${baseUrl}/v1/skills`, { headers }),
        fetch(`${baseUrl}/v1/observability/status`, { headers }),
        fetch(`${baseUrl}/v1/runs/run_pw_smoke_1/score`, {
          method: 'POST',
          headers: { ...headers, 'Content-Type': 'application/json' },
          body: JSON.stringify({ value: true, comment: 'playwright-go-smoke' }),
        }),
      ]);
      return {
        harnessesStatus: hResp.status,
        harnesses: (await hResp.json()) as HarnessListPayload,
        skillsStatus: sResp.status,
        skills: (await sResp.json()) as SkillListPayload,
        obsStatus: oResp.status,
        obs: (await oResp.json()) as ObservabilityStatusPayload,
        scoreStatus: scoreResp.status,
        score: (await scoreResp.json()) as RunScorePayload,
      };
    },
    { baseUrl: activeServer.url, bearer: activeServer.token },
  );

  expect(apiProbe.harnessesStatus).toBe(200);
  const nativeHarness = apiProbe.harnesses.items.find(
    (h) => h.harness_id === 'native',
  );
  expect(nativeHarness).toBeDefined();
  expect(nativeHarness?.installed).toBe(true);
  expect(nativeHarness?.healthy).toBe(true);
  expect(nativeHarness?.models.length).toBeGreaterThanOrEqual(4);

  expect(apiProbe.skillsStatus).toBe(200);
  expect(
    apiProbe.skills.items.some(
      (s) => s.slash_command === '/skill:go-e2e-skill',
    ),
  ).toBe(true);

  expect(apiProbe.obsStatus).toBe(200);
  expect(apiProbe.obs.exporter).toBe('none');
  expect(apiProbe.obs.langfuse_configured).toBe(false);
  expect(apiProbe.obs.export_health.exported_spans).toBe(0);

  expect(apiProbe.scoreStatus).toBe(200);
  expect(apiProbe.score.recorded_locally).toBe(true);
  expect(apiProbe.score.score_id).toMatch(/^score_/);

  expect(failures).toEqual([]);
});

test('Go ello-server Smoke E2E: Bot Space, Inspector tabs, inline Folder persistence across reload, and Mission Control', async ({
  page,
}) => {
  activeServer = await startGoServer();

  // Seed one Bot (default_harness_id: native) and one WorkItem through real Go HTTP APIs.
  const botResp = await activeServer.apiJson('POST', '/v1/bots', {
    name: 'Go Smoke Engineer',
    role: 'Full-stack E2E verification',
    default_harness_id: 'native',
  });
  expect(botResp.status).toBe(201);
  const createdBot = botResp.data as BotCreatePayload;

  const itemResp = await activeServer.apiJson('POST', '/v1/items', {
    title: 'Verify Go Backend Smoke Item',
    owner_bot_id: createdBot.id,
    status: 'in_progress',
    priority: 'p1',
  });
  expect(itemResp.status).toBe(201);
  const createdItem = itemResp.data as WorkItemCreatePayload;
  expect(createdItem.id).not.toBe('');

  const failures = trackBrowserErrors(page, activeServer.url);
  await connectToShell(page, activeServer.url, activeServer.token);

  // 1. Bot renders in sidebar with zero '@' prefix and opens pinned Home Space + Inspector tabs.
  const nav = page.getByRole('navigation', { name: 'Bots' });
  await expect(nav.getByText('Go Smoke Engineer').first()).toBeVisible();
  await nav.getByText('Go Smoke Engineer').first().click();

  await expect(page.getByTestId('space-tab-pinned-home')).toBeVisible();
  const inspectorBar = page.getByTestId('inspector-tab-bar');
  await expect(inspectorBar.getByTestId('inspector-tab-home')).toBeVisible();
  await expect(inspectorBar.getByTestId('inspector-tab-chats')).toBeVisible();
  await expect(inspectorBar.getByTestId('inspector-tab-memory')).toBeVisible();
  await expect(
    inspectorBar.getByTestId('inspector-tab-settings'),
  ).toBeVisible();

  // 2. Inline create folder via '+' dropdown -> persists in real Go SQLite across page reload.
  await page.getByTestId('sidebar-add-menu').click();
  await page.getByTestId('sidebar-menu-new-folder').click();
  const folderInput = page.getByTestId('folder-inline-create-input');
  await expect(folderInput).toBeVisible();
  await folderInput.fill('核心研发组');
  await folderInput.press('Enter');

  const folderRow = nav
    .locator('[data-slot="bot-folder-row"][data-folder-name="核心研发组"]')
    .first();
  await expect(folderRow).toBeVisible();

  await page.reload();
  await expect(page.getByRole('navigation', { name: 'Bots' })).toBeVisible();
  await expect(
    page
      .getByRole('navigation', { name: 'Bots' })
      .locator('[data-slot="bot-folder-row"][data-folder-name="核心研发组"]')
      .first(),
  ).toBeVisible();

  // 3. Mission Control renders the real Go-persisted WorkItem cleanly.
  await page.getByTestId('rail-tasks').click();
  await expect(page.getByTestId('mission-control-page')).toBeVisible();
  await expect(
    page
      .locator('[data-slot="mc-row"]')
      .filter({ hasText: 'Verify Go Backend Smoke Item' }),
  ).toBeVisible();

  expect(failures).toEqual([]);
});
