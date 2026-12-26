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
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import type { Page } from '@playwright/test';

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
 * Vite dev server port dedicated to Go `ello-server` Playwright E2E.
 * Respects `ELLO_SMOKE_APP_PORT` first, then `ELLO_GO_E2E_APP_PORT`, falling
 * back to 4196 so it never collides with 4198 (electron) or 5173 (local dev).
 */
export const APP_PORT = process.env.ELLO_SMOKE_APP_PORT
  ? parsePort('ELLO_SMOKE_APP_PORT', 4196)
  : parsePort('ELLO_GO_E2E_APP_PORT', 4196);

/** Backward-compatible alias for {@link APP_PORT}. */
export const GO_SERVER_APP_PORT = APP_PORT;

const E2E_DIR = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(E2E_DIR, '../../../../');
const SERVER_MODULE_DIR = join(REPO_ROOT, 'server');
const ARTIFACTS_ROOT = resolve(E2E_DIR, '.artifacts');
const BIN_DIR = join(ARTIFACTS_ROOT, 'go-server-bin');
const TMP_ROOT = join(ARTIFACTS_ROOT, 'go-server-tmp');
const DEFAULT_READY_TIMEOUT_MS = 20_000;

const STRIPPED_ENV_KEYS = new Set<string>([
  'OPENAI_API_KEY',
  'OPENAI_BASE_URL',
  'ANTHROPIC_API_KEY',
  'ANTHROPIC_AUTH_TOKEN',
  'ANTHROPIC_BASE_URL',
  'ANTHROPIC_MODEL',
  'CLAUDE_CONFIG_DIR',
  'CODEX_HOME',
  'GEMINI_API_KEY',
  'GEMINI_BASE_URL',
  'GOOGLE_API_KEY',
  'KIMI_API_KEY',
  'KIMI_BASE_URL',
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
  'ELLO_API_TOKEN',
  'ELLO_BUNDLED_SKILL_PATH',
  'ELLO_PAIRING_ENDPOINT',
  'ELLO_OPENAI_MODEL',
  'ELLO_ANTHROPIC_MODEL',
  'ELLO_GEMINI_MODEL',
  'ELLO_KIMI_MODEL',
]);

interface TrackedGoServer {
  pid: number | undefined;
  child: ChildProcess;
  rootDir: string;
}

const activeGoServers = new Set<TrackedGoServer>();
let exitCleanupRegistered = false;

function registerExitCleanup(): void {
  if (exitCleanupRegistered) return;
  exitCleanupRegistered = true;
  process.once('exit', () => {
    for (const entry of activeGoServers) {
      if (
        entry.pid !== undefined &&
        entry.child.exitCode === null &&
        entry.child.signalCode === null
      ) {
        try {
          process.kill(entry.pid, 'SIGKILL');
        } catch {
          // Process already exited before worker shutdown hook ran.
        }
      }
      try {
        rmSync(entry.rootDir, { recursive: true, force: true });
      } catch {
        // Ignore best-effort temp directory cleanup errors during exit.
      }
    }
    activeGoServers.clear();
  });
}

function runGitOrThrow(
  cwd: string,
  args: string[],
  env: NodeJS.ProcessEnv,
): void {
  const res = spawnSync('git', args, {
    cwd,
    env,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  if (res.error) {
    throw new Error(`git ${args.join(' ')} failed: ${res.error.message}`);
  }
  if (res.status !== 0) {
    throw new Error(
      `git ${args.join(' ')} exited with code ${res.status ?? -1}: ${res.stderr || res.stdout}`,
    );
  }
}

interface ReadyFilePayload {
  event: string;
  addr: string;
  url: string;
  api_token_path?: string;
  database_path?: string;
  version?: string;
}

/** Seed skill entry written into the isolated temp `$HOME/.ello/skills/<name>/SKILL.md`. */
export interface SeedSkillSpec {
  name: string;
  description: string;
  body?: string;
}

/** One entry in `$ELLO_HOME/models.json` for deterministic Native model catalogs. */
export interface NativeModelsFileEntry {
  id: string;
  name: string;
  context?: number;
  output?: number;
  images?: boolean;
  efforts?: string[];
}

/** `$ELLO_HOME/models.json` payload understood by Go `ello-server`'s Native harness. */
export interface NativeModelsFile {
  default?: string;
  base_url?: string;
  api_key?: string;
  models: NativeModelsFileEntry[];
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
    extraHeaders?: Record<string, string>,
  ): Promise<{ status: number; data: unknown }>;
  sendMessage(
    sessionId: string,
    text: string,
    idempotencyKey?: string,
  ): Promise<{ status: number; data: unknown }>;
  waitForSessionIdle(
    sessionId: string,
    options?: { minSeq?: number; timeoutMs?: number },
  ): Promise<void>;
  waitForPendingInbox(
    predicate?: (item: PendingInboxSummary) => boolean,
    timeoutMs?: number,
  ): Promise<PendingInboxSummary>;
  stop(): Promise<void>;
}

/** Minimal shape of an inbox item returned by `GET /v1/inbox`. */
export interface PendingInboxSummary {
  id: string;
  kind: string;
  state: string;
  session_id?: string | null;
  bot_id?: string | null;
  title?: string;
}

/** Optional configuration overrides for {@link startGoServer}. */
export interface StartGoServerOptions {
  binaryPath?: string;
  readyTimeoutMs?: number;
  extraEnv?: Record<string, string>;
  skills?: SeedSkillSpec[];
  modelsJson?: NativeModelsFile;
  workspaceFiles?: Record<string, string>;
}

const DEFAULT_E2E_SKILLS: SeedSkillSpec[] = [
  {
    name: 'go-e2e-skill',
    description: 'Deterministic skill seeded for Go ello-server E2E',
  },
  {
    name: 'pr-sum',
    description: 'Summarize pull request diffs and test evidence',
  },
  {
    name: 'review',
    description: 'Audit security, concurrency, and contract invariants',
  },
];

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
 * inside a dedicated temporary home/data directory with zero host `~/.ello`,
 * `~/.claude`, or `~/.codex` pollution.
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
  const workDir = join(homeDir, 'workspace');
  const readyFile = join(rootDir, 'ready.json');
  const token = `go-e2e-${randomBytes(12).toString('hex')}`;

  let child: ChildProcess | null = null;
  let tracked: TrackedGoServer | null = null;
  let ready: ReadyFilePayload;
  try {
    mkdirSync(homeDir, { recursive: true });
    mkdirSync(dataDir, { recursive: true });
    mkdirSync(workDir, { recursive: true });

    const skills = options.skills ?? DEFAULT_E2E_SKILLS;
    for (const skill of skills) {
      const skillDir = join(dataDir, 'skills', skill.name);
      mkdirSync(skillDir, { recursive: true });
      writeFileSync(
        join(skillDir, 'SKILL.md'),
        [
          '---',
          `name: ${skill.name}`,
          `description: ${skill.description}`,
          '---',
          skill.body ?? `# ${skill.name}`,
          '',
        ].join('\n'),
        'utf8',
      );
    }

    if (options.modelsJson) {
      writeFileSync(
        join(dataDir, 'models.json'),
        JSON.stringify(options.modelsJson, null, 2),
        'utf8',
      );
    }

    if (options.workspaceFiles) {
      for (const [relPath, content] of Object.entries(options.workspaceFiles)) {
        const fullPath = join(workDir, relPath);
        mkdirSync(dirname(fullPath), { recursive: true });
        writeFileSync(fullPath, content, 'utf8');
      }
      const gitEnv: NodeJS.ProcessEnv = {
        ...process.env,
        HOME: homeDir,
        USERPROFILE: homeDir,
        GIT_AUTHOR_NAME: 'Ello E2E',
        GIT_AUTHOR_EMAIL: 'e2e@ello.local',
        GIT_COMMITTER_NAME: 'Ello E2E',
        GIT_COMMITTER_EMAIL: 'e2e@ello.local',
      };
      runGitOrThrow(workDir, ['init', '-b', 'main'], gitEnv);
      runGitOrThrow(workDir, ['add', '-A'], gitEnv);
      runGitOrThrow(
        workDir,
        ['commit', '-m', 'chore: init e2e workspace'],
        gitEnv,
      );
    }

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
    env.ELLO_CORS_ORIGINS = `http://127.0.0.1:${APP_PORT},http://localhost:${APP_PORT}`;
    env.ELLO_DISABLE_LIVE_HARNESS_PROBE = '1';
    if (options.extraEnv) {
      Object.assign(env, options.extraEnv);
    }

    const stderrChunks: string[] = [];
    child = spawn(
      binaryPath,
      [
        'serve',
        '--addr',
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
    tracked = { pid: child.pid, child, rootDir };
    activeGoServers.add(tracked);
    registerExitCleanup();

    child.stderr?.on('data', (chunk: Buffer) => {
      if (stderrChunks.length < 32) {
        stderrChunks.push(chunk.toString('utf8'));
      }
    });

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
    if (child) {
      await terminateChild(child);
    }
    if (tracked) {
      activeGoServers.delete(tracked);
    }
    rmSync(rootDir, { recursive: true, force: true });
    throw err;
  }

  const spawnedChild = child;
  const trackedEntry = tracked;

  const baseUrl = ready.url;
  const apiJson = async (
    method: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE',
    path: string,
    body?: unknown,
    extraHeaders?: Record<string, string>,
  ): Promise<{ status: number; data: unknown }> => {
    const headers: Record<string, string> = {
      Authorization: `Bearer ${token}`,
      ...extraHeaders,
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

  const sendMessage = async (
    sessionId: string,
    text: string,
    idempotencyKey?: string,
  ): Promise<{ status: number; data: unknown }> => {
    return apiJson(
      'POST',
      `/v1/sessions/${sessionId}/messages`,
      { parts: [{ type: 'input_text', text }] },
      {
        'Idempotency-Key':
          idempotencyKey ?? `e2e-${randomBytes(8).toString('hex')}`,
      },
    );
  };

  const waitForSessionIdle = async (
    sessionId: string,
    waitOpts: { minSeq?: number; timeoutMs?: number } = {},
  ): Promise<void> => {
    const deadline = Date.now() + (waitOpts.timeoutMs ?? 20_000);
    const minSeq = waitOpts.minSeq ?? 0;
    while (Date.now() < deadline) {
      const resp = await apiJson('GET', `/v1/sessions/${sessionId}`);
      const payload = resp.data as {
        active_run?: { id?: string } | null;
        latest_seq?: number;
      };
      if (
        resp.status === 200 &&
        !payload.active_run &&
        (payload.latest_seq ?? 0) >= minSeq
      ) {
        return;
      }
      await new Promise<void>((resolveWait) => {
        setTimeout(resolveWait, 60);
      });
    }
    throw new Error(
      `Timed out waiting for session ${sessionId} to become idle (minSeq=${minSeq})`,
    );
  };

  const waitForPendingInbox = async (
    predicate?: (item: PendingInboxSummary) => boolean,
    timeoutMs = 15_000,
  ): Promise<PendingInboxSummary> => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const resp = await apiJson('GET', '/v1/inbox?state=pending');
      if (resp.status === 200) {
        const payload = resp.data as { items?: PendingInboxSummary[] };
        const match = (payload.items ?? []).find((item) =>
          predicate ? predicate(item) : true,
        );
        if (match) return match;
      }
      await new Promise<void>((resolveWait) => {
        setTimeout(resolveWait, 60);
      });
    }
    throw new Error('Timed out waiting for pending inbox item');
  };

  let stopped = false;
  const stop = async (): Promise<void> => {
    if (stopped) return;
    stopped = true;
    try {
      await terminateChild(spawnedChild);
    } finally {
      activeGoServers.delete(trackedEntry);
      rmSync(rootDir, { recursive: true, force: true });
    }
  };

  return {
    url: baseUrl,
    token,
    dataDir,
    homeDir,
    workDir,
    pid: spawnedChild.pid,
    apiJson,
    sendMessage,
    waitForSessionIdle,
    waitForPendingInbox,
    stop,
  };
}

/** Collects browser pageerrors, console.error logs, and unexpected 4xx/5xx responses. */
export function trackBrowserErrors(
  page: Page,
  serverUrl: string,
  options?: { ignoreStatusPaths?: RegExp[] },
): string[] {
  const failures: string[] = [];
  const ignorePatterns = options?.ignoreStatusPaths ?? [];
  page.on('pageerror', (err) => {
    failures.push(`pageerror: ${err.message}`);
  });
  page.on('response', (resp) => {
    if (!resp.url().startsWith(serverUrl) || resp.status() < 400) return;
    const path = resp.url().slice(serverUrl.length);
    if (ignorePatterns.some((re) => re.test(path))) return;
    failures.push(
      `HTTP ${resp.status()} ${resp.request().method()} ${resp.url()}`,
    );
  });
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    failures.push(`console.error: ${msg.text()}`);
  });
  return failures;
}

/** Parsed OpenAI Chat Completions request context passed to a mock responder. */
export interface MockOpenAIRequestContext {
  readonly requestIndex: number;
  readonly model: string;
  readonly messages: { role?: string; content?: unknown }[];
  readonly lastUserText: string;
  readonly hasToolOutput: boolean;
  readonly toolOutputs: string[];
}

/** Tool call emitted by {@link MockOpenAIServer}. */
export interface MockOpenAIToolCall {
  id: string;
  name: string;
  arguments: Record<string, unknown>;
}

/** Deterministic response plan emitted over OpenAI SSE by {@link MockOpenAIServer}. */
export interface MockOpenAIPlan {
  /** Optional non-200 HTTP error returned directly to exercise upstream failure translation. */
  httpError?: {
    status: number;
    body: unknown;
  };
  reasoning?: string;
  content?: string;
  toolCalls?: MockOpenAIToolCall[];
  usage?: {
    prompt_tokens: number;
    completion_tokens: number;
    total_tokens: number;
  };
  /** Optional gate awaited before emitting final content and `[DONE]` (for deterministic streaming holds). */
  beforeComplete?: () => Promise<void>;
}

/** Running local OpenAI-compatible SSE mock server bound to `127.0.0.1:0`. */
export interface MockOpenAIHandle {
  readonly url: string;
  readonly requestCount: () => number;
  stop(): Promise<void>;
}

function extractMessageText(content: unknown): string {
  if (typeof content === 'string') return content;
  if (Array.isArray(content)) {
    return content
      .map((part) => {
        if (typeof part === 'string') return part;
        if (
          part &&
          typeof part === 'object' &&
          'text' in part &&
          typeof (part as { text?: unknown }).text === 'string'
        ) {
          return (part as { text: string }).text;
        }
        return '';
      })
      .join('\n');
  }
  return '';
}

/**
 * Starts a local OpenAI-compatible SSE server bound to `127.0.0.1:0` so Go
 * `ello-server`'s Native harness executes real multi-turn loops, tool calls,
 * approvals, context tracking, and JSONL v4 persistence with zero external LLM calls.
 */
export async function startMockOpenAIServer(
  responder: (
    ctx: MockOpenAIRequestContext,
  ) => MockOpenAIPlan | Promise<MockOpenAIPlan>,
): Promise<MockOpenAIHandle> {
  let reqCount = 0;
  const server: Server = createServer((req, res) => {
    const reqUrl = req.url ?? '/';
    if (req.method === 'GET' && reqUrl.includes('/models')) {
      res.writeHead(404, { 'Content-Type': 'application/json' });
      res.end(
        JSON.stringify({ error: { message: 'models listing disabled' } }),
      );
      return;
    }
    const chunks: Buffer[] = [];
    req.on('data', (chunk: Buffer) => {
      chunks.push(chunk);
    });
    req.on('end', () => {
      void (async () => {
        try {
          reqCount += 1;
          const requestIndex = reqCount;
          let model = 'gpt-5.2';
          let messages: { role?: string; content?: unknown }[] = [];
          try {
            const parsed = JSON.parse(
              Buffer.concat(chunks).toString('utf8'),
            ) as {
              model?: string;
              messages?: { role?: string; content?: unknown }[];
            };
            if (typeof parsed.model === 'string' && parsed.model.length > 0) {
              model = parsed.model;
            }
            messages = parsed.messages ?? [];
          } catch {
            // Malformed payload falls back to empty messages.
          }

          const toolOutputs: string[] = [];
          let lastUserText = '';
          for (const msg of messages) {
            if (msg.role === 'tool') {
              toolOutputs.push(extractMessageText(msg.content));
            } else if (msg.role === 'user') {
              const text = extractMessageText(msg.content);
              if (text.trim().length > 0) {
                lastUserText = text;
              }
            }
          }

          const isResponseClosed = (): boolean =>
            res.writableEnded || res.destroyed;

          const plan = await responder({
            requestIndex,
            model,
            messages,
            lastUserText,
            hasToolOutput: toolOutputs.length > 0,
            toolOutputs,
          });

          if (isResponseClosed()) return;
          if (plan.httpError) {
            res.writeHead(plan.httpError.status, {
              'Content-Type': 'application/json; charset=utf-8',
            });
            res.end(JSON.stringify(plan.httpError.body));
            return;
          }
          res.writeHead(200, {
            'Content-Type': 'text/event-stream; charset=utf-8',
            'Cache-Control': 'no-cache',
            Connection: 'keep-alive',
          });

          const completionId = `chatcmpl-e2e-${requestIndex}`;
          const created = 1_760_000_000 + requestIndex;
          const writeChunk = (payload: unknown) => {
            if (isResponseClosed()) return;
            res.write(`data: ${JSON.stringify(payload)}\n\n`);
          };

          if (plan.reasoning) {
            writeChunk({
              id: completionId,
              object: 'chat.completion.chunk',
              created,
              model,
              choices: [
                {
                  index: 0,
                  delta: {
                    role: 'assistant',
                    reasoning_content: plan.reasoning,
                  },
                  finish_reason: null,
                },
              ],
            });
          }

          if (plan.beforeComplete) {
            await plan.beforeComplete();
            if (isResponseClosed()) return;
          }

          if (plan.toolCalls && plan.toolCalls.length > 0) {
            writeChunk({
              id: completionId,
              object: 'chat.completion.chunk',
              created,
              model,
              choices: [
                {
                  index: 0,
                  delta: {
                    role: 'assistant',
                    tool_calls: plan.toolCalls.map((tc, index) => ({
                      index,
                      id: tc.id,
                      type: 'function',
                      function: {
                        name: tc.name,
                        arguments: JSON.stringify(tc.arguments),
                      },
                    })),
                  },
                  finish_reason: null,
                },
              ],
            });
            writeChunk({
              id: completionId,
              object: 'chat.completion.chunk',
              created,
              model,
              choices: [{ index: 0, delta: {}, finish_reason: 'tool_calls' }],
              usage: plan.usage ?? {
                prompt_tokens: 1200,
                completion_tokens: 80,
                total_tokens: 1280,
              },
            });
          } else {
            writeChunk({
              id: completionId,
              object: 'chat.completion.chunk',
              created,
              model,
              choices: [
                {
                  index: 0,
                  delta: {
                    role: 'assistant',
                    content: plan.content ?? 'OK',
                  },
                  finish_reason: null,
                },
              ],
            });
            writeChunk({
              id: completionId,
              object: 'chat.completion.chunk',
              created,
              model,
              choices: [{ index: 0, delta: {}, finish_reason: 'stop' }],
              usage: plan.usage ?? {
                prompt_tokens: 1500,
                completion_tokens: 60,
                total_tokens: 1560,
              },
            });
          }

          if (!isResponseClosed()) {
            res.write('data: [DONE]\n\n');
            res.end();
          }
        } catch (err) {
          const message =
            err instanceof Error ? err.message : 'MockOpenAIServer error';
          if (!res.headersSent && !res.writableEnded && !res.destroyed) {
            res.writeHead(500, { 'Content-Type': 'application/json' });
            res.end(JSON.stringify({ error: { message } }));
          } else if (!res.writableEnded && !res.destroyed) {
            res.end();
          }
        }
      })();
    });
  });

  await new Promise<void>((resolveListen, rejectListen) => {
    server.once('error', rejectListen);
    server.listen(0, '127.0.0.1', () => {
      server.off('error', rejectListen);
      resolveListen();
    });
  });
  const addr = server.address() as AddressInfo;
  return {
    url: `http://127.0.0.1:${addr.port}/v1`,
    requestCount: () => reqCount,
    stop: async () => {
      server.closeAllConnections();
      await new Promise<void>((resolveClose) => {
        server.close(() => {
          resolveClose();
        });
      });
    },
  };
}

/** Default sample files seeded into a workspace directory for code-browser/search E2E tests. */
export const DEFAULT_WORKSPACE_FILES: Record<string, string> = {
  'README.md':
    '# Ello E2E Workspace\n\nDeterministic repository for Playwright E2E.\n',
  'src/__init__.py':
    '"""Top-level workspace package for depth-3 tree mention tests."""\n',
  'python/ello/agents/__init__.py': [
    '"""Agent catalog & permission filtering."""',
    'from .permissions import PermissionMode, SAFE_READ_TOOLS',
    '',
    'class AgentCatalog:',
    '    @staticmethod',
    '    def resolve(mode: PermissionMode):',
    '        return SAFE_READ_TOOLS if mode == PermissionMode.ASK else []',
    '',
  ].join('\n'),
  'python/ello/agents/permissions.py': [
    '"""Permission modes and tool allowlists."""',
    'from enum import Enum',
    '',
    'class PermissionMode(str, Enum):',
    '    ASK = "ask"',
    '    DEFAULT = "accept_edits"',
    '    TURBO = "full_access"',
    '',
    'SAFE_READ_TOOLS = frozenset({"read", "glob", "grep"})',
    'WRITE_TOOLS = frozenset({"write", "edit", "bash"})',
    '',
    'def requires_approval(tool: str, mode: PermissionMode) -> bool:',
    '    if mode == PermissionMode.TURBO:',
    '        return False',
    '    if mode == PermissionMode.ASK:',
    '        return tool not in SAFE_READ_TOOLS',
    '    return tool in WRITE_TOOLS',
    '',
  ].join('\n'),
};

/** Seeded IDs returned by {@link seedStandardWorkspace}. */
export interface SeededWorkspace {
  projectId: string;
  worktreeId: string;
  devLead: { id: string; homeSessionId: string };
  researcher: { id: string; homeSessionId: string };
  dailyBrief?: { id: string; homeSessionId: string };
  qaWatch?: { id: string; homeSessionId: string };
  aclSessionId?: string;
  wt5SessionId?: string;
}

/**
 * Seeds real projects, worktrees, Bots, and sessions on a live Go `ello-server`
 * through its public HTTP APIs.
 */
export async function seedStandardWorkspace(
  server: GoServerHandle,
  options: {
    includeDailyBrief?: boolean;
    includeQaWatch?: boolean;
    createAclSession?: boolean;
    createWt5Session?: boolean;
    devLeadPermissionMode?: 'ask' | 'accept_edits' | 'plan' | 'full_access';
    devLeadModel?: string;
  } = {},
): Promise<SeededWorkspace> {
  const projResp = await server.apiJson('POST', '/v1/projects', {
    name: 'ello-e2e-workspace',
    root_path: server.workDir,
  });
  if (projResp.status !== 201) {
    throw new Error(
      `POST /v1/projects failed (${projResp.status}): ${JSON.stringify(projResp.data)}`,
    );
  }
  const projectId = (projResp.data as { id: string }).id;

  const wtResp = await server.apiJson(
    'GET',
    `/v1/projects/${projectId}/worktrees`,
  );
  const worktreeId = (wtResp.data as { items?: { id: string }[] }).items?.[0]
    ?.id;
  if (wtResp.status !== 200 || !worktreeId) {
    throw new Error(
      `GET worktrees failed (${wtResp.status}): ${JSON.stringify(wtResp.data)}`,
    );
  }

  const createBot = async (payload: Record<string, unknown>) => {
    const resp = await server.apiJson('POST', '/v1/bots', payload);
    if (resp.status !== 201) {
      throw new Error(
        `POST /v1/bots failed (${resp.status}): ${JSON.stringify(resp.data)}`,
      );
    }
    const created = resp.data as { id: string; home_session_id?: string };
    return {
      id: created.id,
      homeSessionId: created.home_session_id ?? '',
    };
  };

  const devLead = await createBot({
    name: 'Dev Lead',
    role: 'Full-stack lead engineer',
    default_harness_id: 'native',
    default_model: options.devLeadModel ?? 'openai',
    default_permission_mode: options.devLeadPermissionMode ?? 'accept_edits',
    project_ids: [projectId],
  });

  const researcher = await createBot({
    name: 'Researcher',
    role: 'Architecture & codebase researcher',
    default_harness_id: 'native',
    default_model: options.devLeadModel ?? 'openai',
    default_permission_mode: 'accept_edits',
    project_ids: [projectId],
  });

  const dailyBrief = options.includeDailyBrief
    ? await createBot({
        name: 'Daily Brief',
        role: 'Daily technical digest',
        default_harness_id: 'native',
        default_model: options.devLeadModel ?? 'openai',
        default_permission_mode: 'accept_edits',
      })
    : undefined;

  const qaWatch = options.includeQaWatch
    ? await createBot({
        name: 'QA Watch',
        role: 'Release quality monitor',
        default_harness_id: 'native',
        default_model: options.devLeadModel ?? 'openai',
        default_permission_mode: 'accept_edits',
        paused: true,
      })
    : undefined;

  let aclSessionId: string | undefined;
  if (options.createAclSession) {
    const sessResp = await server.apiJson('POST', '/v1/sessions', {
      bot_id: devLead.id,
      session_kind: 'project',
      project_id: projectId,
      worktree_id: worktreeId,
      harness_id: 'native',
      title: 'AgentCatalog 权限审查',
    });
    if (sessResp.status !== 201) {
      throw new Error(
        `POST /v1/sessions (acl) failed (${sessResp.status}): ${JSON.stringify(sessResp.data)}`,
      );
    }
    aclSessionId = (sessResp.data as { id: string }).id;
  }

  let wt5SessionId: string | undefined;
  if (options.createWt5Session) {
    const sessResp = await server.apiJson('POST', '/v1/sessions', {
      bot_id: devLead.id,
      session_kind: 'project',
      project_id: projectId,
      worktree_id: worktreeId,
      harness_id: 'native',
      title: 'wt-5-connectors',
    });
    if (sessResp.status !== 201) {
      throw new Error(
        `POST /v1/sessions (wt5) failed (${sessResp.status}): ${JSON.stringify(sessResp.data)}`,
      );
    }
    wt5SessionId = (sessResp.data as { id: string }).id;
  }

  return {
    projectId,
    worktreeId,
    devLead,
    researcher,
    dailyBrief,
    qaWatch,
    aclSessionId,
    wt5SessionId,
  };
}
