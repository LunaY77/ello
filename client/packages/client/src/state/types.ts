import type {
  ChatRecord,
  CompactionBegan,
  ErrorInfo,
  Handshake,
  PendingRequest,
  QueuedInput,
  ServerInfo,
  SessionParams,
  SessionRecord,
  SessionStatus,
  SessionSummary,
  SessionUsage,
  ToolDisplay,
  UserInput,
} from '@ello/protocol';
import type { ConnectReason } from '../transport.js';
import type { AssistantChat, ResponsePart, ToolCall } from './chat.js';

/** 一条用户输入：文本，或 LiteLLM 内容块（text、image_url）的序列。 */
export type { UserInput };
export type { AssistantChat, ResponsePart, ToolCall };
export type CompactionTrigger = CompactionBegan['trigger'];

export interface ClientState {
  connection: ConnectionState;
  handshake: Handshake | null;
  server: ServerInfo | null;
  sessionList: SessionListState;
  sessions: Readonly<Record<string, SessionState>>;
}

export type ConnectionState =
  | { status: 'idle' }
  | { status: 'connecting'; reason: ConnectReason }
  | { status: 'connected' }
  | { status: 'reconnecting'; attempt: number; retryAt: number; failure: ConnectFailure }
  | { status: 'unavailable'; failure: ConnectFailure }
  | { status: 'closed'; failure: ConnectFailure | null };

export type ConnectFailure =
  | { kind: 'transport'; code: string | null; message: string }
  | { kind: 'closed'; code: number | null; reason: string }
  | { kind: 'timeout' }
  | { kind: 'rejected'; error: ErrorInfo }
  | { kind: 'protocol'; message: string };

export interface SessionFilter {
  cwd?: string;
  agent?: string;
}

export interface SessionListState {
  filter: SessionFilter | null;
  items: readonly SessionSummary[];
  nextCursor: string | null;
  loading: boolean;
  error: ErrorInfo | null;
}

export type ResyncReason = 'reconnected' | 'restarted' | 'overflow' | 'reopened' | 'gap';

export interface SessionState {
  sessionId: string;
  epoch: number;
  resync: ResyncReason | null;
  sync: 'live' | 'stale' | 'gone';
  error: ErrorInfo | null;
  revision: number;
  seq: number;
  cwd: string;
  agent: string;
  // TODO(code-mode)：toolMode。
  interactive: boolean;
  params: SessionParams;
  status: SessionStatus;
  run: { runId: string; startedAt: string | null } | null;
  queue: readonly QueuedInput[];
  /** 挂起的待应答请求，按创建顺序。 */
  requests: readonly PendingRequest[];
  usage: SessionUsage;
  compacting: { trigger: CompactionTrigger } | null;
  live: LiveResponse | null;
  records: readonly SessionRecord[];
  entries: readonly Entry[];
  tools: Readonly<Record<string, ToolCallState>>;
  history: { earliestSeq: number; complete: boolean };
  notices: readonly Notice[];
  /** 下一条发布的记录允许跳过的 seq 数：每次裁剪写一条不发布的 prune 记录。 */
  pruneAllowance: number;
  /** 快照 seq 为 0（只有头记录）时头记录的模型：头记录加载之前，首条参数变更的比较基线。 */
  baseline: { model: string } | null;
}

export type Entry = InputEntry | ShellEntry | ResponseEntry | RunEntry | CompactionEntry | ParamsEntry;

interface EntryBase {
  key: string;
  seq: number;
}

export interface InputEntry extends EntryBase {
  kind: 'input';
  source: 'user' | 'task' | 'schedule';
  inputId: string | null;
  content: UserInput;
  at: string;
}

export interface ShellEntry extends EntryBase {
  kind: 'shell';
  inputId: string;
  command: string;
  exitCode: number;
  text: string;
}

export interface ResponseEntry extends EntryBase {
  kind: 'response';
  /** 定稿的 assistant 消息及其元数据（用量、模型）。 */
  record: ChatRecord;
  /** 消息的显示片段，顺序为推理、正文、工具调用。 */
  parts: readonly ResponsePart[];
  toolCallIds: readonly string[];
  liveId: number | null;
  timings: readonly (PartTiming | null)[] | null;
}

export interface RunEntry extends EntryBase {
  kind: 'run';
  runId: string;
  status: 'completed' | 'failed' | 'cancelled' | 'interrupted';
  error: { code: string; message: string } | null;
  startedAt: string | null;
  endedAt: string;
}

export interface CompactionEntry extends EntryBase {
  kind: 'compaction';
  tokensBefore: number;
}

export interface ParamsEntry extends EntryBase {
  kind: 'params';
  params: SessionParams;
  changed: readonly ('model' | 'effort' | 'title')[];
}

export interface PartTiming {
  startedAt: number;
  endedAt: number | null;
}

export interface ToolCallState {
  id: string;
  call: ToolCall | null;
  display: ToolDisplay | null;
  parent: string | null;
  children: readonly string[];
  /** 配对的 tool 消息；`outcome` 为 success、failed 或 retry。 */
  result: ChatRecord | null;
  summary: string | null;
}

export interface LiveResponse {
  id: number;
  runId: string;
  /** 已收到的增量合并成的 assistant 消息。 */
  message: AssistantChat | null;
  /** `message` 的显示片段；一个片段之后出现新片段时，它的 timing 记为结束。 */
  parts: readonly ResponsePart[];
  timings: readonly (PartTiming | null)[];
  retry: { attempt: number; delay: number; error: ErrorInfo; at: number } | null;
}

export type Notice =
  | { kind: 'retry'; afterSeq: number; at: number; attempt: number; delay: number; error: ErrorInfo }
  | { kind: 'pruned'; afterSeq: number; at: number; pruned: number; tokensBefore: number; tokensAfter: number }
  | {
      kind: 'compacted';
      afterSeq: number;
      at: number;
      trigger: CompactionTrigger;
      tokensBefore: number;
      tokensAfter: number;
    }
  | {
      kind: 'compaction_failed';
      afterSeq: number;
      at: number;
      trigger: CompactionTrigger;
      error: ErrorInfo;
      disabled: boolean;
    };
