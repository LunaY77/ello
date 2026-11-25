/**
 * 外壳 HTTP API（`/v1`）的请求与响应类型，按契约 §10 与会话记录第 3 版（§4）手写。
 * 字段名保持 snake_case，与线上的 JSON 一致；时间是 UTC 文本 `YYYY-MM-DDTHH:MM:SS.mmmZ`。
 */

export type Timestamp = string;

/** 错误响应的形状：`{"error": {code, message, details}}`。 */
export interface ApiErrorBody {
  error: { code: string; message: string; details?: unknown };
}

export interface Page<T> {
  items: T[];
  /** 不透明字符串；没有下一页时为 null。 */
  next_cursor: string | null;
}

// ---- §10.2 变化与健康 ----

/** `changes` 里的实体种类：会话、运行、定时器、发件箱行、记忆、审批、模型来源。 */
export type ChangeEntity =
  | 'session'
  | 'run'
  | 'timer'
  | 'outbox'
  | 'memory'
  | 'approval'
  | 'models'
  | (string & {});

export interface Change {
  seq: number;
  entity: ChangeEntity;
  entity_id: string;
  /** `run` 变化所属的会话；别的实体为 null 或没有。 */
  session_id?: string | null;
}

export interface ChangesResponse {
  seq: number;
  /** 传入的 after 早于保留的最早一行：App 重新加载全部视图。 */
  reset: boolean;
  changes: Change[];
}

export interface Health {
  status: 'ok' | 'degraded';
  version: string;
  started_at: Timestamp;
  timezone: string;
  model_source: {
    source: string;
    ok: boolean;
    error: string | null;
    primary: string | null;
  };
  channels: {
    feishu: {
      enabled: boolean;
      connected: boolean;
      error: string | null;
    } | null;
  };
  counts: {
    running_runs: number;
    pending_events: number;
    outbox_pending: number;
    outbox_dead: number;
    outbox_uncertain: number;
    approvals_pending: number | null;
  };
  /** 安静时段由 B5 建成，之前为 null。 */
  quiet_hours: { active: boolean; until: Timestamp | null } | null;
}

// ---- §10.8 审批 ----

/** 审批的状态机（契约 §2.7）。 */
export type ApprovalStatus =
  | 'pending'
  | 'allowed'
  | 'denied'
  | 'executing'
  | 'executed'
  | 'failed'
  | 'uncertain';

/** `approval.answered` 事件 payload 里的终态。 */
export type ApprovalAnsweredStatus =
  'denied' | 'executed' | 'failed' | 'uncertain';

/**
 * 一张审批单。`arguments` 是模型给出的参数 JSON 文本，原样；`summary` 只有前 200 字符。
 * `decided_via` 为 `app` 或 `feishu`；`result` 在执行完后才有（截到 8000 字符）。
 */
export interface Approval {
  id: number;
  session_id: string;
  session_title: string | null;
  call_id: string;
  tool: string;
  arguments: string;
  summary: string;
  status: ApprovalStatus;
  decided_via: string | null;
  result: string | null;
  created_at: Timestamp;
  updated_at: Timestamp;
}

export interface ApprovalQuery {
  status?: ApprovalStatus;
  cursor?: string | null;
  limit?: number;
}

export type ApprovalDecision = 'allow' | 'deny';

// ---- §10.5 运行、定时器与主动消息 ----

export type RunStatus =
  'running' | 'completed' | 'failed' | 'cancelled' | 'interrupted';

/** 一次运行；`trigger_kinds` 是它领取的事件的种类（去重），例如 `owner.message`、`timer.due`。 */
export interface Run {
  id: string;
  session_id: string;
  session_title: string | null;
  agent: string;
  harness: string;
  status: RunStatus;
  attempt: number;
  attended: boolean;
  trigger_kinds: string[];
  error_code: string | null;
  error_message: string | null;
  usage: unknown;
  started_at: Timestamp;
  ended_at: Timestamp | null;
}

export interface RunQuery {
  status?: RunStatus;
  session?: string;
  cursor?: string | null;
  limit?: number;
}

export type TimerKind = 'followup' | 'schedule';
export type TimerStatus = 'active' | 'paused' | 'done' | 'cancelled';

/** 跟进（一次性）或日程（重复）。`created_by` 为 `system` 的是系统日程，不能删除。 */
export interface Timer {
  id: number;
  kind: TimerKind;
  name: string | null;
  prompt: string;
  cron: string | null;
  timezone: string | null;
  next_fire_at: Timestamp | null;
  /** 下一次触发的本地时间（带时区偏移的 ISO 文本）。 */
  next_fire_local: string | null;
  status: TimerStatus;
  created_by: 'agent' | 'system' | (string & {});
  session_id: string | null;
  last_fired_at: Timestamp | null;
  skipped: number;
  created_at: Timestamp;
}

export interface TimerQuery {
  status?: TimerStatus;
  kind?: TimerKind;
  cursor?: string | null;
  limit?: number;
}

export type OutboxKind =
  'reply' | 'message' | 'proactive' | 'notice' | 'approval';
export type OutboxStatus =
  'pending' | 'sent' | 'uncertain' | 'dead' | 'cancelled';
export type OutboxPartStatus =
  'pending' | 'sending' | 'sent' | 'uncertain' | 'failed';

export interface OutboxPart {
  part: number;
  status: OutboxPartStatus;
  sending_at: Timestamp | null;
  sent_at: Timestamp | null;
}

/** 一条要发出去的消息（契约 §2.6）；`session_id` 只在跨会话的列表里有。 */
export interface OutboxRow {
  id: number;
  kind: OutboxKind;
  /** `app` 或 `feishu`。 */
  channel: string;
  text: string;
  status: OutboxStatus;
  /** 安静时段顺延后的最早投递时间。 */
  not_before: Timestamp;
  attempts: number;
  error: string | null;
  created_at: Timestamp;
  sent_at: Timestamp | null;
  run_id: string | null;
  session_id?: string;
  parts: OutboxPart[];
}

export interface OutboxQuery {
  kind?: OutboxKind;
  status?: OutboxStatus;
  cursor?: string | null;
  limit?: number;
}

export type ResolveAction = 'mark_sent' | 'resend';

// ---- §10.3 会话对象 ----

export type LastRunStatus =
  'completed' | 'failed' | 'cancelled' | 'interrupted' | 'running';

export interface Session {
  id: string;
  agent: string;
  harness: string;
  title: string | null;
  /** 不为空就是子会话。 */
  parent_id: string | null;
  parent_call_id: string | null;
  /** 产生它的日程。 */
  timer_id: number | null;
  timer_name: string | null;
  cwd: string;
  raw_format: string | null;
  is_feishu_current: boolean;
  running_run_id: string | null;
  last_run_status: LastRunStatus | null;
  child_count: number;
  created_at: Timestamp;
  updated_at: Timestamp;
}

export interface SessionQuery {
  /** 缺省 `root`：只列父会话为空的会话。 */
  parent?: string;
  timer?: number;
  agent?: string;
  cursor?: string | null;
  limit?: number;
}

// ---- §10.4 子会话的原始记录（B7） ----

/** 原始记录的格式；目前只有 Claude Code 的 stream-json。 */
export const CLAUDE_CODE_FORMAT = 'claude-code/stream-json';

/**
 * 原始记录的一行信封（契约 §5.4）：`line` 是外部 Harness 输出的一行，原样解析成的 JSON 对象；
 * 解析不了的行 `format` 为 `text`，原文在 `text`。`seq` 从 0 起、跨运行连续。
 */
export type RawEnvelope =
  | {
      seq: number;
      at: Timestamp;
      run_id: string;
      format: typeof CLAUDE_CODE_FORMAT | (string & {});
      line: Record<string, unknown>;
    }
  | {
      seq: number;
      at: Timestamp;
      run_id: string;
      format: 'text';
      text: string;
    };

/** `GET /v1/sessions/{id}/raw` 的一页。空页时 `last_seq` 等于传入的 `after`。 */
export interface RawPage {
  format: string;
  lines: RawEnvelope[];
  last_seq: number;
  has_more_after: boolean;
}

export interface RawQuery {
  /** 缺省 -1：从头读。 */
  after?: number;
  /** 1 到 1000，缺省 200。 */
  limit?: number;
}

// ---- §10.7 Agent（B7） ----

export interface Agent {
  name: string;
  description: string;
  harness: 'native' | 'claude-code' | (string & {});
  boundary: 'workspace' | 'full' | (string & {});
  grants: string[];
  model: string | null;
  /** 按模型来源解析出的模型 ID；`claude-code` 的 Agent 为 null。 */
  resolved_model: string | null;
  tools: string[] | null;
  delegable: boolean;
  origin: 'builtin' | 'user';
  path: string;
}

/** `GET /v1/models` 里的一个模型。`source = "config"` 时只有 `id`、`name` 和 `api_model`。 */
export interface ModelEntry {
  id: string;
  name: string;
  context?: number | null;
  output?: number | null;
  images?: boolean;
  efforts?: string[];
  api_model?: string;
}

/**
 * `GET /v1/models`：当前的模型来源。`ok = false` 时 `error` 是外壳给的出错标识，
 * `primary`、`auxiliary` 为 null。接口不返回 key。
 */
export interface ModelSource {
  source: 'file' | 'config' | (string & {});
  path: string;
  ok: boolean;
  error: string | null;
  primary: string | null;
  auxiliary: string | null;
  models: ModelEntry[];
}

// ---- §4 会话记录第 3 版 ----

export interface Usage {
  input_tokens?: number;
  output_tokens?: number;
  cached_tokens?: number;
  reasoning_tokens?: number;
}

/** 交付的输入与工具结果里的内容块；图片的 data URL 已被 API 换成 `image_ref`（`<seq>:<下标>`）。 */
export type InputContent =
  | { type: 'input_text'; text: string }
  | { type: 'input_image'; image_ref?: string; image_url?: string };

export interface UserMessageItem {
  type: 'message';
  role: 'user';
  content: string | InputContent[];
}

export type OutputContent =
  { type: 'output_text'; text: string } | { type: 'refusal'; refusal: string };

export interface AssistantMessageItem {
  type: 'message';
  role: 'assistant';
  id?: string;
  content: OutputContent[];
}

export interface ReasoningItem {
  type: 'reasoning';
  id?: string;
  summary: { type: 'summary_text'; text: string }[];
  /** 只用于和模型往返，App 永不显示。 */
  encrypted_content?: string | null;
}

export interface FunctionCallItem {
  type: 'function_call';
  call_id: string;
  name: string;
  /** 模型给出的 JSON 文本，可能不完整。 */
  arguments: string;
}

export interface FunctionCallOutputItem {
  type: 'function_call_output';
  call_id: string;
  output: string | InputContent[];
}

export type ResponseItem =
  | UserMessageItem
  | AssistantMessageItem
  | ReasoningItem
  | FunctionCallItem
  | FunctionCallOutputItem;

export type ToolOutcome = 'success' | 'failed' | 'retry';

/**
 * HTTP API 给交付的输入补上的来源事件（磁盘上的记录里没有）：种类、来源与 payload（契约 §3.2）。
 * payload 的字段随种类不同，按需读取，不认识的字段忽略。
 */
export interface EventOrigin {
  id: number;
  kind: string;
  source: string;
  external_id: string;
  payload: Record<string, unknown>;
}

export interface ItemMeta {
  at: Timestamp;
  run_id: string;
  /** 只在交付的输入上：`event:<id>` 或 `resume:<run_id>`。 */
  input_id?: string;
  /** 只在 `event:<id>` 的输入上，由 HTTP API 补上。 */
  event?: EventOrigin;
  response_id?: string;
  model?: string;
  usage?: Usage;
  /** 只在 function_call_output 上。 */
  outcome?: ToolOutcome;
  /** 只在 function_call_output 上：工具给 App 的结构化输出。 */
  metadata?: unknown;
}

export type RunEndStatus = 'completed' | 'failed' | 'cancelled' | 'interrupted';

interface Line<K extends string, D> {
  seq: number;
  kind: K;
  data: D;
}

export type RecordLine =
  | Line<
      'session.created',
      {
        v: 3;
        id: string;
        created_at: Timestamp;
        cwd: string;
        agent: string;
        model: string | null;
        harness: string;
      }
    >
  | Line<'item', { item: ResponseItem; meta: ItemMeta }>
  | Line<'run.started', { run_id: string; at: Timestamp }>
  | Line<
      'run.ended',
      {
        run_id: string;
        at: Timestamp;
        status: RunEndStatus;
        usage: unknown;
        error_code: string | null;
        error_message: string | null;
        aborted_usage: unknown;
      }
    >
  | Line<
      'compaction',
      {
        summary: string;
        first_kept: number;
        read_files: string[];
        modified_files: string[];
        tokens_before: number;
        usage: unknown;
      }
    >
  | Line<'prune', { before: number }>
  | Line<
      'session.updated',
      { model: string | null; model_settings: unknown; title: string | null }
    >;

export type RecordKind = RecordLine['kind'];

export interface RecordsPage {
  records: RecordLine[];
  /** 记录文件还不存在时为 null。 */
  first_seq: number | null;
  last_seq: number | null;
  has_more_before: boolean;
  has_more_after: boolean;
}

export interface RecordsQuery {
  after?: number;
  before?: number;
  limit?: number;
}

// ---- §10.4 发消息 ----

export interface MessageBody {
  /** App 生成的 UUID，重试时不变。 */
  client_id: string;
  text: string;
  images?: { media_type: string; data: string }[];
  files?: { name: string; data: string }[];
}

export interface SendResult {
  event_id: number;
  /** 同一个 client_id 再发一次时为 true，event_id 是原来那条。 */
  duplicate: boolean;
}

export interface NewMessageResult {
  session: Session;
  event_id: number;
}

/** 事件的状态（契约 §2.3）：等领取、交给了某次运行、处理完、失败。 */
export type EventStatusValue = 'pending' | 'claimed' | 'done' | 'failed';

/** `GET /v1/events/{event_id}`：App 发出的一条消息现在怎么样了。 */
export interface EventStatus {
  event_id: number;
  client_id: string;
  session_id: string;
  kind: string;
  status: EventStatusValue;
  run_id: string | null;
  /** 失败时的错误码。 */
  error: string | null;
}

// ---- §10.10 逐字流 ----

/** 草稿的一项：回答正文或推理摘要，按 `kind` 加 `item_index` 区分。 */
export type StreamKind = 'text' | 'reasoning';

export interface StreamItem {
  kind: StreamKind;
  item_index: number;
  text: string;
}

/** `GET /v1/sessions/{id}/stream` 的事件；`data:` 里的 JSON 带同名的 `event` 字段。 */
export type StreamEvent =
  | { event: 'full'; run_id: string; items: StreamItem[] }
  | {
      event: 'delta';
      run_id: string;
      kind: StreamKind;
      item_index: number;
      text: string;
    }
  | { event: 'discard'; run_id: string }
  | { event: 'end'; run_id: string };

// ---- §10.6 记忆与指令 ----

/** 外壳现在有四种；类型以外壳返回的为准，不认识的类型照样显示。 */
export type MemoryType =
  'user' | 'feedback' | 'project' | 'reference' | (string & {});

/** 列表里的一条记忆；`revision` 是它当前内容的版本，改和删时带回去。 */
export interface MemoryTopicSummary {
  name: string;
  description: string;
  type: MemoryType;
  revision: string;
  updated_at: Timestamp;
}

/** 格式坏掉、读不出来的记忆文件。 */
export interface MemoryProblem {
  file: string;
  message: string;
  revision: string;
}

export interface MemoryListing {
  topics: MemoryTopicSummary[];
  problems: MemoryProblem[];
}

export interface MemoryTopic extends MemoryTopicSummary {
  body: string;
}

/** 保存一条记忆的内容；名字在路径里。 */
export interface MemoryContent {
  description: string;
  type: MemoryType;
  body: string;
}

/** 手写指令文件：不存在时 `text` 为空、`revision` 为 null。 */
export interface InstructionFile {
  text: string;
  revision: string | null;
}

export type InstructionKey = 'agents_md' | 'ello_md';

export interface Instructions {
  agents_md: InstructionFile;
  ello_md: InstructionFile;
}
