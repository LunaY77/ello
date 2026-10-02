export type Event =
  | ModelStreamPayload
  | ModelRetryingPayload
  | ToolCalledPayload
  | ToolFinishedPayload
  | ContextPrunedPayload
  | CompactionStartedPayload
  | ContextCompactedPayload
  | CompactionFailedPayload;
export type JsonValue = unknown;
export type Type = 'model_stream';
export type Attempt = number;
/**
 * 对 Client、日志和监控稳定的五位错误码：A 通用、B Ello 业务、C 外部系统。
 */
export type ErrorCode =
  | 'A0001'
  | 'A0002'
  | 'A0003'
  | 'A0004'
  | 'A0005'
  | 'A0006'
  | 'A0007'
  | 'A0008'
  | 'A0009'
  | 'B2001'
  | 'B2002'
  | 'B2003'
  | 'B2004'
  | 'B2005'
  | 'B2006'
  | 'B2007'
  | 'B2008'
  | 'B2009'
  | 'B2010'
  | 'B2011'
  | 'B2101'
  | 'B2102'
  | 'B2103'
  | 'B2201'
  | 'B2202'
  | 'B2203'
  | 'C1001'
  | 'C1002'
  | 'C1003'
  | 'C1004';
export type Delay = number;
export type Message = string;
export type Type1 = 'model_retrying';
export type Summary = string;
export type Title = string;
export type Type2 = 'tool_called';
export type Summary1 = string | null;
export type Type3 = 'tool_finished';
export type Pruned = number;
export type TokensAfter = number;
export type TokensBefore = number;
export type Type4 = 'context_pruned';
export type Trigger = 'auto' | 'reactive' | 'manual';
export type Type5 = 'compaction_started';
export type TokensAfter1 = number;
export type TokensBefore1 = number;
export type Trigger1 = 'auto' | 'reactive' | 'manual';
export type Type6 = 'context_compacted';
export type Disabled = boolean;
export type Message1 = string;
export type Trigger2 = 'auto' | 'reactive' | 'manual';
export type Type7 = 'compaction_failed';
export type Kind = 'agent.event';
export type RunId = string;
export type Sequence = number;

/**
 * 运行中按序发布的增量事件。
 */
export interface AgentEventMessage {
  event: Event;
  kind: Kind;
  run_id: RunId;
  sequence: Sequence;
}
/**
 * 模型流事件；`event` 是 pydantic_ai ModelResponseStreamEvent 的 JSON。
 */
export interface ModelStreamPayload {
  event: JsonValue;
  type: Type;
}
/**
 * 模型请求将重试；Client 应丢弃本次请求已显示的增量。
 */
export interface ModelRetryingPayload {
  attempt: Attempt;
  code: ErrorCode;
  delay: Delay;
  message: Message;
  type: Type1;
}
/**
 * 工具调用开始；`part` 是 pydantic_ai ToolCallPart 的 JSON，`display` 是通用展示。
 */
export interface ToolCalledPayload {
  display: ToolDisplay;
  part: JsonValue;
  type: Type2;
}
/**
 * 一个工具调用的通用展示：标题和一行参数摘要，没有专门渲染器的 Client 用它显示调用。
 */
export interface ToolDisplay {
  summary: Summary;
  title: Title;
}
/**
 * 工具调用结束；`part` 是 pydantic_ai ToolReturnPart 或 RetryPromptPart 的 JSON。
 *
 * `summary` 是成功结果的一行摘要；失败、参数重试或无法识别的结果为 null。
 */
export interface ToolFinishedPayload {
  part: JsonValue;
  summary: Summary1;
  type: Type3;
}
/**
 * 较早的大工具结果在请求视图中被裁剪；`pruned` 是新裁剪的结果个数，`tokens_after` 为估算值。
 */
export interface ContextPrunedPayload {
  pruned: Pruned;
  tokens_after: TokensAfter;
  tokens_before: TokensBefore;
  type: Type4;
}
/**
 * 开始压缩上下文。
 */
export interface CompactionStartedPayload {
  trigger: Trigger;
  type: Type5;
}
/**
 * 上下文已压缩；`tokens_after` 是新视图的估算值。
 */
export interface ContextCompactedPayload {
  tokens_after: TokensAfter1;
  tokens_before: TokensBefore1;
  trigger: Trigger1;
  type: Type6;
}
/**
 * 本次压缩失败；`disabled` 表示该 Agent 已停止自动压缩。
 */
export interface CompactionFailedPayload {
  code: ErrorCode;
  disabled: Disabled;
  message: Message1;
  trigger: Trigger2;
  type: Type7;
}
