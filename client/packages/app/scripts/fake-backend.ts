/**
 * 开发与冒烟模拟服务：把 `src/testing/fake-backend.ts` 挂到 http://127.0.0.1:8765，
 * 完整支持：
 * - 全部 OpenAPI 控制面 REST 路由
 * - Global Delta SSE（`GET /v1/events/stream`）与 Per-Session Multiplexed SSE（`GET /v1/sessions/{sid}/stream`）
 * - RFC 6455 PTY WebSocket（`WS /v1/terminals/{tid}/ws?ticket=...`）
 *
 *   pnpm --filter @ello/app fake-backend
 */
import { createHash } from 'node:crypto';
import {
  createServer,
  type IncomingMessage,
  type ServerResponse,
} from 'node:http';
import type { Duplex } from 'node:stream';

import { createMockZshSession } from '../src/features/workspace-panel/model/mock-zsh.ts';
import {
  FakeBackend,
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
  type FakeRequest,
} from '../src/testing/fake-backend.ts';

const rawPort = process.env.FAKE_BACKEND_PORT?.trim();
const PORT = rawPort ? Number(rawPort) : 8765;
if (!Number.isInteger(PORT) || PORT < 0 || PORT > 65535) {
  throw new Error(
    `FAKE_BACKEND_PORT 必须为 0 到 65535 之间的整数，当前为：${String(process.env.FAKE_BACKEND_PORT)}`,
  );
}
let boundPort = PORT;
const DEV_TOKEN = 'dev-token';
const TOKEN = process.env.FAKE_BACKEND_TOKEN || DEV_TOKEN;
const STEP_MS = Number(process.env.FAKE_BACKEND_STEP_MS ?? 400);
const CHAR_MS = Number(process.env.FAKE_BACKEND_CHAR_MS ?? 25);
const HEARTBEAT_MS = 15_000;
const MAX_BODY_BYTES = 25 * 1024 * 1024;

const ORIGINS = new Set([
  'http://127.0.0.1:5173',
  'http://localhost:5173',
  ...extraOrigins(process.env.FAKE_BACKEND_CORS_ORIGINS),
]);

function extraOrigins(raw: string | undefined): string[] {
  if (!raw) return [];
  return raw
    .split(',')
    .map((origin) => origin.trim())
    .filter(Boolean)
    .map((origin) => {
      if (!/^https?:\/\/[^\s/]+$/.test(origin)) {
        throw new Error(`FAKE_BACKEND_CORS_ORIGINS 里的来源不合法：${origin}`);
      }
      return origin;
    });
}

let seedClock: number | null = null;
const now = () => {
  if (seedClock === null) return new Date();
  seedClock += 1000;
  return new Date(seedClock);
};
const ago = (minutes: number) => Date.now() - minutes * 60_000;

const pendingBtwApprovals = new Map<
  string,
  { sessionId: string; runId: string }
>();

const backend = new FakeBackend({
  token: TOKEN,
  now,
  onMessage: (sessionId, text) => {
    schedule(sessionId, text);
  },
  onInboxResolve: (item, body) => {
    const pending = pendingBtwApprovals.get(item.id);
    if (!pending) return;
    pendingBtwApprovals.delete(item.id);
    const allowed = body.kind === 'cmd' && body.decision === 'allow';
    const text = allowed
      ? '已执行你批准的检查命令：tests/test_agents.py 42 passed in 0.84s。'
      : '已取消执行该命令，不会改动工作区文件。';
    void (async () => {
      await streamText(pending.sessionId, 'text.delta', text);
      backend.appendItem(
        pending.sessionId,
        {
          type: 'message',
          role: 'assistant',
          content: [{ type: 'output_text', text }],
        },
        { run_id: pending.runId },
      );
      backend.endRun(pending.sessionId, 'completed');
    })();
  },
});

// ---- 模拟流式回复 ----

const running = new Set<string>();
const pause = (ms = STEP_MS) =>
  new Promise<void>((resolve) => setTimeout(resolve, ms));

async function streamText(
  sessionId: string,
  event: 'text.delta' | 'thinking.delta',
  text: string,
): Promise<void> {
  const chars = Array.from(text);
  for (let i = 0; i < chars.length;) {
    const chunk = chars.slice(i, i + 4).join('');
    i += 4;
    backend.emitSessionEvent(sessionId, event, { delta: chunk });
    await pause(CHAR_MS);
  }
}

function schedule(sessionId: string, userText: string): void {
  if (running.has(sessionId)) return;
  running.add(sessionId);
  void fakeRun(sessionId, userText).finally(() => {
    running.delete(sessionId);
  });
}

async function fakeRun(sessionId: string, userText: string): Promise<void> {
  await pause(Math.min(120, STEP_MS));
  const runId = backend.startRun(sessionId);
  const session = backend.session(sessionId);
  if (session && !session.title && userText) {
    backend.setTitle(sessionId, Array.from(userText).slice(0, 24).join(''));
  }

  // `btw` 旁路会话专用行为：支持内联审批与纯净 KV-Cache 旁路推演
  if (session?.session_kind === 'btw') {
    if (/pytest|运行测试|bash/i.test(userText)) {
      const aprId = `apr_btw_${Date.now().toString(36)}`;
      const stamp = backend.stamp();
      backend.inbox.unshift({
        id: aprId,
        kind: 'cmd',
        bot_id: session.bot_id,
        session_id: sessionId,
        run_id: runId,
        state: 'pending',
        outcome: null,
        title: '在旁路会话中运行 pytest',
        summary: userText,
        payload: {
          tool: 'bash',
          command: 'pytest tests/test_agents.py',
          cwd: '~/code/ello',
        },
        resolution: null,
        decided_via: null,
        revision: 1,
        created_at: stamp,
        resolved_at: null,
        expires_at: null,
      });
      pendingBtwApprovals.set(aprId, { sessionId, runId });
      backend.emitSessionEvent(
        sessionId,
        'approval.requested',
        {
          inbox_item_id: aprId,
          tool: 'bash',
          command: 'pytest tests/test_agents.py',
          summary: userText,
        },
        runId,
      );
      return;
    }
    const sideReply = `针对「${userText || '顺便一问'}」的旁路分析完成：主对话历史与前缀 KV Cache 保持纯净，你可以直接回并主对话或转正为独立会话。`;
    await streamText(sessionId, 'text.delta', sideReply);
    backend.appendItem(
      sessionId,
      {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: sideReply }],
      },
      { run_id: runId },
    );
    backend.endRun(sessionId, 'completed');
    return;
  }

  const stillActive = () =>
    backend.session(sessionId)?.active_run?.id === runId;

  const thought = '正在检查相关代码与约束，准备给出简洁回复。';
  await streamText(sessionId, 'thinking.delta', thought);
  if (!stillActive()) return;
  backend.appendItem(
    sessionId,
    {
      type: 'reasoning',
      id: `rs_${Date.now()}`,
      summary: [{ type: 'summary_text', text: thought }],
    },
    { run_id: runId },
  );
  await pause();
  if (!stillActive()) return;

  const callId = `call_${Date.now()}`;
  backend.emitSessionEvent(
    sessionId,
    'tool.started',
    {
      call_id: callId,
      name: 'read',
      arguments: { path: 'python/ello/agents/__init__.py' },
    },
    runId,
  );
  backend.appendItem(
    sessionId,
    {
      type: 'function_call',
      call_id: callId,
      name: 'read',
      arguments: JSON.stringify({ path: 'python/ello/agents/__init__.py' }),
    },
    { run_id: runId },
  );
  await pause();
  if (!stillActive()) return;
  backend.appendItem(
    sessionId,
    {
      type: 'function_call_output',
      call_id: callId,
      output: 'AgentCatalog.resolve() 已校验 PermissionMode 白名单。',
    },
    { run_id: runId, outcome: 'success' },
  );
  backend.emitSessionEvent(
    sessionId,
    'tool.finished',
    { call_id: callId, outcome: 'success' },
    runId,
  );
  await pause();
  if (!stillActive()) return;

  const reply = `已收到：「${userText || '继续'}」。检查了 \`python/ello/agents/__init__.py\`，\`AgentCatalog.resolve()\` 与权限白名单均正常。`;
  await streamText(sessionId, 'text.delta', reply);
  if (!stillActive()) return;
  backend.appendItem(
    sessionId,
    {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: reply }],
    },
    { run_id: runId },
  );
  await pause();
  if (!stillActive()) return;
  backend.endRun(sessionId, 'completed');
}

// ---- 种子会话（与 E2E & Storybook 视觉基线对齐） ----

function seedSessions(): void {
  seedClock = ago(180);

  // 1. 4 位 Bot 的 Home Chat
  backend.addSession({
    id: 'home-dev-lead',
    bot_id: SEED_BOT_IDS.devLead,
    bot_name: 'dev-lead',
    session_kind: 'home',
    title: '@dev-lead',
  });
  backend.memoryTidyRuns[SEED_BOT_IDS.devLead] = [
    {
      id: 'tidy_seed_1',
      bot_id: SEED_BOT_IDS.devLead,
      status: 'completed',
      sessions_scanned: 9,
      duration_ms: 3800,
      changes_count: 3,
      created_at: new Date(ago(45)).toISOString(),
      snapshot_dir: 'snapshots/tidy_seed_1',
      undone_at: null,
      diff_summary: {
        adds: ['memory://dev-lead/pr-policy'],
        updates: [
          {
            uri: 'memory://dev-lead/test-env',
            before_rev: 'rev-1',
            after_rev: 'rev-2',
          },
        ],
        deletes: ['memory://dev-lead/legacy-note'],
        skipped: [
          {
            uri: 'memory://dev-lead/manual-rules',
            reason_code: 'manual',
          },
        ],
        memory_md_diff: '+ [pr-policy] PR 默认合入 master 并需通过全量门禁',
      },
    },
  ];
  backend.appendOwnerMessage('home-dev-lead', '今天有哪些待处理的 PR？');
  backend.appendItem('home-dev-lead', {
    type: 'message',
    role: 'assistant',
    content: [
      {
        type: 'output_text',
        text: '目前有 #128 `refactor/5-connectors` 等待确认权限过滤改动，两项 pytest 检查已通过。',
      },
    ],
  });

  backend.addSession({
    id: 'home-daily-brief',
    bot_id: SEED_BOT_IDS.dailyBrief,
    bot_name: 'daily-brief',
    session_kind: 'home',
    title: '@daily-brief',
  });

  backend.addSession({
    id: 'home-researcher',
    bot_id: SEED_BOT_IDS.researcher,
    bot_name: 'researcher',
    session_kind: 'home',
    title: '@researcher',
  });

  backend.addSession({
    id: 'home-qa-watch',
    bot_id: SEED_BOT_IDS.qaWatch,
    bot_name: 'qa-watch',
    session_kind: 'home',
    title: '@qa-watch',
  });

  // 2. 项目会话：AgentCatalog 权限审查（s-acl）
  seedClock = ago(35);
  backend.addSession({
    id: 's-acl',
    bot_id: SEED_BOT_IDS.devLead,
    bot_name: 'dev-lead',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: SEED_WORKTREE_IDS.elloMain,
    branch: 'master',
    session_kind: 'project',
    title: 'AgentCatalog 权限审查',
    pinned: true,
    context: {
      tokens: 69_200,
      prev_tokens: 61_000,
      window: 200_000,
      breakdown: {
        precision: 'exact',
        system_prompt: 9_400,
        system_tools: 7_200,
        skills: 3_100,
        memory_files: 4_100,
        messages: 45_400,
        autocompact_buffer: 6_600,
        free_space: 124_200,
      },
    },
  });
  const aclRun = backend.startRun('s-acl', 'run_acl_seed');
  backend.appendOwnerMessage(
    's-acl',
    'AgentCatalog 现在任何 Bot 都能读到别人的工具配置，帮我审查 python/ello/agents/__init__.py 和权限白名单实现。',
  );
  backend.appendItem(
    's-acl',
    {
      type: 'reasoning',
      id: 'rs_acl_1',
      summary: [
        {
          type: 'summary_text',
          text: '核对 AgentCatalog.resolve() 与 Permission.for_mode() 在 ASK / DEFAULT / TURBO 三档下的行为边界。',
        },
      ],
    },
    { run_id: aclRun },
  );
  backend.appendItem(
    's-acl',
    {
      type: 'function_call',
      call_id: 'call_acl_read',
      name: 'read',
      arguments: JSON.stringify({ path: 'python/ello/agents/__init__.py' }),
    },
    { run_id: aclRun },
  );
  backend.appendItem(
    's-acl',
    {
      type: 'function_call_output',
      call_id: 'call_acl_read',
      output: 'Read 54 lines from python/ello/agents/__init__.py',
    },
    { run_id: aclRun, outcome: 'success' },
  );
  backend.appendItem(
    's-acl',
    {
      type: 'function_call',
      call_id: 'call_acl_bash',
      name: 'bash',
      arguments: JSON.stringify({ command: 'pytest tests/test_agents.py' }),
    },
    { run_id: aclRun },
  );
  backend.appendItem(
    's-acl',
    {
      type: 'function_call_output',
      call_id: 'call_acl_bash',
      output:
        'tests/test_agents.py .......................................... [100%]\n42 passed in 2.94s',
    },
    { run_id: aclRun, outcome: 'success' },
  );
  backend.appendItem(
    's-acl',
    {
      type: 'message',
      role: 'assistant',
      content: [
        {
          type: 'output_text',
          text: '已审查 `python/ello/agents/__init__.py`：\n\n1. `AgentCatalog.resolve()` 已按 `Permission.for_mode(mode)` 显式过滤工具列表；\n2. `ASK` 模式下仅放行 `SAFE_READ_TOOLS`，写操作与终端需经审批；\n3. 建议补充边界单测验证 `requires_approval()` 在 `PermissionMode.DEFAULT` 下覆盖全部 `WRITE_TOOLS`。',
        },
      ],
    },
    { run_id: aclRun },
  );
  backend.endRun('s-acl', 'completed');

  // 3. 项目会话：wt-5-connectors（s-wt5）
  seedClock = ago(15);
  backend.addSession({
    id: 's-wt5',
    bot_id: SEED_BOT_IDS.devLead,
    bot_name: 'dev-lead',
    project_id: SEED_PROJECT_IDS.ello,
    worktree_id: SEED_WORKTREE_IDS.elloConnectors,
    branch: 'refactor/5-connectors',
    session_kind: 'project',
    title: 'wt-5-connectors',
  });
  backend.appendOwnerMessage(
    's-wt5',
    '把 OneBot v11 连接器拆分到独立模块并跑通测试。',
  );
  backend.appendItem('s-wt5', {
    type: 'message',
    role: 'assistant',
    content: [
      {
        type: 'output_text',
        text: '已拆分 `python/ello/connectors/onebot.py`，正向/反向 WS 双模式单测全部通过（24 passed）。',
      },
    ],
  });

  seedClock = null;
}

seedSessions();

// ---- RFC 6455 轻量 PTY WebSocket 模拟（服务 TerminalTab `WS /v1/terminals/{tid}/ws`） ----

function encodeWsTextFrame(payload: string): Buffer {
  const data = Buffer.from(payload, 'utf8');
  const len = data.length;
  if (len < 126) {
    const frame = Buffer.allocUnsafe(2 + len);
    frame[0] = 0x81;
    frame[1] = len;
    data.copy(frame, 2);
    return frame;
  }
  if (len < 65536) {
    const frame = Buffer.allocUnsafe(4 + len);
    frame[0] = 0x81;
    frame[1] = 126;
    frame.writeUInt16BE(len, 2);
    data.copy(frame, 4);
    return frame;
  }
  const frame = Buffer.allocUnsafe(10 + len);
  frame[0] = 0x81;
  frame[1] = 127;
  frame.writeBigUInt64BE(BigInt(len), 2);
  data.copy(frame, 10);
  return frame;
}

function decodeWsFrames(buf: Buffer): {
  messages: string[];
  rest: Buffer;
  closed: boolean;
} {
  const messages: string[] = [];
  let offset = 0;
  let closed = false;
  while (offset + 2 <= buf.length) {
    const b0 = buf.at(offset) ?? 0;
    const b1 = buf.at(offset + 1) ?? 0;
    const opcode = b0 & 0x0f;
    const masked = (b1 & 0x80) !== 0;
    let payloadLen = b1 & 0x7f;
    let headerLen = 2;
    if (payloadLen === 126) {
      if (offset + 4 > buf.length) break;
      payloadLen = buf.readUInt16BE(offset + 2);
      headerLen = 4;
    } else if (payloadLen === 127) {
      if (offset + 10 > buf.length) break;
      payloadLen = Number(buf.readBigUInt64BE(offset + 2));
      headerLen = 10;
    }
    const maskLen = masked ? 4 : 0;
    const totalLen = headerLen + maskLen + payloadLen;
    if (offset + totalLen > buf.length) break;

    if (opcode === 0x8) {
      closed = true;
      offset += totalLen;
      break;
    }
    const payloadStart = offset + headerLen + maskLen;
    const payload = Buffer.allocUnsafe(payloadLen);
    if (masked) {
      const mask = buf.subarray(offset + headerLen, offset + headerLen + 4);
      for (let i = 0; i < payloadLen; i += 1) {
        payload[i] = (buf.at(payloadStart + i) ?? 0) ^ (mask.at(i % 4) ?? 0);
      }
    } else {
      buf.copy(payload, 0, payloadStart, payloadStart + payloadLen);
    }
    if (opcode === 0x1 || opcode === 0x2) {
      messages.push(payload.toString('utf8'));
    }
    offset += totalLen;
  }
  return { messages, rest: buf.subarray(offset), closed };
}

const wsSockets = new Set<Duplex>();

function handleTerminalWsUpgrade(req: IncomingMessage, socket: Duplex): void {
  const key = req.headers['sec-websocket-key'];
  if (!key) {
    socket.destroy();
    return;
  }
  wsSockets.add(socket);

  const accept = createHash('sha1')
    .update(`${key}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`)
    .digest('base64');
  socket.write(
    [
      'HTTP/1.1 101 Switching Protocols',
      'Upgrade: websocket',
      'Connection: Upgrade',
      `Sec-WebSocket-Accept: ${accept}`,
      '',
      '',
    ].join('\r\n'),
  );

  const sendFrame = (payload: Record<string, unknown>) => {
    if (socket.destroyed || !socket.writable) return;
    socket.write(encodeWsTextFrame(JSON.stringify(payload)));
  };

  const zsh = createMockZshSession({
    cwd: '~/code/ello',
    branch: 'dev',
    onOutput: (chunk) => {
      sendFrame({ type: 'output', data: chunk });
    },
    onActiveProcessChange: (active, label) => {
      sendFrame({ type: 'process', active, label });
    },
    onExit: (code) => {
      sendFrame({ type: 'exit', code });
    },
  });

  socket.on('close', () => {
    wsSockets.delete(socket);
    zsh.dispose();
  });

  // Send initial zsh prompt
  zsh.writePrompt(false);

  let buf: Buffer = Buffer.alloc(0);

  socket.on('data', (chunk: Buffer) => {
    buf = Buffer.concat([buf, chunk]);
    const { messages, rest, closed } = decodeWsFrames(buf);
    buf = rest;
    if (closed) {
      zsh.dispose();
      socket.end();
      return;
    }
    for (const msg of messages) {
      let parsed: { type?: string; data?: string; signal?: string };
      try {
        parsed = JSON.parse(msg) as {
          type?: string;
          data?: string;
          signal?: string;
        };
      } catch {
        parsed = { type: 'input', data: msg };
      }
      if (parsed.type === 'signal' && parsed.signal === 'SIGINT') {
        zsh.interrupt();
        continue;
      }
      if (parsed.type === 'input' && typeof parsed.data === 'string') {
        zsh.feed(parsed.data);
      }
    }
  });
}

// ---- HTTP Server ----

function cors(request: IncomingMessage, response: ServerResponse): void {
  const origin = request.headers.origin;
  if (!origin || !ORIGINS.has(origin)) return;
  response.setHeader('Access-Control-Allow-Origin', origin);
  response.setHeader('Vary', 'Origin');
  response.setHeader(
    'Access-Control-Allow-Methods',
    'GET, POST, PATCH, PUT, DELETE, OPTIONS',
  );
  response.setHeader(
    'Access-Control-Allow-Headers',
    'Authorization, Content-Type, Idempotency-Key, Last-Event-ID',
  );
  response.setHeader('Access-Control-Max-Age', '600');
}

class BodyTooLarge extends Error {}

async function readBody(request: IncomingMessage): Promise<unknown> {
  const declared = Number(request.headers['content-length'] ?? 0);
  if (declared > MAX_BODY_BYTES) throw new BodyTooLarge();
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of request) {
    size += (chunk as Buffer).length;
    if (size > MAX_BODY_BYTES) throw new BodyTooLarge();
    chunks.push(chunk as Buffer);
  }
  if (!chunks.length) return null;
  try {
    return JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    return null;
  }
}

function sendError(
  response: ServerResponse,
  status: number,
  code: string,
  message: string,
): void {
  response.statusCode = status;
  response.setHeader('Content-Type', 'application/json; charset=utf-8');
  response.end(JSON.stringify({ error: { code, message, details: {} } }));
}

async function pipeStream(
  result: Response,
  response: ServerResponse,
  signal: AbortSignal,
): Promise<void> {
  const body = result.body;
  if (!body) {
    response.end();
    return;
  }
  const reader = body.getReader();
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!response.write(Buffer.from(value))) {
        await new Promise((resolve) => response.once('drain', resolve));
      }
    }
    response.end();
  } catch {
    if (!signal.aborted) response.destroy();
  }
}

const server = createServer((request, response) => {
  void (async () => {
    cors(request, response);
    if (request.method === 'OPTIONS') {
      response.statusCode = 204;
      response.end();
      return;
    }
    const url = new URL(request.url ?? '/', `http://127.0.0.1:${boundPort}`);
    const controller = new AbortController();
    response.on('close', () => {
      controller.abort();
    });
    let body: unknown;
    try {
      body = await readBody(request);
    } catch (error) {
      if (!(error instanceof BodyTooLarge)) throw error;
      response.setHeader('Connection', 'close');
      sendError(response, 413, 'A0004', 'Request body too large');
      request.destroy();
      return;
    }

    const headers: Record<string, string> = {};
    for (const [k, v] of Object.entries(request.headers)) {
      if (typeof v === 'string') headers[k.toLowerCase()] = v;
    }

    const fake: FakeRequest = {
      method: (request.method ?? 'GET').toUpperCase(),
      path: url.pathname,
      query: url.searchParams,
      body,
      authorization: request.headers.authorization ?? null,
      headers,
    };

    try {
      const result = await backend.handle(fake, controller.signal);
      response.statusCode = result.status;
      result.headers.forEach((value, key) => response.setHeader(key, value));
      if (result.headers.get('Content-Type')?.startsWith('text/event-stream')) {
        response.flushHeaders();
        await pipeStream(result, response, controller.signal);
        return;
      }
      response.end(Buffer.from(await result.arrayBuffer()));
    } catch (error) {
      if (controller.signal.aborted) return;
      sendError(response, 500, 'A0001', 'Internal error');
      console.error(error);
    }
  })();
});

server.on('upgrade', (req, socket) => {
  const url = new URL(req.url ?? '/', `http://127.0.0.1:${boundPort}`);
  if (/^\/v1\/terminals\/[^/]+\/ws$/.test(url.pathname)) {
    handleTerminalWsUpgrade(req, socket);
    return;
  }
  socket.destroy();
});

server.listen(PORT, '127.0.0.1', () => {
  const addr = server.address();
  if (addr && typeof addr !== 'string') {
    boundPort = addr.port;
  }
  const baseUrl = `http://127.0.0.1:${boundPort}`;
  const shown =
    TOKEN === DEV_TOKEN ? DEV_TOKEN : '（FAKE_BACKEND_TOKEN 里的值）';
  console.log(`READY ${baseUrl}`);
  console.log(`模拟服务：${baseUrl}  Token：${shown}`);
});

const heartbeat = setInterval(() => {
  backend.heartbeat();
}, HEARTBEAT_MS);

const shutdown = () => {
  clearInterval(heartbeat);
  for (const sock of wsSockets) {
    sock.destroy();
  }
  wsSockets.clear();
  server.close(() => process.exit(0));
  server.closeAllConnections();
  setTimeout(() => process.exit(0), 200).unref();
};
process.on('SIGINT', shutdown);
process.on('SIGTERM', shutdown);
