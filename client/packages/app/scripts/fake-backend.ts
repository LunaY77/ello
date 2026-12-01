/**
 * 开发用的模拟服务：把 `src/testing/fake-backend.ts` 挂到 http://127.0.0.1:8765，带几份示例会话；
 * 发一条消息就开始一次分步的模拟任务（开始、读到消息、思考、调用工具、回答、结束，每步隔一会儿）。
 * 思考和回答先经流式输出（`/v1/sessions/{id}/stream`）一小段一小段地吐出，再写进记录、发 `end`。
 *
 *   pnpm --filter @ello/app fake-backend
 *
 * 环境变量：FAKE_BACKEND_PORT（缺省 8765）、FAKE_BACKEND_TOKEN（缺省 dev-token）、
 * FAKE_BACKEND_STEP_MS（假运行每步的间隔，缺省 1200）、FAKE_BACKEND_CHAR_MS（逐字输出时每小段的间隔，
 * 缺省 40）、FAKE_BACKEND_CORS_ORIGINS（逗号分隔，
 * 在契约缺省的来源之外追加放行的来源，例如冒烟测试的 http://127.0.0.1:4199）。
 * FAKE_BACKEND_SCENARIO 选一个服务状态的场景（见下面的 SCENARIOS），任务中也可以用
 * `POST /__fake/scenario {"name": "…"}`（带 Bearer token）切换。
 * 数据只在内存里，进程退出就没了；重启后示例会话按同样的顺序重建。
 */
import {
  createServer,
  type IncomingMessage,
  type ServerResponse,
} from 'node:http';

import type { ItemMeta, ResponseItem } from '../src/lib/api/types.ts';
import {
  brokenModels,
  FakeBackend,
  healthyModels,
  type FakeRequest,
} from '../src/testing/fake-backend.ts';

const PORT = Number(process.env.FAKE_BACKEND_PORT ?? 8765);
const DEV_TOKEN = 'dev-token';
const TOKEN = process.env.FAKE_BACKEND_TOKEN || DEV_TOKEN;
const STEP_MS = Number(process.env.FAKE_BACKEND_STEP_MS ?? 1200);
const CHAR_MS = Number(process.env.FAKE_BACKEND_CHAR_MS ?? 40);
/** 契约 §10.10：没有事件时每 15 秒一行保活注释。 */
const HEARTBEAT_MS = 15_000;
/** 契约里的请求体上限，超过返回 413 `A0004`。 */
const MAX_BODY_BYTES = 25 * 1024 * 1024;
/** 服务 `[api] cors_origins` 的缺省值，加上 FAKE_BACKEND_CORS_ORIGINS 里显式追加的来源。 */
const ORIGINS = new Set([
  'tauri://localhost',
  'http://tauri.localhost',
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
      if (!/^https?:\/\/[^\s/]+$/.test(origin))
        throw new Error(`FAKE_BACKEND_CORS_ORIGINS 里的来源不合法：${origin}`);
      return origin;
    });
}

// 播种示例数据时用一个手动的时钟，之后用真实时间。
let seedClock: number | null = null;
const now = () => {
  if (seedClock === null) return new Date();
  seedClock += 1000;
  return new Date(seedClock);
};
const ago = (minutes: number) => Date.now() - minutes * 60_000;

const backend = new FakeBackend({
  token: TOKEN,
  now,
  waitTimer: (ms, wake) => {
    const timer = setTimeout(wake, ms);
    return () => {
      clearTimeout(timer);
    };
  },
  onMessage: (sessionId) => {
    schedule(sessionId);
  },
});

// ---- 服务状态的场景（设置里的“服务状态”“模型配置”页和状态区用） ----

/** 场景名到它要摆出的状态；缺省的 `seeded` 保留示例数据里为演示“需要处理的消息”放的两行，`normal` 是全部正常。 */
const SCENARIOS = {
  seeded: '示例数据原样：待发送队列里有一条失败、一条不确定，所以服务状态异常',
  normal: '一切正常',
  'model-error': '模型文件不存在或不合法',
  'feishu-down': '飞书渠道启用了但没连上',
  'qq-down': 'QQ 渠道启用了但没连上',
  'dead-outbox': '有一条发送失败的消息和一条不确定是否送达的消息',
  degraded: '以上全部同时出现',
} as const;
type Scenario = keyof typeof SCENARIOS;

const isScenario = (name: unknown): name is Scenario =>
  typeof name === 'string' && name in SCENARIOS;

let scenarioRows: number[] = [];

function applyScenario(name: Scenario): void {
  const all = name === 'degraded';
  backend.setModelSource(
    all || name === 'model-error' ? brokenModels() : healthyModels(),
  );
  backend.feishu =
    all || name === 'feishu-down'
      ? { enabled: true, connected: false, error: 'WebSocket 连接被拒绝' }
      : null;
  backend.qq =
    name === 'qq-down'
      ? { enabled: true, connected: false, error: 'reconnecting' }
      : null;
  // 示例数据和上一个场景留下的发送问题都收回去（改成已发出），再按这个场景摆。
  for (const id of new Set([...scenarioRows, ...backend.problemOutboxIds()]))
    backend.updateOutbox(id, { status: 'sent' });
  scenarioRows = [];
  if (all || name === 'dead-outbox') {
    const session = backend.firstSessionId();
    if (session) {
      scenarioRows = [
        backend.addOutbox({
          session_id: session,
          kind: 'message',
          channel: 'feishu',
          status: 'dead',
          error: '飞书返回 99991663：token 过期',
          text: '这条发给飞书的消息没有发出去。',
        }).id,
        backend.addOutbox({
          session_id: session,
          kind: 'message',
          channel: 'feishu',
          status: 'uncertain',
          text: '这条发给飞书的消息不确定对方收没收到。',
        }).id,
      ];
    }
  }
  backend.healthChanged();
}

/** 示例里再放一个自定义的 Agent，其余三个内置的由模拟后端自带。 */
function seedOwnerAgent(): void {
  backend.agents.push({
    name: 'reviewer',
    description: '只读地审查代码改动，给出意见，不修改文件',
    harness: 'native',
    boundary: 'workspace',
    grants: ['/Users/owner/Documents/notes'],
    model: 'primary',
    resolved_model: 'demo-model',
    tools: [
      'read',
      'glob',
      'grep',
      'bash',
      'skill',
      'memory_read',
      'memory_search',
    ],
    delegable: true,
    origin: 'user',
    path: '/Users/owner/.ello/agents/reviewer.md',
  });
}

// ---- 分步的假运行 ----

const running = new Set<string>();

/** 一条用户消息到了：没有任务就开始一次；任务执行中就并入当前任务，不再另起第二个 run。 */
function schedule(sessionId: string): void {
  if (running.has(sessionId)) return;
  if (backend.session(sessionId)?.running_run_id) {
    backend.deliver(sessionId);
    return;
  }
  running.add(sessionId);
  void fakeRun(sessionId).finally(() => {
    running.delete(sessionId);
    // 运行结束前又来了消息：再跑一次。
    if (backend.events(sessionId).some((event) => !event.delivered))
      schedule(sessionId);
  });
}

const pause = (ms = STEP_MS) =>
  new Promise((resolve) => setTimeout(resolve, ms));

/** 把一段文字按 1 到 4 个字一小段地经流式输出吐出去。 */
async function streamOut(
  sessionId: string,
  kind: 'text' | 'reasoning',
  text: string,
): Promise<void> {
  const chars = Array.from(text);
  for (let index = 0; index < chars.length;) {
    const size = 1 + Math.floor(Math.random() * 4);
    backend.streamDelta(
      sessionId,
      kind,
      chars.slice(index, index + size).join(''),
    );
    index += size;
    await pause(CHAR_MS);
  }
}

async function fakeRun(sessionId: string): Promise<void> {
  await pause(600);
  backend.startRun(sessionId);
  await pause(300);
  const delivered = backend.deliver(sessionId);
  const last = backend
    .events(sessionId)
    .find((event) => event.id === delivered[delivered.length - 1]);
  const text = last?.text ?? '';
  if (!backend.session(sessionId)?.title && text)
    backend.setTitle(sessionId, Array.from(text).slice(0, 20).join(''));
  const response = () => `resp_${Math.random().toString(16).slice(2, 10)}`;
  await pause();
  // 第一次模型请求：先逐字吐推理摘要，再写进记录（推理和工具调用一起），然后发 end。
  const thought = '先看看工作区里有什么，再回答。';
  await streamOut(sessionId, 'reasoning', thought);
  await pause();
  const first = response();
  backend.appendItem(
    sessionId,
    {
      type: 'reasoning',
      id: 'rs_1',
      summary: [{ type: 'summary_text', text: thought }],
      encrypted_content: 'gAAAAB-fake',
    },
    { response_id: first },
  );
  const callId = `call_${Date.now()}`;
  backend.appendItem(
    sessionId,
    {
      type: 'function_call',
      call_id: callId,
      name: 'bash',
      arguments: JSON.stringify({ command: 'ls workspace' }),
    },
    { response_id: first },
  );
  backend.streamEnd(sessionId);
  await pause();
  backend.appendItem(
    sessionId,
    {
      type: 'function_call_output',
      call_id: callId,
      output: 'inbox\nnotes.md\nreports',
    },
    {
      outcome: 'success',
      metadata: {
        stdout: 'inbox\nnotes.md\nreports\n',
        stderr: '',
        exit_code: 0,
      },
    },
  );
  // 运行中又来的消息在这里交付。
  backend.deliver(sessionId);
  await pause();
  // 第二次模型请求：逐字吐回答正文（带一段代码块，演示草稿阶段未闭合的代码块），写进记录，发 end。
  const reply = `收到：「${text || '（附件）'}」。\n\n工作区里有 \`inbox\`、\`notes.md\` 和 \`reports\`：\n\n\`\`\`bash\n$ ls workspace\ninbox\nnotes.md\nreports\n\`\`\`\n\n这是模拟服务的示例回答，**流式**显示。`;
  await streamOut(sessionId, 'text', reply);
  backend.appendItem(
    sessionId,
    {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: reply }],
    },
    { response_id: response(), model: 'fake/model' },
  );
  backend.streamEnd(sessionId);
  await pause(400);
  backend.endRun(sessionId, 'completed');
  // 真实服务在任务结束时给 App 渠道写一行 `reply`；系统通知靠它知道最终回答到了。
  backend.addOutbox({
    session_id: sessionId,
    kind: 'reply',
    channel: 'app',
    text: reply,
  });
}

// ---- 示例会话 ----

function header(kind: string, channel: string, reply: boolean): string {
  return `<event kind="${kind}" channel="${channel}" time="2026-11-23 16:00 +08:00 Mon" reply="${reply ? 'expected' : 'not_expected'}">`;
}

function input(
  text: string,
  eventId: number,
): [ResponseItem, Partial<ItemMeta>] {
  return [
    { type: 'message', role: 'user', content: [{ type: 'input_text', text }] },
    { input_id: `event:${eventId}` },
  ];
}

function answer(id: string, text: string): void {
  backend.appendItem(
    id,
    {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text }],
    },
    {
      response_id: `resp_${id}_${backend.records(id).length}`,
      model: 'fake/model',
    },
  );
}

let eventCounter = 1000;

function seed(): void {
  seedWorkbenchSessions();
  seedMemoryTopics();
  seedTimers();
  seedClock = null;
}

/** 记忆条目与指令文件（供 Bot 信息与设置查看，不额外产生孤立会话）。 */
function seedMemoryTopics(): void {
  const topic = (
    name: string,
    type: string,
    description: string,
    body: string,
    minutes: number,
  ) =>
    backend.memory.seed(
      {
        name,
        type,
        description,
        body,
        updated_at: new Date(ago(minutes)).toISOString(),
      },
      false,
    );
  topic(
    'owner-role',
    'user',
    '后端工程师，主要写 Python 和 Go',
    '## 关于你\n\n- 后端工程师，主要写 Python 和 Go\n- 喜欢先看结论，再看细节',
    60 * 30,
  );
  topic(
    'commit-prefix',
    'feedback',
    '提交信息用中文，一句话说清目的',
    '提交信息用中文。\n\n**为什么**：团队的提交历史都是中文。\n**怎么用**：一次提交只做一件事，不加署名行。',
    60 * 6,
  );
  topic(
    'no-mock-db',
    'feedback',
    '测试里不要 mock 数据库',
    '集成测试连真实数据库。\n\n**为什么**：上次 mock 通过了，迁移却在线上失败。',
    60 * 52,
  );
  topic(
    'q4-migration',
    'project',
    '数据库迁移做到第三步，周五前要切流量',
    '- 已完成：建新表、双写\n- 剩下：回填历史数据、切读流量\n- 期限：本周五',
    90,
  );
  backend.memory.setInstruction(
    'agents_md',
    '# 约定\n\n- 回答用中文\n- 改代码前先看现有写法',
  );
}

/** 定时任务示例（不额外生成孤立会话或异常告警，保持侧栏干净）。 */
function seedTimers(): void {
  const hours = (count: number) => new Date(Date.now() + count * 3_600_000);
  const iso = (date: Date) => date.toISOString();
  backend.createTimer({
    id: 1,
    kind: 'schedule',
    name: '每日技术早报',
    prompt: '汇总过去 24 小时 AI 与前端领域重要发布并发送到 QQ。',
    cron: '0 8 * * *',
    next_fire_at: iso(hours(14)),
    last_fired_at: iso(new Date(ago(50))),
  });
  backend.createTimer({
    kind: 'schedule',
    name: '每周依赖安全巡检',
    prompt: '扫描 Python 与 Node 依赖高危漏洞并生成报告。',
    cron: '0 9 * * 1',
    next_fire_at: iso(hours(70)),
  });
}

/** 工作台 v2 示例会话（与 v2-studio-r2 对齐：Bot-First × 项目空间双视图）。 */
function seedWorkbenchSessions(): void {
  seedClock = ago(10);
  const acl = backend.createSession({
    id: 's-acl',
    title: 'AgentCatalog 权限审查',
  });
  backend.workbench.setSessionMeta({
    sessionId: acl.id,
    botId: 'dev-lead',
    projectId: 'ello',
    branch: 'master',
    pinned: false,
    unread: true,
    muted: false,
    archived: false,
    model: 'Claude Opus 5.5',
    effort: 'medium',
    fast: false,
    perm: 'default',
    ctxTokens: 52.8,
    ctxPrevTokens: 47.5,
  });
  backend.startRun(acl.id);
  backend.appendItem(
    acl.id,
    ...input(
      `${header('owner.message', 'app', true)}\nAgentCatalog 现在任何 Bot 都能读到别人的工具配置，帮我查一下权限是哪里漏了，修好后跑一下测试。\n</event>`,
      ++eventCounter,
    ),
  );
  backend.appendItem(
    acl.id,
    {
      type: 'reasoning',
      id: 'rs_acl',
      summary: [
        {
          type: 'summary_text',
          text: 'resolve() 返回的是 entry.tools 原值，没有经过 Permission 过滤；visible_to() 也没限制项目范围。先读 __init__.py 的 AgentCatalog，再看 permissions.py 的 allows()。',
        },
      ],
      encrypted_content: 'gAAAAB-acl',
    },
    { response_id: 'resp_acl_1' },
  );
  backend.toolCall(
    acl.id,
    {
      call_id: 'call_acl_read',
      name: 'read',
      arguments: JSON.stringify({
        file_path: 'python/ello/agents/__init__.py',
        start_line: 27,
        end_line: 65,
      }),
    },
    'AgentCatalog.resolve() read',
    {
      outcome: 'success',
      metadata: {
        path: 'python/ello/agents/__init__.py',
        start_line: 27,
        num_lines: 38,
        total_lines: 65,
      },
    },
  );
  backend.toolCall(
    acl.id,
    {
      call_id: 'call_acl_test',
      name: 'bash',
      arguments: JSON.stringify({ command: 'pytest tests/test_agents.py -q' }),
    },
    '42 passed in 2.94s',
    {
      outcome: 'success',
      metadata: {
        stdout:
          '..........................................\n42 passed in 2.94s\n',
        stderr: '',
        exit_code: 0,
      },
    },
  );
  answer(
    acl.id,
    '问题在 `AgentCatalog.resolve()`：它直接返回了 Bot 的全部工具，没有按权限模式过滤。我改了两处：\n\n- `resolve()` 先用 `Permission.for_mode()` 过滤，再返回工具列表\n- `Permission.allows()` 改为显式白名单，未知工具默认拒绝\n\n测试已全部通过（42 passed）。',
  );
  backend.endRun(acl.id, 'completed');

  seedClock = ago(6);
  const wt5 = backend.createSession({
    id: 's-wt5',
    title: 'wt-5-connectors',
  });
  backend.workbench.setSessionMeta({
    sessionId: wt5.id,
    botId: 'dev-lead',
    projectId: 'ello',
    branch: 'refactor/5-connectors',
    pr: '#128',
    pinned: false,
    unread: false,
    muted: false,
    archived: false,
    model: 'Claude Opus 5.5',
    effort: 'medium',
    fast: false,
    perm: 'default',
    ctxTokens: 186.4,
    ctxPrevTokens: 181.2,
  });
  backend.startRun(wt5.id);
  backend.appendItem(
    wt5.id,
    ...input(
      `${header('owner.message', 'app', true)}\n把连接器拆成独立模块：onebot、feishu 各一个文件，公共的重连逻辑抽出来。\n</event>`,
      ++eventCounter,
    ),
  );
  answer(
    wt5.id,
    '拆分完成，24 个测试全部通过。OneBot 默认用哪种连接模式还需要你定一下，我已经放进待办。',
  );
  backend.endRun(wt5.id, 'completed');

  seedClock = ago(4);
  const wt3 = backend.createSession({
    id: 's-wt3',
    title: 'wt-3-web-search',
  });
  backend.workbench.setSessionMeta({
    sessionId: wt3.id,
    botId: 'researcher',
    projectId: 'ello',
    branch: 'feat/3-web-search',
    pinned: false,
    unread: false,
    muted: false,
    archived: false,
    model: 'Gemini 4 Hydrogen',
    effort: 'high',
    fast: false,
    perm: 'ask',
    ctxTokens: 121.0,
    ctxPrevTokens: 118.6,
  });
  backend.startRun(wt3.id);
  backend.appendItem(
    wt3.id,
    ...input(
      `${header('owner.message', 'app', true)}\n给联网搜索接两个服务：Gemini Grounding 优先，失败时退到 DeepSeek。\n</event>`,
      ++eventCounter,
    ),
  );
  answer(
    wt3.id,
    '已接入 Gemini Grounding 主通道与 DeepSeek 自动回退，正在验证超时切换用例。',
  );
  backend.endRun(wt3.id, 'completed');

  seedClock = ago(18);
  const tok = backend.createSession({
    id: 's-tok',
    title: '设计系统 Token 整理',
  });
  backend.workbench.setSessionMeta({
    sessionId: tok.id,
    botId: 'dev-lead',
    projectId: 'ello-web',
    branch: 'main',
    pinned: false,
    unread: false,
    muted: false,
    archived: false,
    model: 'Claude Sonnet 5.5',
    effort: 'medium',
    fast: false,
    perm: 'default',
    ctxTokens: 63.2,
    ctxPrevTokens: 61.0,
  });
  backend.startRun(tok.id);
  backend.appendItem(
    tok.id,
    ...input(
      `${header('owner.message', 'app', true)}\n把 tokens.css 里的颜色整理成语义变量，去掉重复值。\n</event>`,
      ++eventCounter,
    ),
  );
  answer(
    tok.id,
    '整理完了：31 个原始色值合并成 14 个语义变量，删掉了 7 个重复值。浅色和深色主题现在共用同一套变量名。',
  );
  backend.endRun(tok.id, 'completed');

  // 4 个 Bot 的 Home Chat
  const homes: {
    id: string;
    botId: string;
    title: string;
    text: string;
    ctx: number;
  }[] = [
    {
      id: 'home-dev-lead',
      botId: 'dev-lead',
      title: '@dev-lead',
      text: '今天手上有两个工作树：\n\n- `wt-5-connectors` 已完成，等你批准推送和创建 PR\n- `wt-3-web-search` 正在跑测试',
      ctx: 58.1,
    },
    {
      id: 'home-daily-brief',
      botId: 'daily-brief',
      title: '@daily-brief',
      text: '今天 08:00 的早报已经生成，共 6 条，但发送到 QQ 时超时了：\n\n- OpenAI 发布新的 Agents SDK 版本\n- Python 3.14 进入 RC 阶段\n- Vite 7 正式版发布',
      ctx: 51.0,
    },
    {
      id: 'home-researcher',
      botId: 'researcher',
      title: '@researcher',
      text: '已汇总主流 Agent 框架权限模型对比，待补充沙箱隔离与人审中断细节。',
      ctx: 92.4,
    },
    {
      id: 'home-qa-watch',
      botId: 'qa-watch',
      title: '@qa-watch',
      text: '本周依赖审计没有发现高危漏洞。下次巡检在周一 09:00。',
      ctx: 49.3,
    },
  ];
  for (const h of homes) {
    seedClock = ago(25);
    const s = backend.createSession({ id: h.id, title: h.title });
    backend.workbench.setSessionMeta({
      sessionId: s.id,
      botId: h.botId,
      projectId: null,
      isHome: true,
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      ctxTokens: h.ctx,
      ctxPrevTokens: h.ctx - 1.2,
    });
    backend.startRun(s.id);
    answer(s.id, h.text);
    backend.endRun(s.id, 'completed');
  }
}

/** 假的审批执行器：回答“允许”的单子，先进入执行中，隔一会儿写上结果。 */
function runApprovalExecutor(): void {
  const timer = setInterval(() => {
    for (const approval of backend.approvals.all()) {
      if (approval.status !== 'allowed') continue;
      if (approval.tool === 'delegate') {
        // 和真实服务一样用原来的 call_id 分派；子会话隔一会儿完成，父会话收到回执。
        const child = backend.executeHeldDelegation(approval.id);
        if (child)
          setTimeout(() => {
            backend.finishDelegation(
              child,
              'completed',
              '核对完了，有 2 张金额对不上：3 号的打车票、12 号的餐费。',
            );
          }, STEP_MS * 3);
        continue;
      }
      backend.approvals.startExecuting(approval.id);
      setTimeout(
        () =>
          backend.approvals.finish(
            approval.id,
            `（模拟服务没有真的执行）${approval.tool}：${approval.summary.slice(0, 60)}`,
          ),
        STEP_MS,
      );
    }
  }, 300);
  timer.unref();
}

seed();
seedOwnerAgent();
runApprovalExecutor();
const initialScenario = process.env.FAKE_BACKEND_SCENARIO ?? 'seeded';
if (!isScenario(initialScenario))
  throw new Error(
    `FAKE_BACKEND_SCENARIO 不认识：${initialScenario}（可选：${Object.keys(SCENARIOS).join('、')}）`,
  );
if (initialScenario !== 'seeded') applyScenario(initialScenario);

// ---- HTTP ----

function cors(request: IncomingMessage, response: ServerResponse): void {
  const origin = request.headers.origin;
  if (!origin || !ORIGINS.has(origin)) return;
  response.setHeader('Access-Control-Allow-Origin', origin);
  response.setHeader('Vary', 'Origin');
  response.setHeader(
    'Access-Control-Allow-Methods',
    'GET, POST, PATCH, PUT, DELETE',
  );
  response.setHeader(
    'Access-Control-Allow-Headers',
    'Authorization, Content-Type',
  );
  response.setHeader('Access-Control-Max-Age', '600');
}

class BodyTooLarge extends Error {}

/** 读请求体并按 JSON 解析；超过上限时抛 `BodyTooLarge`，不再继续缓存。 */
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

/** 把 SSE 响应体一条一条写给客户端；客户端断开时停止，服务一侧出错时直接断开连接。 */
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
      // 客户端读得慢时等它读完再取下一条，积压留在模拟服务的连接队列里（满了改发 full）。
      if (!response.write(Buffer.from(value)))
        await new Promise((resolve) => response.once('drain', resolve));
    }
    response.end();
  } catch {
    if (!signal.aborted) response.destroy();
  }
}

const server = createServer((request, response) => {
  void (async () => {
    cors(request, response);
    const url = new URL(request.url ?? '/', `http://127.0.0.1:${PORT}`);
    const controller = new AbortController();
    response.on('close', () => {
      controller.abort();
    });
    let body: unknown;
    try {
      body = await readBody(request);
    } catch (error) {
      if (!(error instanceof BodyTooLarge)) throw error;
      // 回完 413 就断开，不再读剩下的请求体。
      response.setHeader('Connection', 'close');
      sendError(response, 413, 'A0004', 'Request body too large');
      request.destroy();
      return;
    }
    const fake: FakeRequest = {
      method: (request.method ?? 'GET').toUpperCase(),
      path: url.pathname,
      query: url.searchParams,
      body,
      authorization: request.headers.authorization ?? null,
    };
    if (fake.path === '/__fake/scenario') {
      // 只给测试用：切换场景。和 /v1 一样要 token。
      if (fake.authorization !== `Bearer ${TOKEN}`) {
        sendError(response, 401, 'A0002', 'Unauthorized');
        return;
      }
      const name = (body as { name?: unknown } | null)?.name;
      if (fake.method !== 'POST' || !isScenario(name)) {
        sendError(
          response,
          400,
          'A0004',
          `POST {"name": ${Object.keys(SCENARIOS).join(' | ')}}`,
        );
        return;
      }
      applyScenario(name);
      response.setHeader('Content-Type', 'application/json');
      response.end(JSON.stringify({ name, meaning: SCENARIOS[name] }));
      return;
    }
    try {
      const result = await backend.handle(fake, controller.signal);
      response.statusCode = result.status;
      result.headers.forEach((value, key) => response.setHeader(key, value));
      if (result.headers.get('Content-Type')?.startsWith('text/event-stream')) {
        // 流式输出：边收边写，不缓存整个响应体。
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

server.listen(PORT, '127.0.0.1', () => {
  // 只打印内置的开发 token；调用方经环境变量给的 token 不回显。
  const shown =
    TOKEN === DEV_TOKEN ? DEV_TOKEN : '（FAKE_BACKEND_TOKEN 里的值）';
  console.log(`模拟服务：http://127.0.0.1:${PORT}  Token：${shown}`);
});

const heartbeat = setInterval(() => {
  backend.heartbeat();
}, HEARTBEAT_MS);

// 挂着的长轮询和 keep-alive 连接一起断开，否则 close 要等到它们自己结束。
const shutdown = () => {
  clearInterval(heartbeat);
  server.close(() => process.exit(0));
  server.closeAllConnections();
};
process.on('SIGINT', shutdown);
process.on('SIGTERM', shutdown);
