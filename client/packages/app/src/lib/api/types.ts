import type { components } from './schema';

export type Timestamp = string;

export type ApiErrorBody = components['schemas']['ErrorResponse'];

export interface Page<T> {
  items: T[];
  next_cursor: string | null;
}

// ---- §10.2 变化与健康 ----

export type ChangeEntity =
  | 'session'
  | 'run'
  | 'timer'
  | 'outbox'
  | 'memory'
  | 'approval'
  | 'models'
  | (string & {});

export type Change = Omit<components['schemas']['ChangeItem'], 'entity'> & {
  entity: ChangeEntity;
};

export type ChangesResponse = Omit<
  components['schemas']['ChangesResponse'],
  'changes'
> & {
  changes: Change[];
};

export interface Health {
  status: 'ok' | 'degraded';
  version: string;
  started_at: Timestamp;
  timezone: string;
  model_source: components['schemas']['ModelSourceHealth'];
  connectors: {
    feishu: components['schemas']['ConnectorHealth'] | null;
    qq?: components['schemas']['ConnectorHealth'] | null;
  };
  counts: Omit<components['schemas']['HealthCounts'], 'approvals_pending'> & {
    approvals_pending: number | null;
  };
  quiet_hours: components['schemas']['QuietHoursHealth'] | null;
}

// ---- §10.8 审批 ----

export type ApprovalStatus =
  | 'pending'
  | 'allowed'
  | 'denied'
  | 'executing'
  | 'executed'
  | 'failed'
  | 'uncertain';

export type ApprovalAnsweredStatus =
  'denied' | 'executed' | 'failed' | 'uncertain';

export type Approval = Omit<components['schemas']['ApprovalItem'], 'status'> & {
  status: ApprovalStatus;
};

export interface ApprovalQuery {
  status?: ApprovalStatus;
  exclude_status?: ApprovalStatus | ApprovalStatus[];
  cursor?: string | null;
  limit?: number;
}

export type ApprovalDecision =
  components['schemas']['ApprovalAnswerRequest']['decision'];

// ---- §10.5 运行、定时器与主动消息 ----

export type RunStatus =
  'running' | 'completed' | 'failed' | 'cancelled' | 'interrupted';

export type Run = Omit<components['schemas']['RunItem'], 'status'> & {
  status: RunStatus;
};

export interface RunQuery {
  status?: RunStatus;
  session?: string;
  cursor?: string | null;
  limit?: number;
}

export type TimerKind = 'followup' | 'schedule';
export type TimerStatus = 'active' | 'paused' | 'done' | 'cancelled';

export type Timer = Omit<
  components['schemas']['TimerItem'],
  'kind' | 'status' | 'created_by'
> & {
  kind: TimerKind;
  status: TimerStatus;
  created_by: 'agent' | 'system' | (string & {});
};

export interface TimerQuery {
  /** 支持单个、数组或逗号分隔的多状态过滤，如 `done,cancelled`。 */
  status?: TimerStatus | TimerStatus[] | (string & {});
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

export type OutboxPart = Omit<
  components['schemas']['OutboxPartItem'],
  'status'
> & {
  status: OutboxPartStatus;
};

export type OutboxRow = Omit<
  components['schemas']['OutboxItem'],
  'kind' | 'status' | 'parts'
> & {
  kind: OutboxKind;
  status: OutboxStatus;
  session_id?: string;
  parts: OutboxPart[];
};

export interface OutboxQuery {
  kind?: OutboxKind;
  status?: OutboxStatus;
  cursor?: string | null;
  limit?: number;
}

export type ResolveAction =
  components['schemas']['OutboxResolveRequest']['action'];

// ---- §10.3 会话对象 ----

export type LastRunStatus =
  'completed' | 'failed' | 'cancelled' | 'interrupted' | 'running';

export type Session = Omit<
  components['schemas']['SessionItem'],
  | 'last_run_status'
  | 'parent_id'
  | 'parent_call_id'
  | 'timer_id'
  | 'timer_name'
  | 'title'
  | 'raw_format'
  | 'running_run_id'
> & {
  title: string | null;
  parent_id: string | null;
  parent_call_id: string | null;
  timer_id: number | null;
  timer_name: string | null;
  raw_format: string | null;
  running_run_id: string | null;
  last_run_status: LastRunStatus | null;
};

export interface SessionQuery {
  parent?: string;
  timer?: number;
  agent?: string;
  cursor?: string | null;
  limit?: number;
}

// ---- §10.4 子会话的原始记录 ----

export const CLAUDE_CODE_FORMAT = 'claude-code/stream-json';
export const ANTIGRAVITY_FORMAT = 'antigravity/stream-json';

export type RawEnvelope =
  | {
      seq: number;
      at: Timestamp;
      run_id: string;
      format:
        typeof CLAUDE_CODE_FORMAT | typeof ANTIGRAVITY_FORMAT | (string & {});
      line: Record<string, unknown>;
    }
  | {
      seq: number;
      at: Timestamp;
      run_id: string;
      format: 'text';
      text: string;
    };

export interface RawPage {
  format: string;
  lines: RawEnvelope[];
  last_seq: number;
  has_more_after: boolean;
}

export interface RawQuery {
  after?: number;
  limit?: number;
}

// ---- §10.7 Agent & 模型 ----

export type Agent = Omit<
  components['schemas']['AgentItem'],
  'harness' | 'boundary' | 'grants'
> & {
  harness: 'native' | 'claude-code' | 'antigravity' | (string & {});
  boundary: 'workspace' | 'full' | (string & {});
  grants: string[];
};

export interface ModelEntry {
  id: string;
  name: string;
  context?: number | null;
  output?: number | null;
  images?: boolean;
  efforts?: string[];
  api_model?: string;
}

export type ModelSource = Omit<
  components['schemas']['ModelsResponse'],
  'source' | 'models'
> & {
  source: 'file' | 'config' | (string & {});
  models: ModelEntry[];
};

// ---- §4 会话记录第 3 版 ----

export interface Usage {
  input_tokens?: number;
  output_tokens?: number;
  cached_tokens?: number;
  reasoning_tokens?: number;
}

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
  encrypted_content?: string | null;
}

export interface FunctionCallItem {
  type: 'function_call';
  call_id: string;
  name: string;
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
  input_id?: string;
  event?: EventOrigin;
  response_id?: string;
  model?: string;
  usage?: Usage;
  outcome?: ToolOutcome;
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

export type MessageBody = components['schemas']['MessageCreateRequest'];
export type SendResult = components['schemas']['MessageAcceptedResponse'];
export type NewMessageResult = Omit<
  components['schemas']['NewMessageAcceptedResponse'],
  'session'
> & {
  session: Session;
};

export type EventStatusValue = 'pending' | 'claimed' | 'done' | 'failed';

export type EventStatus = Omit<
  components['schemas']['AppEventResponse'],
  'status'
> & {
  status: EventStatusValue;
};

// ---- §10.10 流式输出 ----

export type StreamKind = 'text' | 'reasoning';

export interface StreamItem {
  kind: StreamKind;
  item_index: number;
  text: string;
}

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

// ---- §10.6 记忆、指令与 Dream ----

export type MemoryType =
  'user' | 'feedback' | 'project' | 'reference' | (string & {});

export type MemoryTopicSummary = Omit<
  components['schemas']['MemoryTopicSummary'],
  'type'
> & {
  type: MemoryType;
};

export type MemoryProblem = components['schemas']['MemoryProblemItem'];

export type MemoryListing = {
  topics: MemoryTopicSummary[];
  problems: MemoryProblem[];
};

export type MemoryTopic = Omit<
  components['schemas']['MemoryTopicResponse'],
  'type'
> & {
  type: MemoryType;
};

export interface MemoryContent {
  description: string;
  type: MemoryType;
  body: string;
}

export interface InstructionFile {
  text: string;
  revision: string | null;
}

export type InstructionKey = 'agents_md' | 'ello_md';

export interface Instructions {
  agents_md: InstructionFile;
  ello_md: InstructionFile;
}

export type DreamWrite = components['schemas']['DreamWriteItem'];

export type DreamRun = Omit<
  components['schemas']['DreamRunItem'],
  'last_run_status'
> & {
  last_run_status?: LastRunStatus | null;
};

export interface DreamRunsQuery {
  cursor?: string | null;
  limit?: number;
}
