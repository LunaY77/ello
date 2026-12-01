/**
 * 内存里的模拟服务：按契约 §10.2–§10.5 实现会话、记录、发消息、任务、定时器、待发送队列和 changes 游标，按 §10.10 实现流式输出。
 * 单元测试和组件测试把它的 `fetch` 交给 ApiClient；`scripts/fake-backend.ts` 把它挂到 8765 端口供开发联调。
 * 这个文件只用 `import type`，Node 可以直接以类型剥离的方式运行它；不进产品包。
 */
import type {
  Agent,
  Change,
  EventStatusValue,
  FunctionCallItem,
  Health,
  ModelSource,
  InputContent,
  ItemMeta,
  OutboxKind,
  OutboxPart,
  OutboxPartStatus,
  OutboxRow,
  RawEnvelope,
  RecordLine,
  ResponseItem,
  Run,
  RunEndStatus,
  Session,
  StreamEvent,
  StreamItem,
  StreamKind,
  Timer,
} from '../lib/api/types';

import { AlreadyAnswered, FakeApprovals } from './fake-approvals.ts';
import { FakeMemory } from './fake-memory.ts';
import { FakeWorkbench } from './fake-workbench.ts';

type Json = Record<string, unknown>;

export interface FakeRequest {
  method: string;
  path: string;
  query: URLSearchParams;
  body: unknown;
  authorization: string | null;
}

type Matcher = (request: FakeRequest) => boolean;

/** 让某个请求失败：HTTP 错误，或者拿不到响应（网络错误）。 */
export type Failure =
  { status: number; code: string; message?: string } | 'network';

interface PendingEvent {
  id: number;
  sessionId: string;
  clientId: string;
  kind: string;
  channel: string;
  text: string;
  images: { media_type: string; data: string }[];
  files: { name: string; data: string }[];
  delivered: boolean;
  /** 契约 §2.3 的状态：交付时 `claimed`，运行结束时 `done` 或 `failed`。 */
  status: EventStatusValue;
  runId: string | null;
  error: string | null;
}

export interface FakeBackendOptions {
  token?: string;
  /** 当前时刻；缺省从 2026-11-23T08:00:00Z 起每次调用前进一秒，测试不依赖真实时钟。 */
  now?: () => Date;
  /** 长轮询在没有变化时最多等多久；缺省一直挂着，直到有变化、请求被取消或调用 releasePolls。 */
  waitTimer?: (ms: number, wake: () => void) => () => void;
  /** 一条用户消息被接受之后（dev 脚本用它启动模拟任务）。 */
  onMessage?: (sessionId: string, eventId: number) => void;
}

export type BackendMode = 'up' | 'down' | 'unavailable' | 'shutting-down';

/** 一条流式输出连接：放进一个事件、原样写 SSE 文字，或者从服务这一侧断开。 */
interface StreamConnection {
  send(event: StreamEvent): void;
  write(text: string): void;
  /** 队列是空的（客户端读完了已放进去的全部）。 */
  idle(): boolean;
  /** `error` 为 true 时模拟连接中途断掉（客户端读到错误），否则是正常结束。 */
  close(error?: boolean): void;
}

/** 一个会话当前这次模型请求已输出的全文（契约 §10.10 的内存草稿）。 */
interface StreamDraft {
  runId: string;
  items: StreamItem[];
}

const START = Date.parse('2026-11-23T08:00:00.000Z');
const CLAUDE_CODE_FORMAT = 'claude-code/stream-json';
const ANTIGRAVITY_FORMAT = 'antigravity/stream-json';

/** 真实服务的内置 Agent（`ello/agents/builtin/*.md`）经 `GET /v1/agents` 返回的样子。 */
const BUILTIN_AGENTS: Agent[] = [
  {
    name: 'agy-coder',
    description:
      '使用 Antigravity（agy CLI）完成分派的复杂编码、调研与本地工程任务',
    harness: 'antigravity',
    boundary: 'workspace',
    grants: [],
    model: null,
    resolved_model: null,
    tools: null,
    delegable: true,
    origin: 'builtin',
    path: '/opt/ello/agents/builtin/agy-coder.md',
  },
  {
    name: 'claude-coder',
    description: '使用 Claude Code 完成分派的代码任务',
    harness: 'claude-code',
    boundary: 'workspace',
    grants: [],
    model: 'primary',
    resolved_model: null,
    tools: [],
    delegable: true,
    origin: 'builtin',
    path: '/opt/ello/agents/builtin/claude-coder.md',
  },
  {
    name: 'coder',
    description:
      'Coding agent that investigates, changes and verifies code in the working directory',
    harness: 'native',
    boundary: 'workspace',
    grants: [],
    model: 'primary',
    resolved_model: 'demo-model',
    tools: ['read', 'write', 'edit', 'glob', 'grep', 'bash'],
    delegable: true,
    origin: 'builtin',
    path: '/opt/ello/agents/builtin/coder.md',
  },
  {
    name: 'ello',
    description: '你的常驻助手',
    harness: 'native',
    boundary: 'workspace',
    grants: [],
    model: 'primary',
    resolved_model: 'demo-model',
    tools: ['read', 'write', 'delegate', 'timer', 'send_message'],
    delegable: false,
    origin: 'builtin',
    path: '/opt/ello/agents/builtin/ello.md',
  },
];
/** 真实服务 `source = "file"` 且 `models.json` 可用时 `GET /v1/models` 的样子。 */
export function healthyModels(): ModelSource {
  return {
    source: 'file',
    path: '/home/owner/.ello/models.json',
    ok: true,
    error: null,
    primary: 'demo-model',
    auxiliary: 'demo-model',
    models: [
      {
        id: 'demo-model',
        name: 'Demo Model',
        context: 1_000_000,
        output: 32_000,
        images: true,
        efforts: ['low', 'medium', 'high'],
      },
      {
        id: 'demo-small',
        name: 'Demo Small',
        context: 128_000,
        output: 8000,
        images: false,
        efforts: [],
      },
    ],
  };
}

/** 真实服务在 `models.json` 不存在或不合法时 `GET /v1/models` 的样子（契约 §7.1）。 */
export function brokenModels(
  path = '/home/owner/.ello/models.json',
): ModelSource {
  return {
    source: 'file',
    path,
    ok: false,
    error: 'model_source_error',
    primary: null,
    auxiliary: null,
    models: [],
  };
}

/** 契约 §10.10：每个流式输出连接最多积压这么多条，满了改发 `full`。 */
export const STREAM_BACKLOG = 256;

/** 主助手调用 `delegate` 的参数（`start`）。 */
interface DelegateInit {
  agent: string;
  task: string;
  callId?: string;
  continueSession?: string;
  cwd?: string;
  /** 交出时前面排队的会话数；大于 0 时任务先排着，等 `startQueued`。 */
  queuedBehind?: number;
}

function delegateArgs(init: DelegateInit): Json {
  const args: Json = { agent: init.agent, task: init.task };
  if (init.continueSession) args.continue_session = init.continueSession;
  if (init.cwd !== undefined) args.cwd = init.cwd;
  return args;
}

export class FakeBackend {
  token: string;
  mode: BackendMode = 'up';
  /** 收到的全部请求，按顺序。 */
  readonly requests: FakeRequest[] = [];
  /** 正挂着的长轮询数（测试据此等到 App 进入等待）。 */
  pollsWaiting = 0;
  /** `health` 里的免打扰时段；和还没有 B5 的真实服务一样缺省为 null。 */
  quietHours: Health['quiet_hours'] = null;
  /** `health` 里的飞书连接器；默认缺省为 null。 */
  feishu: Health['connectors']['feishu'] = null;
  /** `health` 里的 QQ 连接器；默认缺省为 null。 */
  qq: Health['connectors']['qq'] = null;
  /** `GET /v1/models`；缺省是模型文件来源、可用。 */
  modelSource: ModelSource = healthyModels();
  /** false 时 health 里的 `approvals_pending` 是 null（服务还没有审批能力）。 */
  approvalsSupported = true;

  /** 记忆与指令（契约 §10.6）。 */
  readonly memory = new FakeMemory(
    () => this.#stamp(),
    (id) => {
      this.#touch('memory', id);
    },
  );

  /** 审批（§2.7、§10.8）：测试和脚本经它添加、批复与推进审批请求。 */
  readonly approvals: FakeApprovals = new FakeApprovals({
    stamp: () => this.#stamp(),
    touch: (entity, id) => {
      this.#touch(entity, id);
    },
    sessionTitle: (id) => this.#sessions.get(id)?.title ?? null,
    appendItem: (id, item, meta) => this.appendItem(id, item, meta),
  });

  /** Workbench v2 模拟层：Bot、项目、会话扩展元数据、批注、待办、工作流与连接器。 */
  readonly workbench = new FakeWorkbench(() => {
    this.#touch('workbench', 'state');
  });

  readonly #now: () => Date;
  readonly #waitTimer: FakeBackendOptions['waitTimer'];
  readonly #onMessage: FakeBackendOptions['onMessage'];
  #tick = 0;
  #sessionCounter = 0;
  #runCounter = 0;
  readonly #sessions = new Map<string, Session>();
  readonly #records = new Map<string, RecordLine[]>();
  readonly #images = new Map<string, { media_type: string; data: string }>();
  #changes: Change[] = [];
  #seq = 0;
  /** 保留的最早一行的 seq；比它还早的 after 返回 reset。 */
  #retainedFrom = 1;
  readonly #events: PendingEvent[] = [];
  readonly #runs: Run[] = [];
  readonly #timers: Timer[] = [];
  readonly #outbox: (OutboxRow & { session_id: string })[] = [];
  #timerCounter = 0;
  #outboxCounter = 0;
  readonly #waiters = new Set<() => void>();
  readonly #failures: { match: Matcher; failure: Failure }[] = [];
  readonly #holds: { match: Matcher; gate: Promise<void> }[] = [];
  readonly #drafts = new Map<string, StreamDraft>();
  readonly #streams = new Map<string, Set<StreamConnection>>();
  /** 外部 Harness 子会话的原始记录（契约 §5.4），key 是会话 ID。 */
  readonly #raw = new Map<string, RawEnvelope[]>();
  /** 排着队、还没开始的分派任务：子会话 ID -> 任务。 */
  readonly #queued = new Map<string, { task: string; payload: Json }>();
  /** `GET /v1/agents`；缺省是真实服务的三个内置定义。 */
  agents: Agent[] = BUILTIN_AGENTS.map((agent) => ({ ...agent }));
  /** 分派时允许的执行目录（真实服务的授权目录）：`cwd` 要是其中之一或在它下面。 */
  directories: string[] = ['/home/owner/.ello/workspace', '/home/owner/code'];

  constructor(options: FakeBackendOptions = {}) {
    this.token = options.token ?? 'test-token';
    this.#now = options.now ?? (() => new Date(START + 1000 * this.#tick++));
    this.#waitTimer = options.waitTimer;
    this.#onMessage = options.onMessage;
  }

  // ---- 测试与脚本用的操作 ----

  /** 建一个会话（不产生事件）。 */
  createSession(init: Partial<Session> = {}): Session {
    const at = this.#stamp();
    const session: Session = {
      id: init.id ?? this.#sessionId(),
      agent: 'ello',
      harness: 'native',
      title: null,
      parent_id: null,
      parent_call_id: null,
      timer_id: null,
      timer_name: null,
      cwd: '/home/owner/.ello/workspace',
      raw_format: null,
      is_feishu_current: false,
      running_run_id: null,
      last_run_status: null,
      child_count: 0,
      running_child_count: 0,
      is_system_timer: false,
      created_at: at,
      updated_at: at,
      ...init,
    };
    this.#sessions.set(session.id, session);
    this.#touch('session', session.id);
    return { ...session };
  }

  session(id: string): Session | undefined {
    const session = this.#sessions.get(id);
    return session && { ...session };
  }

  records(id: string): readonly RecordLine[] {
    return this.#records.get(id) ?? [];
  }

  /** 收到过的用户消息事件。 */
  events(sessionId?: string): readonly PendingEvent[] {
    return this.#events.filter(
      (event) => sessionId === undefined || event.sessionId === sessionId,
    );
  }

  get seq(): number {
    return this.#seq;
  }

  setTitle(id: string, title: string): void {
    this.#update(id, { title });
  }

  startRun(sessionId: string): string {
    const runId = (++this.#runCounter).toString(16).padStart(32, '0');
    this.#append(sessionId, 'run.started', {
      run_id: runId,
      at: this.#stamp(),
    });
    this.#update(sessionId, {
      running_run_id: runId,
      last_run_status: 'running',
    });
    this.#runs.push({
      id: runId,
      session_id: sessionId,
      session_title: this.#sessions.get(sessionId)?.title ?? null,
      agent: this.#sessions.get(sessionId)?.agent ?? 'ello',
      harness: this.#sessions.get(sessionId)?.harness ?? 'native',
      status: 'running',
      attempt: 1,
      attended: false,
      trigger_kinds: [],
      error_code: null,
      error_message: null,
      usage: null,
      started_at: this.#stamp(),
      ended_at: null,
    });
    this.#touch('run', runId, sessionId);
    return runId;
  }

  /** 全部运行，按开始顺序（测试检查用）。 */
  runs(): readonly Run[] {
    return this.#runs.map((run) => ({ ...run }));
  }

  /** 把这个会话还没交付的用户消息作为 user 消息写进记录（`input_id` 是 `event:<id>`）。 */
  deliver(sessionId: string): number[] {
    const runId = this.#runId(sessionId);
    const delivered: number[] = [];
    for (const event of this.#events) {
      if (event.sessionId !== sessionId || event.delivered) continue;
      event.delivered = true;
      event.status = 'claimed';
      event.runId = runId;
      this.#trigger(runId, event.kind, true);
      delivered.push(event.id);
      const content: InputContent[] = [
        {
          type: 'input_text',
          text: eventText(event.kind, event.channel, event.text, event.files),
        },
      ];
      const seq = this.records(sessionId).length;
      event.images.forEach((image, index) => {
        this.#images.set(`${sessionId}/${seq}/${index + 1}`, image);
        content.push({ type: 'input_image', image_ref: `${seq}:${index + 1}` });
      });
      this.#append(sessionId, 'item', {
        item: { type: 'message', role: 'user', content },
        meta: {
          at: this.#stamp(),
          run_id: runId,
          input_id: `event:${event.id}`,
          event: {
            id: event.id,
            kind: event.kind,
            source: event.channel,
            external_id: event.clientId,
            payload: {
              channel: event.channel,
              text: event.text,
              images: event.images.map((image, index) => ({
                path: `workspace/inbox/20261123-160005-image-${index + 1}`,
                media_type: image.media_type,
              })),
              files: event.files.map((file) => ({
                path: inboxPath(file.name),
                name: file.name,
                size: fileBytes(file.data),
              })),
              reply_to: null,
              quoted: null,
              carried: [],
            },
          },
        },
      });
    }
    return delivered;
  }

  /** 写一条非用户消息的事件输入，例如 `timer.due`。 */
  deliverEvent(
    sessionId: string,
    kind: string,
    body: string,
    attrs: Record<string, string> = {},
  ): void {
    const id = this.#events.length + 1;
    this.#trigger(this.#runId(sessionId), kind, false);
    this.#events.push({
      id,
      sessionId,
      clientId: `${kind}:${id}`,
      kind,
      channel: '',
      text: body,
      images: [],
      files: [],
      delivered: true,
      status: 'done',
      runId: this.#runId(sessionId),
      error: null,
    });
    const extra = Object.entries(attrs)
      .map(([key, value]) => ` ${key}="${value}"`)
      .join('');
    this.appendItem(
      sessionId,
      {
        type: 'message',
        role: 'user',
        content: [
          {
            type: 'input_text',
            text: `<event kind="${kind}"${extra} time="2026-11-23 16:00 +08:00 Mon" reply="not_expected">\n${body}\n</event>`,
          },
        ],
      },
      { input_id: `event:${id}` },
    );
  }

  /**
   * 一条还没交付的用户消息直接失败（例如模型配置无效，首批输入没能落盘）：记录里不会出现它，
   * 运行行照常变化。
   */
  failEvent(eventId: number, code: string): void {
    const event = this.#events.find((entry) => entry.id === eventId);
    if (!event) throw new Error(`no event ${eventId}`);
    event.status = 'failed';
    event.delivered = true;
    event.error = code;
    const runId = (++this.#runCounter).toString(16).padStart(32, '0');
    event.runId = runId;
    const at = this.#stamp();
    this.#runs.push({
      id: runId,
      session_id: event.sessionId,
      session_title: this.#sessions.get(event.sessionId)?.title ?? null,
      agent: 'ello',
      harness: 'native',
      status: 'failed',
      attempt: 1,
      attended: true,
      trigger_kinds: ['owner.message'],
      error_code: code,
      error_message: null,
      usage: null,
      started_at: at,
      ended_at: at,
    });
    this.#update(event.sessionId, { last_run_status: 'failed' });
    this.#touch('run', runId, event.sessionId);
  }

  appendItem(
    sessionId: string,
    item: ResponseItem,
    meta: Partial<ItemMeta> = {},
  ): number {
    const runId = this.#runId(sessionId);
    // 事件输入的头 `<event kind="...">` 说明了是什么叫起了这次运行。
    if (item.type === 'message' && item.role === 'user' && meta.input_id) {
      const text =
        typeof item.content === 'string'
          ? item.content
          : item.content
              .map((part) => ('text' in part ? part.text : ''))
              .join('');
      const kind = /^<event kind="([^"]+)"/.exec(text)?.[1];
      if (kind) this.#trigger(runId, kind, kind === 'owner.message');
    }
    return this.#append(sessionId, 'item', {
      item,
      meta: { at: this.#stamp(), run_id: runId, ...meta },
    });
  }

  /** 一次工具调用和它的结果。 */
  toolCall(
    sessionId: string,
    call: Omit<FunctionCallItem, 'type'>,
    output: string,
    meta: Partial<ItemMeta> = { outcome: 'success' },
  ): void {
    this.appendItem(sessionId, { type: 'function_call', ...call });
    this.appendItem(
      sessionId,
      { type: 'function_call_output', call_id: call.call_id, output },
      { outcome: 'success', ...meta },
    );
  }

  endRun(
    sessionId: string,
    status: RunEndStatus = 'completed',
    error: { code: string; message: string } | null = null,
  ): void {
    const runId = this.#runId(sessionId);
    this.#append(sessionId, 'run.ended', {
      run_id: runId,
      at: this.#stamp(),
      status,
      usage: null,
      error_code: error?.code ?? null,
      error_message: error?.message ?? null,
      aborted_usage: null,
    });
    // 对账（§2.3）：交付了的事件随运行结束，没交付的退回 pending 等下一次运行。
    for (const event of this.#events)
      if (event.runId === runId && event.status === 'claimed') {
        event.status = status === 'failed' ? 'failed' : 'done';
        event.error = status === 'failed' ? (error?.code ?? null) : null;
      }
    const run = this.#runs.find((entry) => entry.id === runId);
    if (run) {
      run.status = status;
      run.ended_at = this.#stamp();
      run.error_code = error?.code ?? null;
      run.error_message = error?.message ?? null;
    }
    this.#update(sessionId, { running_run_id: null, last_run_status: status });
    this.#touch('run', runId, sessionId);
    // 运行结束时还没写进记录的草稿也到此为止。
    if (this.#drafts.has(sessionId)) this.streamEnd(sessionId);
  }

  // ---- 分派（测试和脚本用，契约 §8.1、§3.2、§5.4） ----

  /**
   * 主助手在 `parentId` 正在进行的任务里调用 `delegate`：父会话记录里写调用与结果；不追加指令时新建子会话
   * （`parent_id`、`parent_call_id`、`agent`、`harness` 来自定义，`title` 取任务前 40 个字符），
   * 然后子会话开始一次运行，第一条输入是 `delegation.task`。返回子会话 ID。
   *
   * 和真实服务（`ello/delegation.py`）一样先检查参数：追加指令的不是本会话的子会话、Agent 不可分派或任务为空、
   * 追加指令的 Agent 不符、执行目录不在 `directories` 里、追加指令改了执行目录，都写一条失败的工具结果
   * （`Error (B2101): <原因>`），不建会话、不交付任务；这时 `delegate` 抛错，要看服务拒绝的测试用
   * `tryDelegate`，它返回 null。
   */
  delegate(parentId: string, init: DelegateInit): string {
    const childId = this.tryDelegate(parentId, init);
    if (!childId) throw new Error(`delegate rejected in ${parentId}`);
    return childId;
  }

  tryDelegate(parentId: string, init: DelegateInit): string | null {
    const callId = init.callId ?? `call_delegate_${this.#events.length + 1}`;
    this.appendItem(parentId, {
      type: 'function_call',
      call_id: callId,
      name: 'delegate',
      arguments: JSON.stringify(delegateArgs(init)),
    });
    const outcome = this.#runDelegate(parentId, callId, init);
    this.appendItem(
      parentId,
      {
        type: 'function_call_output',
        call_id: callId,
        output:
          'error' in outcome
            ? `Error (B2101): ${outcome.error}`
            : JSON.stringify(outcome.result),
      },
      { outcome: 'error' in outcome ? 'failed' : 'success' },
    );
    if ('error' in outcome) return null;
    this.#handOver(outcome.result.child_session_id, init, outcome.payload);
    return outcome.result.child_session_id;
  }

  /**
   * 权限校验拦下了一次 `delegate`（配置 `ask_tools = ["delegate"]`，契约 §8.5）：父会话里写调用和
   * “等待你审批（#id）”的结果，存一条 `pending` 的审批请求，不建子会话。返回审批编号；允许之后由
   * `executeHeldDelegation` 像真实服务的执行器一样执行。
   */
  holdDelegate(parentId: string, init: DelegateInit): number {
    const callId = init.callId ?? `call_delegate_${this.#events.length + 1}`;
    return this.approvals.add({
      sessionId: parentId,
      tool: 'delegate',
      arguments: delegateArgs(init),
      callId,
    }).id;
  }

  /**
   * 执行器执行一条已允许的 `delegate` 审批请求（真实服务 `permissions.py` 的执行器）：用原来的 call_id 分派
   * （子会话的 `parent_call_id`、`delegation.task` 的 `call_id` 都是它），结果是工具结果的 JSON；服务拒绝时
   * 结果是 `执行失败（B2101）：<原因>`。父会话随后收到 `approval.answered`。返回子会话 ID，拒绝时为 null。
   */
  executeHeldDelegation(approvalId: number): string | null {
    const approval = this.approvals.get(approvalId);
    if (approval?.tool !== 'delegate')
      throw new Error(`approval ${approvalId} is not a delegate call`);
    const args = JSON.parse(approval.arguments) as Record<string, unknown>;
    this.approvals.startExecuting(approvalId);
    if (args.action === 'cancel') {
      this.#executeCancel(approvalId, approval.session_id, args);
      return null;
    }
    const init: DelegateInit = {
      agent: typeof args.agent === 'string' ? args.agent : '',
      task: typeof args.task === 'string' ? args.task : '',
      ...(typeof args.continue_session === 'string' && {
        continueSession: args.continue_session,
      }),
      ...(typeof args.cwd === 'string' && { cwd: args.cwd }),
    };
    const outcome = this.#runDelegate(
      approval.session_id,
      approval.call_id,
      init,
    );
    if ('error' in outcome) {
      this.approvals.fail(approvalId, `执行失败（B2101）：${outcome.error}`);
      return null;
    }
    this.approvals.finish(approvalId, JSON.stringify(outcome.result));
    this.#handOver(outcome.result.child_session_id, init, outcome.payload);
    return outcome.result.child_session_id;
  }

  /** 检查参数并在需要时建子会话；不写父会话记录、不交付任务。 */
  #runDelegate(
    parentId: string,
    callId: string,
    init: DelegateInit,
  ):
    | { error: string }
    | {
        result: {
          child_session_id: string;
          status: 'accepted';
          queued_behind: number;
        };
        payload: Json;
      } {
    const rejection = this.#rejectDelegation(parentId, init);
    if (rejection) return { error: rejection };
    const definition = this.agents.find((agent) => agent.name === init.agent);
    if (!definition) return { error: '需要可分派的 Agent 和非空任务' };
    let childId = init.continueSession;
    if (!childId) {
      const parent = this.#sessions.get(parentId);
      if (!parent) return { error: 'Session not found' };
      childId = this.createSession({
        agent: init.agent,
        harness: definition.harness,
        parent_id: parentId,
        parent_call_id: callId,
        title: init.task.slice(0, 40),
        cwd: init.cwd ?? parent.cwd,
      }).id;
      this.#update(parentId, { child_count: parent.child_count + 1 });
    }
    return {
      result: {
        child_session_id: childId,
        status: 'accepted',
        queued_behind: init.queuedBehind ?? 0,
      },
      payload: {
        parent_session_id: parentId,
        call_id: callId,
        task: init.task,
        continuation: Boolean(init.continueSession),
      },
    };
  }

  /** 把任务交给子会话；前面有人排队时先不交付，和真实服务一样等 `startQueued` 时才开始执行。 */
  #handOver(childId: string, init: DelegateInit, payload: Json): void {
    if ((init.queuedBehind ?? 0) > 0) {
      this.#queued.set(childId, { task: init.task, payload });
      return;
    }
    if (!this.#sessions.get(childId)?.running_run_id) this.startRun(childId);
    this.#eventItem(
      childId,
      'delegation.task',
      'delegation',
      init.task,
      payload,
    );
  }

  /** `delegate` 的参数检查，顺序和真实服务一样；通过时返回 null。 */
  #rejectDelegation(parentId: string, init: DelegateInit): string | null {
    const child = init.continueSession
      ? this.#sessions.get(init.continueSession)
      : undefined;
    if (init.continueSession && child?.parent_id !== parentId)
      return '不是本会话的子会话';
    const definition = this.agents.find((agent) => agent.name === init.agent);
    if (!definition?.delegable || !init.task.trim())
      return '需要可分派的 Agent 和非空任务';
    if (
      child &&
      (definition.name !== child.agent || definition.harness !== child.harness)
    )
      return '续接的 Agent 不符';
    const cwd =
      init.cwd ?? child?.cwd ?? this.#sessions.get(parentId)?.cwd ?? '';
    const inside = this.directories.some(
      (root) => cwd === root || cwd.startsWith(`${root}/`),
    );
    if (!inside) return '执行目录不存在或不在授权目录内';
    if (child && cwd !== child.cwd) return '续接不能更改执行目录';
    return null;
  }

  /**
   * 主助手用 `delegate` 的 `cancel` 停止子会话（真实服务的 `cancel_session(clear_pending=True)`）：
   * 在跑的停下来，返回 `{session_id, cancelled: true, was: 'running'}`；
   * 还在排队的任务直接作废，子会话记为 `cancelled`、父会话收到已取消回执，返回 `{session_id, cancelled: true, was: 'queued'}`；
   * 早已结束的返回 `{session_id, cancelled: false, was: 'already_ended'}`。
   */
  cancelDelegation(parentId: string, childId: string, callId?: string): void {
    const id = callId ?? `call_cancel_${this.#events.length + 1}`;
    this.appendItem(parentId, {
      type: 'function_call',
      call_id: id,
      name: 'delegate',
      arguments: JSON.stringify({ action: 'cancel', session_id: childId }),
    });
    const { result, queued, running } = this.#stopChild(childId);
    this.appendItem(
      parentId,
      {
        type: 'function_call_output',
        call_id: id,
        output: JSON.stringify(result),
      },
      { outcome: 'success' },
    );
    if (queued) this.#withdrawn(childId, queued);
    if (running) this.finishDelegation(childId, 'cancelled');
  }

  /**
   * 权限校验拦下了一次停止（`delegate` 的 `cancel`）：父会话里写调用和“等待你审批”的结果，存一条请求。
   * `extra` 是多带的参数（真实服务会拒绝，例如 `agent`）。允许后由 `executeHeldDelegation` 执行。
   */
  holdCancel(
    parentId: string,
    childId: string,
    options: { callId?: string; extra?: Json } = {},
  ): number {
    return this.approvals.add({
      sessionId: parentId,
      tool: 'delegate',
      arguments: { action: 'cancel', session_id: childId, ...options.extra },
      callId: options.callId ?? `call_cancel_${this.#events.length + 1}`,
    }).id;
  }

  /**
   * 执行器执行一条已允许的停止，顺序和真实服务一样：排队中的先作废，父会话先收到已取消的回执，再写结果
   * `{session_id, cancelled: true, was: 'queued'}` 和 `approval.answered`；在跑的停下来，结果是
   * `{session_id, cancelled: true, was: 'running'}`；已结束的结果是 `{session_id, cancelled: false, was: 'already_ended'}`；
   * 参数不对时结果是 `执行失败（B2101）：<原因>`，什么都不停。
   */
  #executeCancel(
    approvalId: number,
    parentId: string,
    args: Record<string, unknown>,
  ): void {
    const childId =
      typeof args.session_id === 'string' ? args.session_id : null;
    const child = childId ? this.#sessions.get(childId) : undefined;
    if (childId && child?.parent_id !== parentId) {
      this.approvals.fail(approvalId, '执行失败（B2101）：不是本会话的子会话');
      return;
    }
    const extra = ['agent', 'task', 'cwd', 'continue_session'].some(
      (key) => args[key] !== undefined && args[key] !== null,
    );
    if (!childId || extra) {
      this.approvals.fail(approvalId, '执行失败（B2101）：取消需要 session_id');
      return;
    }
    const { result, queued, running } = this.#stopChild(childId);
    if (queued) this.#withdrawn(childId, queued);
    this.approvals.finish(approvalId, JSON.stringify(result));
    if (running) this.finishDelegation(childId, 'cancelled');
  }

  /** 停止一个子会话：排着的任务作废，返回服务的结果和要接着做的事。 */
  #stopChild(childId: string): {
    result: Json;
    queued: { task: string; payload: Json } | undefined;
    running: boolean;
  } {
    const queued = this.#queued.get(childId);
    this.#queued.delete(childId);
    const running = Boolean(this.#sessions.get(childId)?.running_run_id);
    const result: Json = running
      ? { session_id: childId, cancelled: true, was: 'running' }
      : queued
        ? { session_id: childId, cancelled: true, was: 'queued' }
        : { session_id: childId, cancelled: false, was: 'already_ended' };
    return {
      result,
      queued,
      running,
    };
  }

  /** 排着的任务被作废：未运行过的子会话直接记为 cancelled 并通知变更，父会话收到已取消回执。 */
  #withdrawn(childId: string, queued: { task: string; payload: Json }): void {
    const child = this.#sessions.get(childId);
    if (child) {
      if (child.running_run_id === null && child.last_run_status === null) {
        this.#update(childId, { last_run_status: 'cancelled' });
      } else {
        this.#touch('session', childId);
      }
    }
    this.#delegationDone(
      childId,
      typeof queued.payload.call_id === 'string' ? queued.payload.call_id : '',
      'cancelled',
      null,
      null,
    );
  }

  /** 排队的分派轮到了：开始执行，交付任务。 */
  startQueued(childId: string): void {
    const queued = this.#queued.get(childId);
    if (!queued) throw new Error(`nothing queued for ${childId}`);
    this.#queued.delete(childId);
    if (!this.#sessions.get(childId)?.running_run_id) this.startRun(childId);
    this.#eventItem(
      childId,
      'delegation.task',
      'delegation',
      queued.task,
      queued.payload,
    );
  }

  /**
   * 子会话的运行结束：写 `run.ended`，再把 `delegation.done` 交给父会话（父会话没在运行时先开始一次，
   * 和真实服务一样由回执叫起）。`callId` 缺省是最近一次交给它的那一轮。
   */
  finishDelegation(
    childId: string,
    status: 'completed' | 'failed' | 'cancelled',
    finalText: string | null = null,
    error: string | null = null,
  ): void {
    const child = this.#sessions.get(childId);
    if (!child?.parent_id) throw new Error(`not a child session ${childId}`);
    if (child.harness !== 'native' && finalText)
      this.appendItem(childId, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: finalText }],
      });
    if (child.running_run_id)
      this.endRun(
        childId,
        status,
        status === 'failed' ? { code: 'B2201', message: error ?? '' } : null,
      );
    const task = [...this.#events]
      .reverse()
      .find(
        (event) =>
          event.sessionId === childId && event.kind === 'delegation.task',
      );
    const callId = task?.clientId.split(':')[2] ?? child.parent_call_id ?? '';
    this.#delegationDone(childId, callId, status, finalText, error);
  }

  /** 把一轮分派的 `delegation.done` 交给父会话；父会话没在运行时先开始一次，和真实服务一样由回执叫起。 */
  #delegationDone(
    childId: string,
    callId: string,
    status: 'completed' | 'failed' | 'cancelled',
    finalText: string | null,
    error: string | null,
  ): void {
    const child = this.#sessions.get(childId);
    const parent = child?.parent_id;
    if (!child || !parent) return;
    if (!this.#sessions.get(parent)?.running_run_id) this.startRun(parent);
    this.#eventItem(
      parent,
      'delegation.done',
      'delegation',
      `[delegation ${callId} ${child.agent} ${status}]\n${finalText ?? error ?? ''}`,
      {
        child_session_id: childId,
        call_id: callId,
        agent: child.agent,
        status,
        final_text: finalText,
        error,
      },
    );
  }

  /** 外部 Harness 输出一行：对象是解析好的 JSON 行，字符串是解析不了的原文。 */
  appendRaw(sessionId: string, line: Record<string, unknown> | string): number {
    const lines = this.#raw.get(sessionId) ?? [];
    this.#raw.set(sessionId, lines);
    const format =
      this.#sessions.get(sessionId)?.harness === 'antigravity'
        ? ANTIGRAVITY_FORMAT
        : CLAUDE_CODE_FORMAT;
    const base = {
      seq: lines.length,
      at: this.#stamp(),
      run_id: this.#runId(sessionId),
    };
    lines.push(
      typeof line === 'string'
        ? { ...base, format: 'text', text: line }
        : { ...base, format, line },
    );
    this.#update(sessionId, { raw_format: format });
    return base.seq;
  }

  rawLines(sessionId: string): readonly RawEnvelope[] {
    return this.#raw.get(sessionId) ?? [];
  }

  /** 一条带 `meta.event` 的事件输入（HTTP API 返回的样子），文字是 §3.3 的事件头加正文。 */
  #eventItem(
    sessionId: string,
    kind: string,
    source: string,
    body: string,
    payload: Json,
  ): void {
    const id = this.#events.length + 1;
    const runId = this.#runId(sessionId);
    const externalId = `${kind === 'delegation.task' ? 'task' : 'done'}:${sessionId}:${typeof payload.call_id === 'string' ? payload.call_id : ''}`;
    this.#events.push({
      id,
      sessionId,
      clientId: externalId,
      kind,
      channel: '',
      text: body,
      images: [],
      files: [],
      delivered: true,
      status: 'claimed',
      runId,
      error: null,
    });
    this.#trigger(runId, kind, false);
    this.#append(sessionId, 'item', {
      item: {
        type: 'message',
        role: 'user',
        content: [{ type: 'input_text', text: eventText(kind, '', body) }],
      },
      meta: {
        at: this.#stamp(),
        run_id: runId,
        input_id: `event:${id}`,
        event: { id, kind, source, external_id: externalId, payload },
      },
    });
  }

  /** `POST /v1/sessions/{id}/cancel`：没有在运行时 `{cancelled: false}`；子会话的父会话收到取消的回执。 */
  #cancelSession(id: string): Response {
    const session = this.#sessions.get(id);
    if (!session) return error(404, 'B2001', 'Session not found');
    if (!session.running_run_id) return ok({ cancelled: false });
    if (session.parent_id) this.finishDelegation(id, 'cancelled');
    else this.endRun(id, 'cancelled');
    return ok({ cancelled: true });
  }

  /** `GET /v1/sessions/{id}/raw?after=&limit=`：和真实服务一样，空页的 `last_seq` 是传入的 `after`。 */
  #rawRoute(id: string, query: URLSearchParams): Response {
    const session = this.#sessions.get(id);
    if (!session?.raw_format) return error(404, 'A0007', '没有原始记录');
    const after = intParam(query.get('after'), -1);
    const limit = intParam(query.get('limit'), 200);
    if (
      after === null ||
      after < -1 ||
      limit === null ||
      limit < 1 ||
      limit > 1000
    )
      return error(400, 'A0004', 'Invalid request');
    const rest = (this.#raw.get(id) ?? []).filter((line) => line.seq > after);
    const page = rest.slice(0, limit);
    return ok({
      format: session.raw_format,
      lines: page,
      last_seq: page.at(-1)?.seq ?? after,
      has_more_after: rest.length > limit,
    });
  }

  // ---- 定时器与待发送队列（测试和脚本用） ----

  /** 建一个定时器；缺省是一条明天 09:00（+08:00）触发的日程。 */
  createTimer(init: Partial<Timer> = {}): Timer {
    const kind = init.kind ?? 'schedule';
    const at = this.#stamp();
    const nextFireAt =
      init.next_fire_at === undefined
        ? '2026-11-24T01:00:00.000Z'
        : init.next_fire_at;
    const timer: Timer = {
      id: init.id ?? ++this.#timerCounter,
      kind,
      name: kind === 'schedule' ? '早间简报' : null,
      prompt: kind === 'schedule' ? '整理今天的邮件和日程' : '提醒我喝水',
      cron: kind === 'schedule' ? '0 9 * * *' : null,
      timezone: kind === 'schedule' ? 'Asia/Shanghai' : null,
      status: 'active',
      created_by: 'agent',
      session_id: null,
      last_fired_at: null,
      skipped: 0,
      created_at: at,
      ...init,
      next_fire_at: nextFireAt,
      next_fire_local: nextFireAt ? localIso(nextFireAt) : null,
    };
    this.#timerCounter = Math.max(this.#timerCounter, timer.id);
    this.#timers.push(timer);
    this.#touch('timer', String(timer.id));
    return { ...timer };
  }

  timer(id: number): Timer | undefined {
    const timer = this.#timers.find((entry) => entry.id === id);
    return timer && { ...timer };
  }

  /**
   * 模拟一个定时器到期：单次提醒回到设定它的会话，周期日程新建一个属于它的会话；写一条 `timer.due` 事件
   * 并开始一次运行（调用方用 `endRun` 结束它）。返回事件所在的会话和运行。
   */
  fireTimer(id: number): { sessionId: string; runId: string } {
    const timer = this.#timers.find((entry) => entry.id === id);
    if (!timer) throw new Error(`no timer ${id}`);
    const firedAt = timer.next_fire_at ?? this.#stamp();
    let sessionId = timer.session_id;
    if (timer.kind === 'schedule') {
      sessionId = this.createSession({
        title: `${timer.name} · 2026-11-24`,
        timer_id: timer.id,
        timer_name: timer.name,
      }).id;
    } else if (!sessionId) sessionId = this.createSession().id;
    const runId = this.startRun(sessionId);
    this.deliverEvent(sessionId, 'timer.due', timer.prompt, {
      timer_id: String(timer.id),
    });
    timer.last_fired_at = firedAt;
    if (timer.kind === 'followup') {
      timer.status = 'done';
      timer.next_fire_at = null;
      timer.next_fire_local = null;
    } else {
      const next = new Date(Date.parse(firedAt) + 86_400_000).toISOString();
      timer.next_fire_at = next;
      timer.next_fire_local = localIso(next);
    }
    this.#touch('timer', String(timer.id));
    return { sessionId, runId };
  }

  /** 加一行待发送队列；缺省是发往 App、已发出的主动消息。 */
  addOutbox(
    init: Partial<Omit<OutboxRow, 'id' | 'parts'>> & {
      session_id: string;
      parts?: { status: OutboxPartStatus }[];
    },
  ): OutboxRow & { session_id: string } {
    const id = ++this.#outboxCounter;
    const at = this.#stamp();
    const status = init.status ?? 'sent';
    const partStatus: OutboxPartStatus =
      status === 'sent'
        ? 'sent'
        : status === 'uncertain'
          ? 'uncertain'
          : status === 'dead'
            ? 'failed'
            : 'pending';
    const parts: OutboxPart[] = (init.parts ?? [{ status: partStatus }]).map(
      (part, index) => ({
        part: index,
        status: part.status,
        sending_at:
          part.status === 'sent' ||
          part.status === 'uncertain' ||
          part.status === 'sending'
            ? at
            : null,
        sent_at: part.status === 'sent' ? at : null,
      }),
    );
    const row = {
      kind: 'proactive' as OutboxKind,
      channel: 'app',
      text: '早上好，今天有两封需要回复的邮件。',
      not_before: at,
      attempts: 0,
      error: null,
      created_at: at,
      sent_at: status === 'sent' ? at : null,
      run_id: null,
      ...init,
      status,
      id,
      parts,
    };
    this.#outbox.push(row);
    this.#touch('outbox', String(id));
    return { ...row, parts: row.parts.map((part) => ({ ...part })) };
  }

  /** 发送失败（dead）或不确定是否送达（uncertain）的待发送队列行的 id。 */
  problemOutboxIds(): number[] {
    return this.#outbox
      .filter((row) => row.status === 'dead' || row.status === 'uncertain')
      .map((row) => row.id);
  }

  /** 最早建的会话的 id；一个会话也没有时为 null。 */
  firstSessionId(): string | null {
    return this.#sessions.keys().next().value ?? null;
  }

  /** 更新模型配置并写入 `models` 变更通知，和真实服务监测到模型配置变化时一致。 */
  setModelSource(source: ModelSource): void {
    this.modelSource = source;
    this.#touch('models', source.source);
  }

  /** 健康信息变了（场景切换）：写一条 `outbox` 变化，让正在长轮询的 App 重读健康信息。 */
  healthChanged(): void {
    this.#touch('outbox', '0');
  }

  /** 改一行待发送队列（例如把 `pending` 改成 `uncertain`），触发 `outbox` 变化。 */
  updateOutbox(
    id: number,
    patch: Partial<Omit<OutboxRow, 'id'>>,
  ): OutboxRow & { session_id: string } {
    const row = this.#outbox.find((entry) => entry.id === id);
    if (!row) throw new Error(`no outbox ${id}`);
    Object.assign(row, patch);
    this.#touch('outbox', String(id));
    return { ...row };
  }

  outboxRow(id: number): (OutboxRow & { session_id: string }) | undefined {
    const row = this.#outbox.find((entry) => entry.id === id);
    return row && { ...row, parts: row.parts.map((part) => ({ ...part })) };
  }

  // ---- 流式输出（§10.10） ----

  /** 正在输出一段文字：记进内存草稿，推给这个会话的全部连接。 */
  streamDelta(
    sessionId: string,
    kind: StreamKind,
    text: string,
    itemIndex = 0,
  ): void {
    const runId = this.#runId(sessionId);
    let draft = this.#drafts.get(sessionId);
    if (!draft || draft.runId !== runId) {
      draft = { runId, items: [] };
      this.#drafts.set(sessionId, draft);
    }
    const item = draft.items.find(
      (entry) => entry.kind === kind && entry.item_index === itemIndex,
    );
    if (item) item.text += text;
    else draft.items.push({ kind, item_index: itemIndex, text });
    this.#broadcast(sessionId, {
      event: 'delta',
      run_id: runId,
      kind,
      item_index: itemIndex,
      text,
    });
  }

  /** 模型请求重试：丢掉草稿。 */
  streamDiscard(sessionId: string): void {
    const runId = this.#drafts.get(sessionId)?.runId ?? this.#runId(sessionId);
    this.#drafts.delete(sessionId);
    this.#broadcast(sessionId, { event: 'discard', run_id: runId });
  }

  /** 这次模型请求的输出已经写进记录：清掉草稿，发 `end`。 */
  streamEnd(sessionId: string): void {
    const runId = this.#drafts.get(sessionId)?.runId ?? this.#runId(sessionId);
    this.#drafts.delete(sessionId);
    this.#broadcast(sessionId, { event: 'end', run_id: runId });
  }

  /** 内存草稿里的全文（测试检查用）。 */
  streamDraft(sessionId: string): StreamItem[] | null {
    const draft = this.#drafts.get(sessionId);
    return draft ? draft.items.map((item) => ({ ...item })) : null;
  }

  /** 往没有积压的流式输出连接发一行保活注释（真实服务只在队列空了 15 秒时发）。 */
  heartbeat(): void {
    for (const connections of this.#streams.values())
      for (const connection of connections)
        if (connection.idle()) connection.write(': keep-alive\n\n');
  }

  /** 原样往一个会话的连接里写文字（测试 SSE 分帧用）。 */
  streamRaw(sessionId: string, text: string): void {
    for (const connection of this.#streams.get(sessionId) ?? [])
      connection.write(text);
  }

  /** 这个会话现在连着几条流式输出。 */
  streamConnections(sessionId: string): number {
    return this.#streams.get(sessionId)?.size ?? 0;
  }

  /** 服务这一侧断开连接；不给会话时断开全部。`error` 见 `StreamConnection.close`。 */
  dropStreams(sessionId?: string, error = true): void {
    for (const [id, connections] of this.#streams)
      if (sessionId === undefined || id === sessionId)
        for (const connection of [...connections]) connection.close(error);
  }

  /** 模拟 changes 表 7 天前的行被清掉：之前的游标都会拿到 reset。 */
  pruneChanges(): void {
    this.#changes = [];
    this.#retainedFrom = this.#seq + 1;
  }

  /** 让所有挂着的长轮询立即返回（没有变化时 changes 为空）。 */
  releasePolls(): void {
    for (const wake of [...this.#waiters]) wake();
  }

  failNext(match: Matcher, failure: Failure): void {
    this.#failures.push({ match, failure });
  }

  /** 让匹配的请求挂起，直到 release；被取消时照常抛 AbortError。 */
  hold(match: Matcher): { release(): void } {
    let release = () => {};
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const entry = { match, gate };
    this.#holds.push(entry);
    return {
      release: () => {
        const index = this.#holds.indexOf(entry);
        if (index >= 0) this.#holds.splice(index, 1);
        release();
      },
    };
  }

  // ---- HTTP ----

  readonly fetch = async (
    input: string | URL | Request,
    init: RequestInit = {},
  ): Promise<Response> => {
    const req = input instanceof Request ? input : null;
    const url = new URL(
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.href
          : input.url,
    );
    const signal = init.signal ?? req?.signal ?? undefined;
    if (signal?.aborted) throw abortError();
    const headers = new Headers(init.headers ?? req?.headers);
    const method = (init.method ?? req?.method ?? 'GET').toUpperCase();
    const rawBody =
      typeof init.body === 'string'
        ? init.body
        : req && method !== 'GET' && method !== 'HEAD' && req.body !== null
          ? await req.clone().text()
          : null;
    const request: FakeRequest = {
      method,
      path: url.pathname,
      query: url.searchParams,
      body: rawBody !== null ? safeJson(rawBody) : null,
      authorization: headers.get('Authorization'),
    };
    this.requests.push(request);
    const held = this.#holds.find((entry) => entry.match(request));
    if (held) await raceAbort(held.gate, signal);
    if (this.mode === 'down') throw new TypeError('Failed to fetch');
    const failureIndex = this.#failures.findIndex((entry) =>
      entry.match(request),
    );
    if (failureIndex >= 0) {
      const entry = this.#failures.splice(failureIndex, 1)[0];
      if (entry) {
        const { failure } = entry;
        if (failure === 'network') throw new TypeError('Failed to fetch');
        return error(
          failure.status,
          failure.code,
          failure.message ?? 'Injected failure',
        );
      }
    }
    return this.handle(request, signal);
  };

  /** 处理一个已解析的请求；dev 脚本直接调用它。 */
  async handle(request: FakeRequest, signal?: AbortSignal): Promise<Response> {
    if (this.mode === 'unavailable')
      return error(503, 'B2011', 'Service unavailable');
    if (request.method === 'OPTIONS')
      return new Response(null, { status: 204 });
    if (!request.authorization?.startsWith('Bearer '))
      return error(401, 'A0005', 'Missing token');
    if (request.authorization.slice('Bearer '.length) !== this.token)
      return error(401, 'A0009', 'Invalid token');
    const write = request.method !== 'GET';
    if (write && this.mode === 'shutting-down')
      return error(503, 'B2011', 'Shutting down');
    const route = request.path.replace(/^\/v1/, '');
    if (!request.path.startsWith('/v1/'))
      return error(404, 'A0007', 'Not found');
    const parts = route.split('/').filter(Boolean).map(decodeURIComponent);
    const [head, id, sub, ...rest] = parts;
    if (head === 'health' && parts.length === 1 && request.method === 'GET')
      return ok(this.#health());
    if (head === 'changes' && parts.length === 1 && request.method === 'GET')
      return this.#changesRoute(request.query, signal);
    if (head === 'events' && parts.length === 2 && request.method === 'GET') {
      const event = this.#events.find(
        (entry) => String(entry.id) === id && entry.kind === 'owner.message',
      );
      if (!event) return error(404, 'A0007', 'Event not found');
      return ok({
        event_id: event.id,
        client_id: event.clientId,
        session_id: event.sessionId,
        kind: event.kind,
        status: event.status,
        run_id: event.runId,
        error: event.error,
      });
    }
    if (head === 'memory' || head === 'instructions')
      return this.memory.handle(request, parts);
    if (head === 'workbench') return this.workbench.handle(request, parts);
    if (head === 'models' && parts.length === 1 && request.method === 'GET')
      return ok(structuredClone(this.modelSource));
    if (head === 'agents' && parts.length === 1 && request.method === 'GET')
      return ok({ items: this.agents.map((agent) => ({ ...agent })) });
    if (head === 'runs') return this.#runsRoute(request, parts);
    if (head === 'timers') return this.#timersRoute(request, parts);
    if (head === 'outbox') return this.#outboxRoute(request, parts);
    if (head === 'approvals') return this.#approvalsRoute(request, parts);
    if (
      head === 'dream' &&
      id === 'runs' &&
      parts.length === 2 &&
      request.method === 'GET'
    )
      return this.#dreamRunsRoute(request.query);
    if (head !== 'sessions') return error(404, 'A0007', 'Not found');
    if (parts.length === 1) {
      if (request.method === 'GET') return this.#listSessions(request.query);
      if (request.method === 'POST') {
        const body = (request.body ?? {}) as Json;
        const session = this.createSession({ title: titleOf(request.body) });
        if (typeof body.botId === 'string') {
          this.workbench.ensureSessionMeta(session.id, {
            botId: body.botId,
            projectId:
              typeof body.projectId === 'string' ? body.projectId : null,
            branch: typeof body.branch === 'string' ? body.branch : 'master',
            model: typeof body.model === 'string' ? body.model : undefined,
            effort:
              typeof body.effort === 'string'
                ? (body.effort as 'medium')
                : undefined,
            fast: typeof body.fast === 'boolean' ? body.fast : false,
            perm:
              body.perm === 'ask' ||
              body.perm === 'default' ||
              body.perm === 'turbo'
                ? body.perm
                : 'default',
          });
          this.#touch('workbench', 'state');
        }
        return ok(session, 201);
      }
    }
    if (id === 'new-message' && parts.length === 2 && request.method === 'POST')
      return this.#newMessage(request.body);
    if (id === undefined) return error(404, 'A0007', 'Not found');
    const session = this.#sessions.get(id);
    if (!session) return error(404, 'B2001', 'Session not found');
    if (parts.length === 2) {
      if (request.method === 'GET') return ok(this.#enrichSession(session));
      if (request.method === 'PATCH') {
        if (session.parent_id !== null)
          return error(403, 'A0006', 'Child session is read-only');
        const title = titleOf(request.body);
        if (!title || title.length > 80)
          return error(400, 'A0004', 'Invalid request');
        return ok(this.#update(id, { title }));
      }
      if (request.method === 'DELETE') {
        this.#sessions.delete(id);
        this.#records.delete(id);
        this.workbench.sessionMeta.delete(id);
        this.workbench.comments = this.workbench.comments.filter(
          (c) => c.sessionId !== id,
        );
        this.#touch('session', id);
        this.#touch('workbench', 'state');
        return ok({ deleted: id });
      }
    }
    if (sub === 'fork' && parts.length === 3 && request.method === 'POST') {
      const body = (request.body ?? {}) as {
        upToSeq?: number;
        title?: string;
      };
      const sourceMeta = this.workbench.ensureSessionMeta(id);
      const forked = this.createSession({
        title: body.title || `${session.title ?? '新对话'} (分支)`,
      });
      const srcRecords = this.#records.get(id) ?? [];
      const upToSeq = body.upToSeq;
      const limit =
        typeof upToSeq === 'number'
          ? srcRecords.filter((r) => r.seq <= upToSeq)
          : srcRecords;
      this.#records.set(
        forked.id,
        structuredClone(limit).map((r, i) => ({ ...r, seq: i + 1 })),
      );
      this.workbench.setSessionMeta({
        ...sourceMeta,
        sessionId: forked.id,
        isHome: false,
        pinned: false,
        unread: false,
      });
      this.#touch('session', forked.id);
      this.#touch('workbench', 'state');
      return ok(forked, 201);
    }
    if (sub === 'rewind' && parts.length === 3 && request.method === 'POST') {
      const body = (request.body ?? {}) as { fromSeq?: number };
      const list = this.#records.get(id) ?? [];
      const fromSeq = body.fromSeq;
      const cutAt =
        typeof fromSeq === 'number'
          ? list.findIndex((r) => r.seq >= fromSeq)
          : -1;
      const removed = cutAt >= 0 ? list.splice(cutAt) : [];
      this.#touch('session', id);
      return ok({ removedCount: removed.length, restoredRecords: removed });
    }
    if (sub === 'restore' && parts.length === 3 && request.method === 'POST') {
      const body = (request.body ?? {}) as { records?: RecordLine[] };
      const list = this.#records.get(id) ?? [];
      const toAdd = Array.isArray(body.records) ? body.records : [];
      for (const rec of toAdd) {
        list.push({ ...rec, seq: list.length + 1 });
      }
      this.#touch('session', id);
      return ok({ restored: toAdd.length });
    }
    if (sub === 'compact' && parts.length === 3 && request.method === 'POST') {
      const meta = this.workbench.ensureSessionMeta(id);
      const before = meta.ctxTokens;
      const after = Math.min(before, 49.2);
      meta.ctxTokens = after;
      meta.ctxPrevTokens = after;
      this.#append(id, 'compaction', {
        tokens_before: Math.round(before * 1000),
        summary: `Compacted ${before.toFixed(1)}k → ${after.toFixed(1)}k`,
      });
      this.#touch('session', id);
      this.#touch('workbench', 'state');
      return ok({ before, after });
    }
    if (sub === 'records' && parts.length === 3 && request.method === 'GET')
      return this.#recordsRoute(id, request.query);
    if (sub === 'stream' && parts.length === 3 && request.method === 'GET')
      return this.#streamRoute(id, signal);
    if (sub === 'raw' && parts.length === 3 && request.method === 'GET')
      return this.#rawRoute(id, request.query);
    if (sub === 'cancel' && parts.length === 3 && request.method === 'POST')
      return this.#cancelSession(id);
    if (sub === 'outbox' && parts.length === 3 && request.method === 'GET')
      return ok({
        items: this.#outbox
          .filter((row) => row.session_id === id)
          .map(({ session_id: _session, ...row }) => outboxJson(row)),
      });
    if (sub === 'messages' && parts.length === 3 && request.method === 'POST') {
      if (session.parent_id !== null)
        return error(403, 'A0006', 'Child sessions do not accept messages');
      return this.#postMessage(id, request.body);
    }
    if (sub === 'images' && rest.length === 2 && request.method === 'GET') {
      const image = this.#images.get(`${id}/${rest[0]}/${rest[1]}`);
      if (!image) return error(404, 'A0007', 'Image not found');
      const bytes = Uint8Array.from(atob(image.data), (char) =>
        char.charCodeAt(0),
      );
      return new Response(bytes, {
        status: 200,
        headers: { 'Content-Type': image.media_type },
      });
    }
    return error(404, 'A0007', 'Not found');
  }

  // ---- 路由 ----

  async #changesRoute(
    query: URLSearchParams,
    signal?: AbortSignal,
  ): Promise<Response> {
    const after = intParam(query.get('after'), 0);
    const wait = intParam(query.get('wait'), 25);
    if (after === null || after < 0 || wait === null || wait < 0 || wait > 25)
      return error(400, 'A0004', 'Invalid request');
    if (after === 0) return ok({ seq: this.#seq, reset: false, changes: [] });
    if (after < this.#retainedFrom - 1)
      return ok({ seq: this.#seq, reset: true, changes: [] });
    if (!this.#changes.some((change) => change.seq > after) && wait > 0) {
      this.pollsWaiting += 1;
      try {
        await new Promise<void>((resolve, reject) => {
          let cancelTimer = () => {};
          const done = () => {
            this.#waiters.delete(done);
            signal?.removeEventListener('abort', onAbort);
            cancelTimer();
            resolve();
          };
          const onAbort = () => {
            this.#waiters.delete(done);
            cancelTimer();
            reject(abortError());
          };
          this.#waiters.add(done);
          signal?.addEventListener('abort', onAbort, { once: true });
          if (this.#waitTimer) cancelTimer = this.#waitTimer(wait * 1000, done);
        });
      } finally {
        this.pollsWaiting -= 1;
      }
      if (this.mode === 'down') throw new TypeError('Failed to fetch');
    }
    const latest = new Map<string, Change>();
    for (const change of this.#changes)
      if (change.seq > after)
        latest.set(`${change.entity}\n${change.entity_id}`, change);
    const rows = [...latest.values()].sort((a, b) => a.seq - b.seq);
    const page = rows.slice(0, 500);
    const lastPage = page[page.length - 1];
    const seq = rows.length > 500 && lastPage ? lastPage.seq : this.#seq;
    return ok({ seq, reset: false, changes: page });
  }

  /**
   * SSE：连上时有草稿就先发 `full`，之后推增量；客户端断开（signal）时移除连接。
   * 每个连接一个最多 `STREAM_BACKLOG` 条的队列，客户端读一条取一条；满了就丢掉积压，
   * 改放一条当前全文的 `full`（这时已没有草稿，就放这条事件本身）。保活注释只在队列空时写。
   */
  #streamRoute(sessionId: string, signal?: AbortSignal): Response {
    const encoder = new TextEncoder();
    const connections =
      this.#streams.get(sessionId) ?? new Set<StreamConnection>();
    this.#streams.set(sessionId, connections);
    const queue: string[] = [];
    let open = true;
    let failed = false;
    // 客户端正在等下一条（pull 挂着）时，新来的直接交给它，和写进套接字一样不经过队列。
    let waiting: (() => void) | null = null;
    const notify = () => {
      const resolve = waiting;
      waiting = null;
      resolve?.();
    };
    const push = (text: string) => {
      if (waiting && !queue.length && controllerRef) {
        controllerRef.enqueue(encoder.encode(text));
        notify();
      } else {
        queue.push(text);
        notify();
      }
    };
    const connection: StreamConnection = {
      send: (event) => {
        if (!open) return;
        if (queue.length >= STREAM_BACKLOG) {
          queue.length = 0;
          const draft = this.#drafts.get(sessionId);
          push(sseText(draft ? fullEvent(draft) : event));
        } else push(sseText(event));
      },
      write: (text) => {
        if (open) push(text);
      },
      idle: () => queue.length === 0,
      close: (error = false) => {
        if (!open) return;
        open = false;
        failed = error;
        remove();
        notify();
      },
    };
    const remove = () => {
      connections.delete(connection);
      if (!connections.size && this.#streams.get(sessionId) === connections)
        this.#streams.delete(sessionId);
      signal?.removeEventListener('abort', onAbort);
    };
    let controllerRef: ReadableStreamDefaultController<Uint8Array> | null =
      null;
    const onAbort = () => {
      open = false;
      remove();
      notify();
      try {
        controllerRef?.error(abortError());
      } catch {
        // 已经关掉了。
      }
    };
    const body = new ReadableStream<Uint8Array>(
      {
        start: (controller) => {
          controllerRef = controller;
          connections.add(connection);
          const draft = this.#drafts.get(sessionId);
          if (draft) connection.send(fullEvent(draft));
        },
        pull: async (controller) => {
          const isOpen = () => open;
          if (!queue.length && isOpen()) {
            await new Promise<void>((resolve) => {
              waiting = resolve;
            });
            // `push` 已经直接交给了客户端。
            if (!queue.length && isOpen()) return;
          }
          if (signal?.aborted) return;
          const text = queue.shift();
          if (text !== undefined) controller.enqueue(encoder.encode(text));
          else if (failed) controller.error(new TypeError('network error'));
          else controller.close();
        },
        cancel: () => {
          open = false;
          remove();
          notify();
        },
      },
      { highWaterMark: 0 },
    );
    signal?.addEventListener('abort', onAbort, { once: true });
    return new Response(body, {
      status: 200,
      headers: {
        'Content-Type': 'text/event-stream; charset=utf-8',
        'Cache-Control': 'no-cache',
        'X-Accel-Buffering': 'no',
      },
    });
  }

  #broadcast(sessionId: string, event: StreamEvent): void {
    for (const connection of this.#streams.get(sessionId) ?? [])
      connection.send(event);
  }

  #listSessions(query: URLSearchParams): Response {
    const limit = intParam(query.get('limit'), 50);
    if (limit === null || limit < 1 || limit > 200)
      return error(400, 'A0004', 'Invalid request');
    const offset = cursorOffset(query.get('cursor'));
    if (offset === null) return error(400, 'A0004', 'Invalid request');
    const parent = query.get('parent') ?? 'root';
    const timer = query.get('timer');
    const agent = query.get('agent');
    const items = [...this.#sessions.values()]
      .filter((session) =>
        parent === 'root'
          ? session.parent_id === null
          : session.parent_id === parent,
      )
      .filter((session) => timer === null || String(session.timer_id) === timer)
      .filter((session) => agent === null || session.agent === agent)
      .sort((a, b) =>
        a.updated_at === b.updated_at
          ? b.id.localeCompare(a.id)
          : b.updated_at.localeCompare(a.updated_at),
      );
    const page = items
      .slice(offset, offset + limit)
      .map((session) => this.#enrichSession(session));
    const next = offset + limit < items.length ? `o:${offset + limit}` : null;
    return ok({ items: page, next_cursor: next });
  }

  #recordsRoute(id: string, query: URLSearchParams): Response {
    const limit = intParam(query.get('limit'), 200);
    const after = intParam(query.get('after'), -1);
    const before = intParam(query.get('before'), -1);
    if (
      limit === null ||
      limit < 1 ||
      limit > 1000 ||
      after === null ||
      (query.has('after') && after < -1) ||
      before === null ||
      (query.has('before') && before < 0)
    )
      return error(400, 'A0004', 'Invalid request');
    const lines = this.#records.get(id) ?? [];
    let page: RecordLine[];
    if (query.has('after'))
      page = lines.filter((line) => line.seq > after).slice(0, limit);
    else if (query.has('before')) {
      const older = lines.filter((line) => line.seq < before);
      page = older.slice(Math.max(0, older.length - limit));
    } else page = lines.slice(Math.max(0, lines.length - limit));
    const first = page[0]?.seq ?? null;
    const last = page[page.length - 1]?.seq ?? null;
    const lastAll = lines[lines.length - 1]?.seq ?? -1;
    return ok({
      records: page,
      first_seq: first,
      last_seq: last,
      // 空页：只有 after 查询时，after 及之前还有记录。
      has_more_before:
        first !== null
          ? first > 0
          : query.has('after') && lines.some((line) => line.seq <= after),
      has_more_after: last !== null ? last < lastAll : false,
    });
  }

  #postMessage(sessionId: string, body: unknown): Response {
    const parsed = parseMessage(body);
    if (typeof parsed === 'string')
      return error(400, 'A0004', 'Invalid request');
    const existing = this.#events.find(
      (event) =>
        event.clientId === parsed.client_id && event.kind === 'owner.message',
    );
    if (existing) return ok({ event_id: existing.id, duplicate: true }, 202);
    const id = this.#pushEvent(sessionId, parsed);
    this.#onMessage?.(sessionId, id);
    return ok({ event_id: id, duplicate: false }, 202);
  }

  #newMessage(body: unknown): Response {
    const parsed = parseMessage(body);
    if (typeof parsed === 'string')
      return error(400, 'A0004', 'Invalid request');
    const existing = this.#events.find(
      (event) =>
        event.clientId === parsed.client_id && event.kind === 'owner.message',
    );
    if (existing)
      return ok(
        { session: this.session(existing.sessionId), event_id: existing.id },
        202,
      );
    const session = this.createSession();
    const id = this.#pushEvent(session.id, parsed);
    this.#onMessage?.(session.id, id);
    return ok({ session: this.session(session.id), event_id: id }, 202);
  }

  // ---- 任务、定时器、待发送队列的路由（§10.5） ----

  /** `?cursor=&limit=` 的翻页：cursor 是已经返回的条数。 */
  #paginate(query: URLSearchParams, items: unknown[]): Response {
    const limit = intParam(query.get('limit'), 50);
    if (limit === null || limit < 1 || limit > 200)
      return error(400, 'A0004', 'Invalid request');
    const offset = cursorOffset(query.get('cursor'));
    if (offset === null) return error(400, 'A0004', 'Invalid request');
    const page = items.slice(offset, offset + limit);
    const next = offset + limit < items.length ? `o:${offset + limit}` : null;
    return ok({ items: page, next_cursor: next });
  }

  #runsRoute(request: FakeRequest, parts: string[]): Response {
    if (parts.length === 1 && request.method === 'GET') {
      const status = request.query.get('status');
      const session = request.query.get('session');
      const valid = [
        'running',
        'completed',
        'failed',
        'cancelled',
        'interrupted',
      ];
      if (status !== null && !valid.includes(status))
        return error(400, 'A0004', 'Invalid request');
      const items = this.#runs
        .filter((run) => status === null || run.status === status)
        .filter((run) => session === null || run.session_id === session)
        .map((run) => ({ ...run }))
        .reverse();
      return this.#paginate(request.query, items);
    }
    if (
      parts.length === 3 &&
      parts[2] === 'cancel' &&
      request.method === 'POST'
    ) {
      const run = this.#runs.find((entry) => entry.id === parts[1]);
      if (!run) return error(404, 'A0007', 'Run not found');
      if (run.status !== 'running')
        return error(409, 'A0006', 'Run already ended');
      return this.#cancelSession(run.session_id);
    }
    return error(404, 'A0007', 'Not found');
  }

  #timersRoute(request: FakeRequest, parts: string[]): Response {
    if (parts.length === 1 && request.method === 'GET') {
      const statuses = request.query
        .getAll('status')
        .flatMap((value) => value.split(','))
        .filter(Boolean);
      const kind = request.query.get('kind');
      const validStatuses = ['active', 'paused', 'done', 'cancelled'];
      if (
        statuses.some((s) => !validStatuses.includes(s)) ||
        (kind !== null && kind !== 'followup' && kind !== 'schedule')
      )
        return error(400, 'A0004', 'Invalid request');
      const items = this.#timers
        .filter(
          (timer) => statuses.length === 0 || statuses.includes(timer.status),
        )
        .filter((timer) => kind === null || timer.kind === kind)
        .map((timer) => ({ ...timer }))
        .sort((a, b) => b.id - a.id);
      return this.#paginate(request.query, items);
    }
    if (parts.length !== 2) return error(404, 'A0007', 'Not found');
    const timer = this.#timers.find((entry) => String(entry.id) === parts[1]);
    if (!timer) return error(404, 'A0007', 'Timer not found');
    if (request.method === 'PATCH') {
      const body = request.body as { status?: unknown } | null;
      if (
        !body ||
        Object.keys(body).length !== 1 ||
        (body.status !== 'paused' && body.status !== 'active')
      )
        return error(400, 'A0004', 'Invalid request');
      // 与真实服务一致：已经是目标状态、或定时器已结束，都是 409。
      if (timer.status === body.status || isEndedTimer(timer))
        return error(409, 'A0006', '定时器状态不允许此操作');
      timer.status = body.status;
      this.#touch('timer', String(timer.id));
      return ok({ ...timer });
    }
    if (request.method === 'DELETE') {
      if (timer.created_by === 'system')
        return error(409, 'A0006', '系统日程不能删除');
      if (isEndedTimer(timer))
        return error(409, 'A0006', '定时器状态不允许此操作');
      timer.status = 'cancelled';
      timer.next_fire_at = null;
      timer.next_fire_local = null;
      this.#touch('timer', String(timer.id));
      return ok({ id: timer.id, status: 'cancelled' });
    }
    return error(404, 'A0007', 'Not found');
  }

  #outboxRoute(request: FakeRequest, parts: string[]): Response {
    if (parts.length === 1 && request.method === 'GET') {
      const kind = request.query.get('kind');
      const status = request.query.get('status');
      if (
        (kind !== null &&
          !['reply', 'message', 'proactive', 'notice', 'approval'].includes(
            kind,
          )) ||
        (status !== null &&
          !['pending', 'sent', 'uncertain', 'dead', 'cancelled'].includes(
            status,
          ))
      )
        return error(400, 'A0004', 'Invalid request');
      const items = this.#outbox
        .filter((row) => kind === null || row.kind === kind)
        .filter((row) => status === null || row.status === status)
        .map((row) => outboxJson(row))
        .sort((a, b) => b.id - a.id);
      return this.#paginate(request.query, items);
    }
    if (
      parts.length === 3 &&
      parts[2] === 'resolve' &&
      request.method === 'POST'
    ) {
      const row = this.#outbox.find((entry) => String(entry.id) === parts[1]);
      if (!row) return error(404, 'A0007', 'Outbox entry not found');
      const action = (request.body as { action?: unknown } | null)?.action;
      if (action !== 'mark_sent' && action !== 'resend')
        return error(400, 'A0004', 'Invalid request');
      if (row.status !== 'uncertain')
        return error(409, 'A0006', 'Delivery is not uncertain');
      const part = row.parts.find((entry) => entry.status === 'uncertain');
      if (part) {
        if (action === 'mark_sent') {
          part.status = 'sent';
          part.sent_at = this.#stamp();
        } else {
          part.status = 'pending';
          part.sending_at = null;
        }
      }
      row.attempts = 0;
      const done = row.parts.every((entry) => entry.status === 'sent');
      row.status = done ? 'sent' : 'pending';
      if (done) row.sent_at = this.#stamp();
      this.#touch('outbox', String(row.id));
      return ok(outboxJson(row));
    }
    return error(404, 'A0007', 'Not found');
  }

  #approvalsRoute(request: FakeRequest, parts: string[]): Response {
    if (parts.length === 1 && request.method === 'GET') {
      const items = this.approvals.list(request.query.get('status'));
      if (!items) return error(400, 'A0004', 'Invalid request');
      const excluded = new Set(
        request.query
          .getAll('exclude_status')
          .flatMap((value) => value.split(','))
          .filter(Boolean),
      );
      const filtered =
        excluded.size > 0
          ? items.filter((item) => !excluded.has(item.status))
          : items;
      return this.#paginate(request.query, filtered);
    }
    if (parts.length === 2 && request.method === 'POST') {
      const rawId = parts[1];
      const id = rawId && /^\d+$/.test(rawId) ? Number(rawId) : null;
      // 和真实服务一样：请求体恰好只有 `decision`，多一个字段也是 400。
      const body = request.body as Record<string, unknown> | null;
      const decision = body?.decision;
      if (
        !body ||
        typeof body !== 'object' ||
        Object.keys(body).length !== 1 ||
        (decision !== 'allow' && decision !== 'deny')
      )
        return error(400, 'A0004', 'Invalid request');
      if (id === null || !this.approvals.get(id))
        return error(404, 'A0007', 'Approval not found');
      try {
        return ok(this.approvals.answer(id, decision === 'allow', 'app'));
      } catch (reason) {
        if (reason instanceof AlreadyAnswered)
          return error(409, 'B2013', 'Approval already answered');
        throw reason;
      }
    }
    return error(404, 'A0007', 'Not found');
  }

  // ---- 内部 ----

  #pushEvent(
    sessionId: string,
    message: {
      client_id: string;
      text: string;
      images: PendingEvent['images'];
      files: PendingEvent['files'];
    },
  ): number {
    const id = this.#events.length + 1;
    this.#events.push({
      id,
      sessionId,
      clientId: message.client_id,
      kind: 'owner.message',
      channel: 'app',
      text: message.text,
      images: message.images,
      files: message.files,
      delivered: false,
      status: 'pending',
      runId: null,
      error: null,
    });
    return id;
  }

  #enrichSession(session: Session): Session {
    let runningChildren = 0;
    for (const candidate of this.#sessions.values()) {
      if (
        candidate.parent_id === session.id &&
        candidate.running_run_id !== null
      ) {
        runningChildren += 1;
      }
    }
    const timer =
      session.timer_id !== null
        ? this.#timers.find((t) => t.id === session.timer_id)
        : undefined;
    return {
      ...session,
      running_child_count: runningChildren,
      is_system_timer: timer?.created_by === 'system',
    };
  }

  #dreamRunsRoute(query: URLSearchParams): Response {
    const dreamTimer = this.#timers.find(
      (t) => t.created_by === 'system' && t.name === 'dream',
    );
    const sessions = dreamTimer
      ? [...this.#sessions.values()]
          .filter((s) => s.timer_id === dreamTimer.id)
          .sort((a, b) => b.created_at.localeCompare(a.created_at))
      : [];
    const items = sessions.map((s) => {
      const { writes, deletes } = extractDreamChanges(
        this.#records.get(s.id) ?? [],
      );
      return {
        session_id: s.id,
        title: s.title,
        created_at: s.created_at,
        updated_at: s.updated_at,
        running: s.running_run_id !== null,
        running_run_id: s.running_run_id,
        last_run_status: s.last_run_status ?? null,
        writes,
        deletes,
      };
    });
    return this.#paginate(query, items);
  }

  #health(): Health {
    const counts: Health['counts'] = {
      running_runs: [...this.#sessions.values()].filter((s) => s.running_run_id)
        .length,
      pending_events: this.#events.filter((event) => !event.delivered).length,
      outbox_pending: this.#outbox.filter((row) => row.status === 'pending')
        .length,
      outbox_dead: this.#outbox.filter((row) => row.status === 'dead').length,
      outbox_uncertain: this.#outbox.filter((row) => row.status === 'uncertain')
        .length,
      approvals_pending: this.approvalsSupported
        ? this.approvals.pendingCount()
        : null,
    };
    // 和真实服务一样：模型配置出错、飞书或 QQ 启用了但没连上、有 dead 或 uncertain 的待发送队列行。
    const degraded =
      !this.modelSource.ok ||
      counts.outbox_dead > 0 ||
      counts.outbox_uncertain > 0 ||
      (this.feishu !== null && this.feishu.enabled && !this.feishu.connected) ||
      (this.qq !== null &&
        this.qq !== undefined &&
        this.qq.enabled &&
        !this.qq.connected);
    return {
      status: degraded ? 'degraded' : 'ok',
      version: '0.3.0-fake',
      started_at: new Date(START).toISOString(),
      timezone: 'Asia/Shanghai',
      model_source: {
        source: this.modelSource.source,
        ok: this.modelSource.ok,
        error: this.modelSource.error,
        primary: this.modelSource.primary,
      },
      connectors: { feishu: this.feishu, qq: this.qq },
      counts,
      quiet_hours: this.quietHours,
    };
  }

  #append(sessionId: string, kind: RecordLine['kind'], data: unknown): number {
    if (!this.#sessions.has(sessionId))
      throw new Error(`no session ${sessionId}`);
    let lines = this.#records.get(sessionId);
    if (!lines) {
      const session = this.#sessions.get(sessionId);
      if (!session) throw new Error(`no session ${sessionId}`);
      lines = [
        {
          seq: 0,
          kind: 'session.created',
          data: {
            v: 3,
            id: sessionId,
            created_at: session.created_at,
            cwd: session.cwd,
            agent: session.agent,
            model: null,
            harness: session.harness,
          },
        },
      ];
      this.#records.set(sessionId, lines);
    }
    const seq = lines.length;
    lines.push({ seq, kind, data } as RecordLine);
    this.#update(sessionId, {});
    return seq;
  }

  #update(id: string, patch: Partial<Session>): Session {
    const session = this.#sessions.get(id);
    if (!session) throw new Error(`no session ${id}`);
    const next = { ...session, ...patch, updated_at: this.#stamp() };
    this.#sessions.set(id, next);
    this.#touch('session', id);
    return { ...next };
  }

  /** 给一次任务记上它领取的事件种类（去重）；`attended` 为 true 时是用户的消息，有人在等。 */
  #trigger(runId: string, kind: string, attended: boolean): void {
    const run = this.#runs.find((entry) => entry.id === runId);
    if (!run) return;
    if (!run.trigger_kinds.includes(kind)) run.trigger_kinds.push(kind);
    if (attended) run.attended = true;
  }

  #runId(sessionId: string): string {
    const session = this.#sessions.get(sessionId);
    if (session?.running_run_id) return session.running_run_id;
    return '0'.repeat(32);
  }

  #touch(entity: string, id: string, sessionId: string | null = null): void {
    this.#seq += 1;
    this.#changes.push({
      seq: this.#seq,
      entity,
      entity_id: id,
      session_id: sessionId,
    });
    for (const wake of [...this.#waiters]) wake();
  }

  #stamp(): string {
    return this.#now().toISOString();
  }

  #sessionId(): string {
    const ms = START.toString(16).padStart(12, '0');
    return `${ms}${(++this.#sessionCounter).toString(16).padStart(20, '0')}`;
  }
}

/** 一行待发送队列的 JSON：分片拷一份，不暴露内部状态。 */
function outboxJson<T extends OutboxRow>(row: T): T {
  return { ...row, parts: row.parts.map((part) => ({ ...part })) };
}

/** UTC 时刻 -> 服务时区（Asia/Shanghai，+08:00）的本地时间文本，和真实服务的 `next_fire_local` 一样带偏移。 */
function localIso(utc: string): string {
  const shifted = new Date(Date.parse(utc) + 8 * 3_600_000).toISOString();
  return `${shifted.slice(0, 19)}+08:00`;
}

function inboxPath(name: string): string {
  return `workspace/inbox/20261123-160005-${name}`;
}

/** base64 解码后的字节数（不计末尾的 `=`）。 */
function fileBytes(data: string): number {
  return Math.floor((data.replace(/=+$/, '').length * 3) / 4);
}

/** §3.3 的事件头加正文。 */
export function eventText(
  kind: string,
  channel: string,
  text: string,
  files: { name: string; data: string }[] = [],
): string {
  const lines = [
    text,
    ...files.map(
      (file) =>
        `[file] ${inboxPath(file.name)} (${file.name}, ${fileBytes(file.data)} bytes)`,
    ),
  ].filter(Boolean);
  const channelAttr = channel ? ` channel="${channel}"` : '';
  const reply = kind === 'owner.message' ? 'expected' : 'not_expected';
  return `<event kind="${kind}"${channelAttr} time="2026-11-23 16:00 +08:00 Mon" reply="${reply}">\n${lines.join('\n')}\n</event>`;
}

function fullEvent(draft: StreamDraft): StreamEvent {
  return {
    event: 'full',
    run_id: draft.runId,
    items: draft.items.map((item) => ({ ...item })),
  };
}

/** 一个 SSE 事件：`event:` 取事件名，`data:` 是一行 JSON。 */
function sseText(event: StreamEvent): string {
  return `event: ${event.event}\ndata: ${JSON.stringify(event)}\n\n`;
}

function parseMessage(body: unknown):
  | {
      client_id: string;
      text: string;
      images: PendingEvent['images'];
      files: PendingEvent['files'];
    }
  | string {
  if (!body || typeof body !== 'object') return 'body must be an object';
  const value = body as Json;
  if (
    typeof value.client_id !== 'string' ||
    !/^[0-9a-f-]{36}$/i.test(value.client_id)
  )
    return 'client_id must be a UUID';
  if (typeof value.text !== 'string') return 'text must be a string';
  const images = Array.isArray(value.images)
    ? (value.images as PendingEvent['images'])
    : [];
  const files = Array.isArray(value.files)
    ? (value.files as PendingEvent['files'])
    : [];
  if (!value.text && !images.length && !files.length)
    return 'text, images and files cannot all be empty';
  return { client_id: value.client_id, text: value.text, images, files };
}

function titleOf(body: unknown): string | null {
  if (!body || typeof body !== 'object') return null;
  const title = (body as Json).title;
  return typeof title === 'string' ? title : null;
}

function isEndedTimer(timer: Timer): boolean {
  return timer.status === 'done' || timer.status === 'cancelled';
}

/** 列表的游标是模拟服务自己发的 `o:<偏移>`；没给或空串是第一页，别的写法和真实服务一样是 400。 */
function cursorOffset(cursor: string | null): number | null {
  if (cursor === null || cursor === '') return 0;
  return /^o:\d+$/.test(cursor) ? Number(cursor.slice(2)) : null;
}

/** 整数参数：没给用缺省值；给了但不是整数（包括空串）为 null，由调用方回 400，和真实服务一致。 */
function intParam(value: string | null, fallback: number): number | null {
  if (value === null) return fallback;
  return /^-?\d+$/.test(value) ? Number(value) : null;
}

function safeJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

function ok(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });
}

function error(status: number, code: string, message: string): Response {
  return ok({ error: { code, message, details: {} } }, status);
}

function abortError(): Error {
  return new DOMException('The operation was aborted.', 'AbortError');
}

function raceAbort(gate: Promise<void>, signal?: AbortSignal): Promise<void> {
  if (!signal) return gate;
  return new Promise((resolve, reject) => {
    const onAbort = () => {
      reject(abortError());
    };
    signal.addEventListener('abort', onAbort, { once: true });
    void gate.then(() => {
      signal.removeEventListener('abort', onAbort);
      resolve();
    });
  });
}

function extractDreamChanges(records: readonly RecordLine[]): {
  writes: { name: string; operation?: string | null }[];
  deletes: string[];
} {
  const calls = new Map<
    string,
    { name: string; args: Record<string, unknown> }
  >();
  const ops = new Map<
    string,
    { kind: 'write'; operation: string | null } | { kind: 'delete' }
  >();
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const item = line.data.item;
    if (item.type === 'function_call') {
      try {
        const parsed = JSON.parse(item.arguments) as unknown;
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
          calls.set(item.call_id, {
            name: item.name,
            args: parsed as Record<string, unknown>,
          });
        }
      } catch {
        // ignore malformed args
      }
    } else if (
      item.type === 'function_call_output' &&
      line.data.meta.outcome === 'success'
    ) {
      const call = calls.get(item.call_id);
      if (!call) continue;
      const topic = typeof call.args.name === 'string' ? call.args.name : null;
      if (!topic) continue;
      if (call.name === 'memory_write') {
        const text = typeof item.output === 'string' ? item.output : '';
        const operation = /^Created memory/i.test(text)
          ? 'created'
          : /^Updated memory/i.test(text)
            ? 'updated'
            : null;
        ops.set(topic, { kind: 'write', operation });
      } else if (call.name === 'memory_delete') {
        ops.set(topic, { kind: 'delete' });
      }
    }
  }
  const writes: { name: string; operation?: string | null }[] = [];
  const deletes: string[] = [];
  for (const [name, op] of ops) {
    if (op.kind === 'write') writes.push({ name, operation: op.operation });
    else deletes.push(name);
  }
  return { writes, deletes };
}
