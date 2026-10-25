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
  | 'A0010'
  | 'A0011'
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
  | 'B2012'
  | 'B2013'
  | 'B2101'
  | 'B2102'
  | 'B2103'
  | 'B2201'
  | 'B2202'
  | 'B2203'
  | 'B2301'
  | 'B2302'
  | 'B2303'
  | 'B2304'
  | 'C1001'
  | 'C1002'
  | 'C1003'
  | 'C1004';
export type Message = string;
export type Id = string | number | null;
export type Jsonrpc = '2.0';
export type Jsonrpc1 = '2.0';
export type Method = string;
export type JsonValue = unknown;
export type Id1 = string | number;
export type Jsonrpc2 = '2.0';
export type Method1 = string;
export type Id2 = string | number;
export type Jsonrpc3 = '2.0';
export type Cwd = string | null;
export type Limit = number;
export type Query = string;
export type Paths = string[];
export type Truncated = boolean;
export type ProtocolVersion = number;
export type Token = string | null;
export type DaemonId = string;
export type ElloHome = string | null;
export type GitCommit = string | null;
export type ProtocolVersion1 = 1;
export type ServerVersion = string;
export type Cwd1 = string | null;
export type ImageInput = boolean;
export type Name = string;
export type ReasoningEffort = ('off' | 'none' | 'minimal' | 'low' | 'medium' | 'high' | 'xhigh' | 'max') | null;
export type Models = ModelInfo[];
export type DefaultAgent = string;
export type DefaultCwd = string | null;
export type Cwd2 = string;
export type SessionId = string;
export type RunId = string | null;
export type State = 'idle' | 'running' | 'compacting';
export type Title = string | null;
export type Sessions = OpenSession[];
export type Mode = 'reject' | 'drain' | 'force';
export type Instructions = string | null;
export type SessionId1 = string;
export type Agent = string | null;
export type Cwd3 = string | null;
export type Interactive = boolean;
export type Model = string | null;
export type Agent1 = string;
export type Cwd4 = string;
export type Interactive1 = boolean;
export type Model1 = string;
export type ReasoningEffort1 = ('off' | 'none' | 'minimal' | 'low' | 'medium' | 'high' | 'xhigh' | 'max') | null;
export type Title1 = string | null;
export type Ttl = '5m' | '1h';
export type Type = 'ephemeral';
export type Content =
  | string
  | (
      | ChatCompletionTextObject
      | ChatCompletionImageObject
      | ChatCompletionAudioObject
      | ChatCompletionDocumentObject
      | ChatCompletionVideoObject
      | ChatCompletionFileObject
    )[];
export type Text = string;
export type Type1 = 'text';
export type ImageUrl = string | ChatCompletionImageUrlObject;
export type Detail = string;
export type Format = string;
export type Url = string;
export type Type2 = 'image_url';
export type Data = string;
export type Format1 = 'wav' | 'mp3';
export type Mode1 = 'explicit';
export type Type3 = 'input_audio';
export type Enabled = boolean;
export type Context = string;
export type Data1 = string;
export type MediaType = string;
export type Type4 = 'text';
export type Title2 = string;
export type Type5 = 'document';
export type Type6 = 'video_url';
export type VideoUrl = string | ChatCompletionVideoUrlObject;
export type Detail1 = string;
export type Url1 = string;
export type Detail2 = string;
export type FileData = string;
export type FileId = string;
export type Filename = string;
export type Format2 = string;
export type Type7 = 'file';
export type Role = 'user';
export type Content1 =
  | string
  | (
      | ChatCompletionTextObject
      | ChatCompletionThinkingBlock
      | ChatCompletionRedactedThinkingBlock
      | ChatCompletionImageObject
    )[]
  | null;
export type CacheControl =
  | {
      [k: string]: unknown;
    }
  | ChatCompletionCachedContent
  | null;
export type Signature = string | null;
export type Thinking = string;
export type Type8 = 'thinking';
export type CacheControl1 =
  | {
      [k: string]: unknown;
    }
  | ChatCompletionCachedContent
  | null;
export type Data2 = string;
export type Type9 = 'redacted_thinking';
export type Arguments = string;
export type Name1 = string | null;
export type ProviderSpecificFields = {
  [k: string]: unknown;
} | null;
export type Name2 = string | null;
export type ReasoningContent = string | null;
export type ReasoningItems = ChatCompletionReasoningItem[] | null;
export type EncryptedContent = string | null;
export type Id3 = string;
export type Text1 = string;
export type Type10 = 'summary_text';
export type Summary = ChatCompletionReasoningSummaryTextBlock[];
export type Type11 = 'reasoning';
export type Role1 = 'assistant';
export type ThinkingBlocks = (ChatCompletionThinkingBlock | ChatCompletionRedactedThinkingBlock)[] | null;
export type ToolCalls = ChatCompletionAssistantToolCall[] | null;
export type Id4 = string | null;
export type Type12 = 'function';
export type Content2 =
  string | (ChatCompletionTextObject | ChatCompletionImageObject | ChatCompletionToolReferenceObject)[];
export type ToolName = string;
export type Type13 = 'tool_reference';
export type Role2 = 'tool';
export type ToolCallId = string;
export type Content3 = string | unknown[];
export type Name3 = string;
export type Role3 = 'system';
export type UserInput = string | (ChatCompletionTextObject | ChatCompletionImageObject)[];
export type Id5 = string;
export type InputKind = 'steer' | 'follow_up';
export type Queue = QueuedInput[];
export type CreatedAt = string;
export type Id6 = string;
/**
 * Questions to ask, answered in order
 *
 * @minItems 1
 * @maxItems 3
 */
export type Questions =
  | [UserInputQuestion]
  | [UserInputQuestion, UserInputQuestion]
  | [UserInputQuestion, UserInputQuestion, UserInputQuestion];
/**
 * Very short topic label shown above the question, e.g. "Database" (at most 12 characters)
 */
export type Header = string;
/**
 * Allow choosing more than one option
 */
export type MultiSelect = boolean;
/**
 * 2-4 choices; empty for a free-text question
 *
 * @maxItems 4
 */
export type Options =
  | []
  | [UserInputOption]
  | [UserInputOption, UserInputOption]
  | [UserInputOption, UserInputOption, UserInputOption]
  | [UserInputOption, UserInputOption, UserInputOption, UserInputOption];
/**
 * What choosing this means or its trade-off, one sentence
 */
export type Description = string;
/**
 * Choice text shown to the user, 1-5 words
 */
export type Label = string;
/**
 * The full question, ending with a question mark
 */
export type Question = string;
export type RunId1 = string;
export type Requests = PendingRequest[];
export type Revision = number;
export type Seq = number;
export type SessionId2 = string;
export type Tokens = number;
export type Window = number | null;
export type CacheReadTokens = number;
export type CacheWriteTokens = number;
export type CompletionTokens = number;
export type PromptTokens = number;
export type Requests1 = number;
export type ToolCalls1 = number;
export type SessionId3 = string;
export type ExportFormat = 'markdown' | 'jsonl';
export type SessionId4 = string;
export type Content4 = string;
export type Before = number | null;
export type SessionId5 = string;
export type Agent2 = string;
export type Cwd5 = string;
export type Id7 = string;
export type SessionRunStatus = 'running' | RunStatus;
export type RunStatus = 'completed' | 'failed' | 'cancelled' | 'interrupted';
export type Title3 = string | null;
export type UpdatedAt = string;
export type InputId = string;
export type SessionId6 = string;
export type RunId2 = string | null;
export type SessionId7 = string;
export type Withdrawn = QueuedInput[];
export type Agent3 = string | null;
export type Cursor = string | null;
export type Cwd6 = string | null;
export type Limit1 = number;
export type Items = SessionSummary[];
export type NextCursor = string | null;
export type Before1 = number | null;
export type Limit2 = number;
export type SessionId8 = string;
export type Summary1 = string;
export type Title4 = string;
export type HasMore = boolean;
export type SessionRecord =
  | HeaderRecord
  | MessageRecord
  | RunStartedRecord
  | RunEndedRecord
  | CompactionRecord
  | PruneRecord
  | SessionUpdatedRecord;
export type Agent4 = string;
export type CreatedAt1 = string;
export type Cwd7 = string;
export type Id8 = string;
export type Interactive2 = boolean;
export type Model2 = string;
export type V = 2;
export type Kind = 'session.created';
export type Seq1 = number;
export type At = string;
export type InputId1 = string | null;
export type Model3 = string | null;
export type ToolOutcome = 'success' | 'failed' | 'retry';
export type Command = string;
export type ExitCode = number;
export type CompletionTokens1 = number;
export type CompletionTokensDetails = {
  [k: string]: unknown;
} | null;
export type PromptTokens1 = number;
export type PromptTokensDetails = {
  [k: string]: unknown;
} | null;
export type TotalTokens = number;
export type Kind1 = 'message';
export type Seq2 = number;
export type At1 = string;
export type RunId3 = string;
export type Kind2 = 'run.started';
export type Seq3 = number;
export type CompletionTokens2 = number;
export type CompletionTokensDetails1 = {
  [k: string]: unknown;
} | null;
export type PromptTokens2 = number;
export type PromptTokensDetails1 = {
  [k: string]: unknown;
} | null;
export type TotalTokens1 = number;
export type At2 = string;
export type ErrorMessage = string | null;
export type RunId4 = string;
export type Kind3 = 'run.ended';
export type Seq4 = number;
export type FirstKept = number;
export type ModifiedFiles = string[];
export type ReadFiles = string[];
export type Summary2 = string;
export type TokensBefore = number;
export type Kind4 = 'compaction';
export type Seq5 = number;
export type Before2 = number;
export type Kind5 = 'prune';
export type Seq6 = number;
export type At3 = string;
export type Model4 = string;
export type Title5 = string | null;
export type Kind6 = 'session.updated';
export type Seq7 = number;
export type Records = SessionRecord[];
export type RequestId = string;
export type Answers = string[][];
export type SessionId9 = string;
export type Model5 = string | null;
export type ReasoningEffort2 = ('off' | 'none' | 'minimal' | 'low' | 'medium' | 'high' | 'xhigh' | 'max') | null;
export type SessionId10 = string;
export type Title6 = string | null;
export type Command1 = string;
export type SessionId11 = string;
export type Timeout = number;
export type Delivery = 'history' | 'queued';
export type ExitCode1 = number;
export type Id9 = string;
export type Text2 = string;
export type Message1 = string;
export type Path = string;
export type Problems = SkillProblem[];
export type Description1 = string;
/**
 * skill 的来源级别；同名时项目级覆盖用户级。
 */
export type SkillLevel = 'user' | 'project';
export type ModelInvocable = boolean;
export type Name4 = string;
export type Path1 = string;
export type Skills = Skill[];
export type SessionId12 = string;
export type SessionEventBody =
  | RecordAppended
  | ModelStreamed
  | ModelRetried
  | ToolCallStarted
  | ToolCallFinished
  | ToolOutputPruned
  | CompactionBegan
  | CompactionSucceeded
  | CompactionErrored
  | QueueChanged
  | StatusChanged
  | UsageChanged
  | RequestOpened
  | RequestResolved;
export type Type14 = 'record';
export type Content5 = string | null;
export type ReasoningContent1 = string;
export type Role4 = string;
export type ThinkingBlocks1 = (ChatCompletionThinkingBlock | ChatCompletionRedactedThinkingBlock)[];
export type Id10 = string;
export type Index = number;
export type Type15 = 'function';
export type ToolCalls2 = ChatCompletionDeltaToolCallChunk[];
export type RunId5 = string;
export type Type16 = 'model.stream';
export type Attempt = number;
export type Delay = number;
export type RunId6 = string;
export type Type17 = 'model.retrying';
export type Id11 = string | null;
export type Type18 = 'function';
export type RunId7 = string;
export type Type19 = 'tool.called';
export type RunId8 = string;
export type Summary3 = string | null;
export type Type20 = 'tool.finished';
export type Pruned = number;
export type RunId9 = string;
export type TokensAfter = number;
export type TokensBefore1 = number;
export type Type21 = 'context.pruned';
export type RunId10 = string | null;
export type CompactionTrigger = 'auto' | 'reactive' | 'manual';
export type Type22 = 'compaction.started';
export type RunId11 = string | null;
export type TokensAfter1 = number;
export type TokensBefore2 = number;
export type Type23 = 'context.compacted';
export type Disabled = boolean;
export type RunId12 = string | null;
export type Type24 = 'compaction.failed';
export type Queue1 = QueuedInput[];
export type Type25 = 'queue.changed';
export type Type26 = 'status.changed';
export type Type27 = 'usage.changed';
export type Type28 = 'request.opened';
export type Outcome = 'answered' | 'cancelled';
export type RequestId1 = string;
export type Type29 = 'request.resolved';
export type Revision1 = number;
export type SessionId13 = string;
export type Reason = 'overflow' | 'session_closed';
export type SessionId14 = string;
export type GitCommit1 = string | null;
export type ProtocolVersion2 = 1;
export type ServerVersion1 = string;
export type Type30 = 'stream_header';
export type Result = string | null;
export type RunId13 = string;
export type SessionId15 = string;
export type Status = 'completed' | 'failed' | 'cancelled';

export interface ElloProtocol {
  envelope: {
    error_response: ErrorResponse;
    notification: Notification;
    request: Request;
    response: Response;
  };
  methods: {
    'fs.search': {
      params: FsSearchParams;
      result: FsSearchResult;
    };
    handshake: {
      params: HandshakeParams;
      result: Handshake;
    };
    'model.list': {
      params: CwdParams;
      result: ModelList;
    };
    'server.info': {
      params: NoParams;
      result: ServerInfo;
    };
    'server.shutdown': {
      params: ServerShutdownParams;
      result: EmptyResult;
    };
    'session.compact': {
      params: SessionCompactParams;
      result: EmptyResult;
    };
    'session.create': {
      params: SessionCreateParams;
      result: SessionSnapshot;
    };
    'session.delete': {
      params: SessionTarget;
      result: EmptyResult;
    };
    'session.export': {
      params: SessionExportParams;
      result: SessionExportResult;
    };
    'session.fork': {
      params: SessionForkParams;
      result: SessionSummary;
    };
    'session.input': {
      params: SessionInputParams;
      result: EmptyResult;
    };
    'session.interrupt': {
      params: SessionInterruptParams;
      result: SessionInterruptResult;
    };
    'session.list': {
      params: SessionListParams;
      result: SessionPage;
    };
    'session.read': {
      params: SessionReadParams;
      result: SessionReadResult;
    };
    'session.respond': {
      params: SessionRespondParams;
      result: EmptyResult;
    };
    'session.subscribe': {
      params: SessionTarget;
      result: SessionSnapshot;
    };
    'session.unsubscribe': {
      params: SessionTarget;
      result: EmptyResult;
    };
    'session.update': {
      params: SessionUpdateParams;
      result: SessionParams;
    };
    'shell.run': {
      params: ShellRunParams;
      result: ShellResult;
    };
    'skill.list': {
      params: CwdParams;
      result: SkillList;
    };
  };
  notifications: {
    'session.changed': SessionChanged;
    'session.event': SessionEvent;
    'session.unsubscribed': SessionUnsubscribed;
  };
  stream_json: {
    header: StreamHeader;
    print_result: PrintResult;
  };
}
/**
 * 错误响应；请求无法解析出 id 时为 null。
 */
export interface ErrorResponse {
  error: ErrorInfo;
  id: Id;
  jsonrpc: Jsonrpc;
}
/**
 * 对外的错误对象：错误码、安全文案与可选的结构化数据；Client 只按 code 与 data 分支。
 */
export interface ErrorInfo {
  code: ErrorCode;
  data: {
    [k: string]: unknown;
  };
  message: Message;
}
/**
 * Server 发出的通知；params 按通知表的 payload 类型编码。
 */
export interface Notification {
  jsonrpc: Jsonrpc1;
  method: Method;
  params: JsonValue;
}
/**
 * Client 发来的请求；params 省略等于 {}，按方法表的 params 模型校验。
 */
export interface Request {
  id: Id1;
  jsonrpc: Jsonrpc2;
  method: Method1;
  params: Params;
}
export interface Params {
  [k: string]: JsonValue;
}
/**
 * 成功响应；result 按方法表的 result 类型编码。
 */
export interface Response {
  id: Id2;
  jsonrpc: Jsonrpc3;
  result: JsonValue;
}
/**
 * `@file` 补全：query 是 `@` 之后的文本。
 */
export interface FsSearchParams {
  cwd?: Cwd;
  limit?: Limit;
  query?: Query;
}
/**
 * 补全候选：POSIX 分隔符，目录以 `/` 结尾，形式与 query 一致。
 */
export interface FsSearchResult {
  paths: Paths;
  truncated: Truncated;
}
/**
 * Client 支持的协议版本，以及远端连接的 bearer token（本机连接忽略）。
 */
export interface HandshakeParams {
  protocol_version: ProtocolVersion;
  token?: Token;
}
/**
 * Server 身份：版本、构建 commit、本次进程的 daemon ID 与 ELLO_HOME（远端为 null）。
 */
export interface Handshake {
  daemon_id: DaemonId;
  ello_home: ElloHome;
  git_commit: GitCommit;
  protocol_version: ProtocolVersion1;
  server_version: ServerVersion;
}
/**
 * 可选的执行目录：model.list 合并它的项目层，skill.list 列出它的项目级 skill。
 */
export interface CwdParams {
  cwd?: Cwd1;
}
/**
 * 全部档案（按 name 排序）与模型角色。
 */
export interface ModelList {
  models: Models;
  roles: Roles;
}
/**
 * 一个模型档案的公开信息；不含凭据、base_url 与请求头。
 */
export interface ModelInfo {
  image_input: ImageInput;
  name: Name;
  reasoning_effort: ReasoningEffort;
}
export interface Roles {
  [k: string]: string | null;
}
/**
 * 没有参数的方法。
 */
export interface NoParams {}
/**
 * profile 的默认值与已打开的会话。
 */
export interface ServerInfo {
  default_agent: DefaultAgent;
  default_cwd: DefaultCwd;
  sessions: Sessions;
}
/**
 * Engine 中一个已打开的会话。
 */
export interface OpenSession {
  cwd: Cwd2;
  session_id: SessionId;
  status: SessionStatus;
  title: Title;
}
/**
 * 会话当前在做什么。
 */
export interface SessionStatus {
  run_id: RunId;
  state: State;
}
/**
 * 停止请求：reject 在有活动运行时拒绝，drain 等运行结束，force 立即中断。
 */
export interface ServerShutdownParams {
  mode?: Mode;
}
/**
 * 没有内容的结果 `{}`。
 */
export interface EmptyResult {}
/**
 * 手动压缩；instructions 是追加给摘要的侧重要求。
 */
export interface SessionCompactParams {
  instructions?: Instructions;
  session_id: SessionId1;
}
/**
 * 新建会话；cwd 为 None 时取 profile 的 default_cwd，agent 为 None 时取 default_agent。
 */
export interface SessionCreateParams {
  agent?: Agent;
  cwd?: Cwd3;
  interactive?: Interactive;
  model?: Model;
}
/**
 * 一个已打开会话在某个 revision 上的完整可见状态；正文不在快照中，按 `seq` 从会话记录读取。
 *
 * `partial` 是正在生成的 assistant 消息（已收到的增量按 OpenAI 流规则合并的结果）。
 */
export interface SessionSnapshot {
  agent: Agent1;
  cwd: Cwd4;
  interactive: Interactive1;
  params: SessionParams;
  partial:
    | (
        | ChatCompletionUserMessage
        | ChatCompletionAssistantMessage
        | ChatCompletionToolMessage
        | ChatCompletionSystemMessage
      )
    | null;
  queue: Queue;
  requests: Requests;
  revision: Revision;
  seq: Seq;
  session_id: SessionId2;
  status: SessionStatus;
  usage: SessionUsage;
}
/**
 * 会话当前生效的可变参数；与最后一条 session.updated 一致（没有时取头记录的模型）。
 */
export interface SessionParams {
  model: Model1;
  model_settings: SessionModelSettings;
  title: Title1;
}
/**
 * 会话层对请求参数的覆盖；`None` 表示使用档案与定义的值，`reasoning_effort = "off"` 表示不传推理强度。
 */
export interface SessionModelSettings {
  reasoning_effort: ReasoningEffort1;
}
export interface ChatCompletionUserMessage {
  cache_control?: ChatCompletionCachedContent;
  content: Content;
  role: Role;
}
export interface ChatCompletionCachedContent {
  ttl?: Ttl;
  type: Type;
}
export interface ChatCompletionTextObject {
  cache_control?: ChatCompletionCachedContent;
  text: Text;
  type: Type1;
}
export interface ChatCompletionImageObject {
  image_url: ImageUrl;
  type: Type2;
}
export interface ChatCompletionImageUrlObject {
  detail?: Detail;
  format?: Format;
  url: Url;
}
export interface ChatCompletionAudioObject {
  input_audio: InputAudio;
  prompt_cache_breakpoint?: PromptCacheBreakpoint;
  type: Type3;
}
export interface InputAudio {
  data: Data;
  format: Format1;
}
/**
 * Marks the exact end of a reusable prompt prefix.
 *
 * The breakpoint inherits its TTL from the request's `prompt_cache_options.ttl`; the boundary is not rounded to a token block.
 */
export interface PromptCacheBreakpoint {
  mode: Mode1;
}
export interface ChatCompletionDocumentObject {
  citations: CitationsObject | null;
  context: Context;
  source: DocumentObject;
  title: Title2;
  type: Type5;
}
export interface CitationsObject {
  enabled: Enabled;
}
export interface DocumentObject {
  data: Data1;
  media_type: MediaType;
  type: Type4;
}
export interface ChatCompletionVideoObject {
  type: Type6;
  video_url: VideoUrl;
}
export interface ChatCompletionVideoUrlObject {
  detail?: Detail1;
  url: Url1;
}
export interface ChatCompletionFileObject {
  file: ChatCompletionFileObjectFile;
  type: Type7;
}
export interface ChatCompletionFileObjectFile {
  detail?: Detail2;
  file_data?: FileData;
  file_id?: FileId;
  filename?: Filename;
  format?: Format2;
  video_metadata?: VideoMetadata;
}
export interface VideoMetadata {
  [k: string]: unknown;
}
export interface ChatCompletionAssistantMessage {
  cache_control?: ChatCompletionCachedContent;
  content?: Content1;
  function_call?: ChatCompletionToolCallFunctionChunk | null;
  name?: Name2;
  reasoning_content?: ReasoningContent;
  reasoning_items?: ReasoningItems;
  role: Role1;
  thinking_blocks?: ThinkingBlocks;
  tool_calls?: ToolCalls;
}
export interface ChatCompletionThinkingBlock {
  cache_control?: CacheControl;
  signature?: Signature;
  thinking?: Thinking;
  type: Type8;
}
export interface ChatCompletionRedactedThinkingBlock {
  cache_control?: CacheControl1;
  data?: Data2;
  type: Type9;
}
export interface ChatCompletionToolCallFunctionChunk {
  arguments?: Arguments;
  name?: Name1;
  provider_specific_fields?: ProviderSpecificFields;
}
/**
 * Represents an OpenAI Responses API reasoning item for round-tripping in conversation history.
 */
export interface ChatCompletionReasoningItem {
  encrypted_content?: EncryptedContent;
  id?: Id3;
  summary?: Summary;
  type: Type11;
}
export interface ChatCompletionReasoningSummaryTextBlock {
  text?: Text1;
  type: Type10;
}
export interface ChatCompletionAssistantToolCall {
  function: ChatCompletionToolCallFunctionChunk;
  id: Id4;
  type: Type12;
}
export interface ChatCompletionToolMessage {
  content: Content2;
  role: Role2;
  tool_call_id: ToolCallId;
}
/**
 * Anthropic tool-search result block, carried through untouched so it survives a round trip.
 */
export interface ChatCompletionToolReferenceObject {
  tool_name: ToolName;
  type: Type13;
}
export interface ChatCompletionSystemMessage {
  cache_control?: ChatCompletionCachedContent;
  content: Content3;
  name?: Name3;
  role: Role3;
}
/**
 * 一条已接收、尚未交付给模型的输入。
 */
export interface QueuedInput {
  content: UserInput;
  id: Id5;
  kind: InputKind;
}
/**
 * 一个等待用户回答的请求；`id` 是发起它的 tool_call_id，`created_at` 是 ActiveSession 收到它的时刻。
 */
export interface PendingRequest {
  created_at: CreatedAt;
  id: Id6;
  params: UserInputRequest;
  run_id: RunId1;
}
/**
 * request_user_input 的参数：一到三道问题。
 */
export interface UserInputRequest {
  questions: Questions;
}
/**
 * 一道问题：选项为空时是文字题；选项题总是允许用户输入文字。
 */
export interface UserInputQuestion {
  header: Header;
  multi_select: MultiSelect;
  options: Options;
  question: Question;
}
/**
 * 一个选项；回答按 label 引用它。
 */
export interface UserInputOption {
  description: Description;
  label: Label;
}
/**
 * 会话累计用量与当前上下文占用。
 */
export interface SessionUsage {
  context: ContextUsage;
  total: UsageTotals;
}
/**
 * 当前请求视图的大小；比例由 Client 计算。
 */
export interface ContextUsage {
  tokens: Tokens;
  window: Window;
}
/**
 * 累计用量：请求次数、工具调用数与 token；由单次响应的 LiteLLM `Usage` 相加得到。
 *
 * `prompt_tokens` 含缓存读写的 token（LiteLLM 的口径），`cache_read_tokens`、`cache_write_tokens` 是其中的部分。
 */
export interface UsageTotals {
  cache_read_tokens: CacheReadTokens;
  cache_write_tokens: CacheWriteTokens;
  completion_tokens: CompletionTokens;
  prompt_tokens: PromptTokens;
  requests: Requests1;
  tool_calls: ToolCalls1;
}
/**
 * 只带会话 ID 的 params：subscribe、unsubscribe、delete。
 */
export interface SessionTarget {
  session_id: SessionId3;
}
/**
 * 导出格式。
 */
export interface SessionExportParams {
  format: ExportFormat;
  session_id: SessionId4;
}
/**
 * 导出内容；由 Client 决定写到哪里。
 */
export interface SessionExportResult {
  content: Content4;
  format: ExportFormat;
}
/**
 * 以 seq < before 的记录为前缀分叉；before 为 None 时复制全部记录。
 */
export interface SessionForkParams {
  before?: Before;
  session_id: SessionId5;
}
/**
 * 会话列表中的一行；全部字段由会话记录派生。
 */
export interface SessionSummary {
  agent: Agent2;
  cwd: Cwd5;
  id: Id7;
  run_status: SessionRunStatus | null;
  title: Title3;
  updated_at: UpdatedAt;
  usage: UsageTotals;
}
/**
 * 提交一条输入；input_id 由 Client 生成，重发复用同一个。
 */
export interface SessionInputParams {
  content: UserInput;
  input_id: InputId;
  kind?: 'steer' | 'follow_up';
  session_id: SessionId6;
}
/**
 * 中断；run_id 为 None 表示当前在做的任何事。
 */
export interface SessionInterruptParams {
  run_id?: RunId2;
  session_id: SessionId7;
}
/**
 * 被撤回的未交付用户输入，按接收顺序。
 */
export interface SessionInterruptResult {
  withdrawn: Withdrawn;
}
/**
 * 会话列表的过滤与分页。
 */
export interface SessionListParams {
  agent?: Agent3;
  cursor?: Cursor;
  cwd?: Cwd6;
  limit?: Limit1;
}
/**
 * 一页会话列表；`next_cursor` 为 None 表示没有下一页。
 */
export interface SessionPage {
  items: Items;
  next_cursor: NextCursor;
}
/**
 * 读取 seq < before 的最后 limit 条记录；before 为 None 表示从末尾开始。
 */
export interface SessionReadParams {
  before?: Before1;
  limit?: Limit2;
  session_id: SessionId8;
}
/**
 * 一页会话记录（按 seq 升序），以及本页工具调用的通用展示与结果摘要。
 */
export interface SessionReadResult {
  displays: Displays;
  has_more: HasMore;
  records: Records;
  summaries: Summaries;
}
export interface Displays {
  [k: string]: ToolDisplay;
}
/**
 * 一个工具调用的通用展示：标题和一行参数摘要，没有专门渲染器的 Client 用它显示调用。
 */
export interface ToolDisplay {
  summary: Summary1;
  title: Title4;
}
/**
 * `session.created` 记录。
 */
export interface HeaderRecord {
  data: SessionHeader;
  kind: Kind;
  seq: Seq1;
}
/**
 * 会话级元数据；只出现在第 0 行。`agent` 是内置定义名或定义文件的绝对路径。
 *
 * `interactive` 为 False 的会话不暴露需要用户应答的工具；旧记录没有该字段时为 True。
 */
export interface SessionHeader {
  agent: Agent4;
  created_at: CreatedAt1;
  cwd: Cwd7;
  id: Id8;
  interactive: Interactive2;
  model: Model2;
  v: V;
}
/**
 * `message` 记录：一条定稿的消息。
 */
export interface MessageRecord {
  data: ChatRecord;
  kind: Kind1;
  seq: Seq2;
}
/**
 * 历史中的一条消息：`chat` 是 LiteLLM Chat 消息，其余字段是 Ello 的元数据，按角色出现。
 *
 * - user：`input_id` 是交付它的队列输入 id（直接追加的输入没有）；`shell` 只在用户 shell 命令的输出上出现。
 * - assistant：`usage` 是这次响应的用量，`model` 是发起请求的模型引用。
 * - tool：`outcome` 与 `metadata`（工具的结构化输出，给 Client 渲染）。
 */
export interface ChatRecord {
  at: At;
  chat:
    | ChatCompletionUserMessage
    | ChatCompletionAssistantMessage
    | ChatCompletionToolMessage
    | ChatCompletionSystemMessage;
  input_id: InputId1;
  metadata: {
    [k: string]: unknown;
  };
  model: Model3;
  outcome: ToolOutcome | null;
  shell: ShellRun | null;
  usage: ChatCompletionUsageBlock | null;
}
/**
 * 用户 `!` 命令的输出交付为 user 消息时，命令本身与退出码。
 */
export interface ShellRun {
  command: Command;
  exit_code: ExitCode;
}
export interface ChatCompletionUsageBlock {
  completion_tokens: CompletionTokens1;
  completion_tokens_details?: CompletionTokensDetails;
  prompt_tokens: PromptTokens1;
  prompt_tokens_details?: PromptTokensDetails;
  total_tokens: TotalTokens;
}
/**
 * `run.started` 记录。
 */
export interface RunStartedRecord {
  data: RunStartedData;
  kind: Kind2;
  seq: Seq3;
}
/**
 * 一次运行开始。
 */
export interface RunStartedData {
  at: At1;
  run_id: RunId3;
}
/**
 * `run.ended` 记录。
 */
export interface RunEndedRecord {
  data: RunEndedData;
  kind: Kind3;
  seq: Seq4;
}
/**
 * 一次运行结束；`usage` 只在 completed 时记录，`error_code`、`error_message` 只在 failed 时记录。
 *
 * `aborted_usage` 只在 cancelled 或 failed 时出现：流式中断、因此没有写出响应的那次请求中
 * provider 已报告的用量，不与 assistant 消息记录重复计数。
 */
export interface RunEndedData {
  aborted_usage: ChatCompletionUsageBlock1 | null;
  at: At2;
  error_code: ErrorCode | null;
  error_message: ErrorMessage;
  run_id: RunId4;
  status: RunStatus;
  usage: UsageTotals | null;
}
export interface ChatCompletionUsageBlock1 {
  completion_tokens: CompletionTokens2;
  completion_tokens_details?: CompletionTokensDetails1;
  prompt_tokens: PromptTokens2;
  prompt_tokens_details?: PromptTokensDetails1;
  total_tokens: TotalTokens1;
}
/**
 * `compaction` 记录：一个 compaction checkpoint 的全部字段。
 */
export interface CompactionRecord {
  data: Checkpoint;
  kind: Kind4;
  seq: Seq5;
}
/**
 * 一次 compaction 的结果；`history[:first_kept]` 由摘要代替。
 *
 * `summary` 是模型摘要，不含文件清单；文件清单由代码生成，逐次继承。
 */
export interface Checkpoint {
  first_kept: FirstKept;
  modified_files: ModifiedFiles;
  read_files: ReadFiles;
  summary: Summary2;
  tokens_before: TokensBefore;
  usage: UsageTotals;
}
/**
 * `prune` 记录：一次裁剪水位前移。
 */
export interface PruneRecord {
  data: PruneData;
  kind: Kind5;
  seq: Seq6;
}
/**
 * 请求级工具输出裁剪的水位前移：历史索引小于 `before` 的工具结果在视图中被截断。
 */
export interface PruneData {
  before: Before2;
}
/**
 * `session.updated` 记录。
 */
export interface SessionUpdatedRecord {
  data: SessionUpdatedData;
  kind: Kind6;
  seq: Seq7;
}
/**
 * 会话参数更新：写入时刻的全部可变参数（全量快照），之后的 resume 取最后一条。
 */
export interface SessionUpdatedData {
  at: At3;
  model: Model4;
  model_settings: SessionModelSettings1;
  title: Title5;
}
/**
 * 会话层对请求参数的覆盖；`None` 表示使用档案与定义的值，`reasoning_effort = "off"` 表示不传推理强度。
 */
export interface SessionModelSettings1 {
  reasoning_effort: ReasoningEffort1;
}
export interface Summaries {
  [k: string]: string;
}
/**
 * 回答一个挂起的待应答请求。
 */
export interface SessionRespondParams {
  request_id: RequestId;
  response: UserInputResponse;
  session_id: SessionId9;
}
/**
 * 回答：与 questions 按下标对齐，每题一个或多个字符串（选项的 label，或用户输入的文字）。
 */
export interface UserInputResponse {
  answers: Answers;
}
/**
 * 修改会话参数；None 表示该项不变。
 */
export interface SessionUpdateParams {
  model?: Model5;
  model_settings?: SessionModelSettings2 | null;
  session_id: SessionId10;
  title?: Title6;
}
/**
 * 会话层对请求参数的覆盖；`None` 表示使用档案与定义的值，`reasoning_effort = "off"` 表示不传推理强度。
 */
export interface SessionModelSettings2 {
  reasoning_effort?: ReasoningEffort2;
}
/**
 * 在会话的执行环境中运行一条用户命令。
 */
export interface ShellRunParams {
  command: Command1;
  session_id: SessionId11;
  timeout?: Timeout;
}
/**
 * 一条用户 shell 命令的结果；`text` 是交给模型的全文。
 */
export interface ShellResult {
  delivery: Delivery;
  exit_code: ExitCode1;
  id: Id9;
  text: Text2;
}
/**
 * 覆盖后的有效 skill（按 name 排序）与被跳过的问题项（按 path 排序）。
 */
export interface SkillList {
  problems: Problems;
  skills: Skills;
}
/**
 * 一个被跳过的无效 skill；`path` 是出问题的 SKILL.md 或 skills 目录。
 */
export interface SkillProblem {
  message: Message1;
  path: Path;
}
/**
 * 一个有效的 skill；只含 frontmatter 信息，正文由 skill 工具按需读取。
 */
export interface Skill {
  description: Description1;
  level: SkillLevel;
  model_invocable: ModelInvocable;
  name: Name4;
  path: Path1;
}
/**
 * 会话投影变化；summary 为 null 表示会话已删除。
 */
export interface SessionChanged {
  session_id: SessionId12;
  summary: SessionSummary | null;
}
/**
 * 一个会话事件：`revision` 是发布后的会话 revision。
 */
export interface SessionEvent {
  body: SessionEventBody;
  revision: Revision1;
  session_id: SessionId13;
}
/**
 * 一条会话记录（与 JSONL 中的一行相同，含 seq）。
 */
export interface RecordAppended {
  record: SessionRecord;
  type: Type14;
}
/**
 * 模型流式响应的一个增量（LiteLLM `choices[0].delta`）；Client 按 OpenAI 流规则合并进正在生成的消息。
 */
export interface ModelStreamed {
  delta: ChatDeltaSchema;
  run_id: RunId5;
  type: Type16;
}
/**
 * `Delta.model_dump(exclude_none=True)` 中 Ello 转发的键：LiteLLM 的增量块加上推理字段。
 */
export interface ChatDeltaSchema {
  content?: Content5;
  reasoning_content?: ReasoningContent1;
  role?: Role4;
  thinking_blocks?: ThinkingBlocks1;
  tool_calls?: ToolCalls2;
}
export interface ChatCompletionDeltaToolCallChunk {
  function?: ChatCompletionToolCallFunctionChunk;
  id?: Id10;
  index?: Index;
  type?: Type15;
}
/**
 * 本次模型请求失败并将重试；Client 丢弃本次请求已显示的增量。
 */
export interface ModelRetried {
  attempt: Attempt;
  delay: Delay;
  error: ErrorInfo;
  run_id: RunId6;
  type: Type17;
}
/**
 * 一个工具调用开始执行。
 */
export interface ToolCallStarted {
  call: ChatCompletionAssistantToolCall1;
  display: ToolDisplay;
  run_id: RunId7;
  type: Type19;
}
export interface ChatCompletionAssistantToolCall1 {
  function: ChatCompletionToolCallFunctionChunk;
  id: Id11;
  type: Type18;
}
/**
 * 一个工具调用已有结果（tool 消息）。
 */
export interface ToolCallFinished {
  result: ChatRecord;
  run_id: RunId8;
  summary: Summary3;
  type: Type20;
}
/**
 * 较早的大工具结果在请求视图中被裁剪。
 */
export interface ToolOutputPruned {
  pruned: Pruned;
  run_id: RunId9;
  tokens_after: TokensAfter;
  tokens_before: TokensBefore1;
  type: Type21;
}
/**
 * 开始压缩上下文；手动压缩不属于运行，`run_id` 为 None。
 */
export interface CompactionBegan {
  run_id: RunId10;
  trigger: CompactionTrigger;
  type: Type22;
}
/**
 * 上下文已压缩。
 */
export interface CompactionSucceeded {
  run_id: RunId11;
  tokens_after: TokensAfter1;
  tokens_before: TokensBefore2;
  trigger: CompactionTrigger;
  type: Type23;
}
/**
 * 本次压缩失败；`disabled` 表示已停止自动压缩。
 */
export interface CompactionErrored {
  disabled: Disabled;
  error: ErrorInfo;
  run_id: RunId12;
  trigger: CompactionTrigger;
  type: Type24;
}
/**
 * 待交付输入变化后的全量列表。
 */
export interface QueueChanged {
  queue: Queue1;
  type: Type25;
}
/**
 * 会话状态变化。
 */
export interface StatusChanged {
  status: SessionStatus;
  type: Type26;
}
/**
 * 会话累计用量或上下文占用变化。
 */
export interface UsageChanged {
  type: Type27;
  usage: SessionUsage;
}
/**
 * 一个待应答请求开始等待。
 */
export interface RequestOpened {
  request: PendingRequest;
  type: Type28;
}
/**
 * 待应答请求结束；回答随之后的 tool.finished 与工具结果记录到达。
 */
export interface RequestResolved {
  outcome: Outcome;
  request_id: RequestId1;
  type: Type29;
}
/**
 * 订阅被 Engine 结束：overflow 时重新订阅，session_closed 时会话已关闭或删除。
 */
export interface SessionUnsubscribed {
  reason: Reason;
  session_id: SessionId14;
}
/**
 * stream-json 的第一行：实际连上的 daemon 的版本与订阅时的会话快照。
 */
export interface StreamHeader {
  git_commit: GitCommit1;
  protocol_version: ProtocolVersion2;
  server_version: ServerVersion1;
  snapshot: SessionSnapshot;
  type: Type30;
}
/**
 * `ello -p --output-format json` 的唯一一行输出。
 */
export interface PrintResult {
  error: ErrorInfo | null;
  result: Result;
  run_id: RunId13;
  session_id: SessionId15;
  status: Status;
  usage: UsageTotals;
}
