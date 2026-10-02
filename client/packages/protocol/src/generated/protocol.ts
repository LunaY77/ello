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
export type Thinking = boolean | ('minimal' | 'low' | 'medium' | 'high' | 'xhigh') | null;
export type Title1 = string | null;
export type ConversationId = string | null;
export type FinishReason = ('stop' | 'length' | 'content_filter' | 'tool_call' | 'error') | null;
export type Kind = 'response';
export type Metadata = {
  [k: string]: unknown;
} | null;
export type ModelName = string | null;
export type Content = string;
export type Id3 = string | null;
export type PartKind = 'text';
export type ProviderDetails = {
  [k: string]: unknown;
} | null;
export type ProviderName = string | null;
export type Args = string | ToolSearchArgs | null;
export type Queries = string[];
export type Id4 = string | null;
export type PartKind1 = 'tool-call';
export type ProviderDetails1 = {
  [k: string]: unknown;
} | null;
export type ProviderName1 = string | null;
export type ToolCallId = string;
export type ToolKind = 'tool-search';
export type ToolName = 'search_tools';
export type Args1 = string | LoadCapabilityArgs | null;
/**
 * The id of the capability to load.
 */
export type Id5 = string;
export type Id6 = string | null;
export type PartKind2 = 'tool-call';
export type ProviderDetails2 = {
  [k: string]: unknown;
} | null;
export type ProviderName2 = string | null;
export type ToolCallId1 = string;
export type ToolKind1 = 'capability-load';
export type ToolName1 = 'load_capability';
export type Args2 =
  | string
  | {
      [k: string]: unknown;
    }
  | null;
export type Id7 = string | null;
export type PartKind3 = 'tool-call';
export type ProviderDetails3 = {
  [k: string]: unknown;
} | null;
export type ProviderName3 = string | null;
export type ToolCallId2 = string;
export type ToolKind2 = ('tool-search' | 'capability-load') | null;
export type ToolName2 = string;
export type Args3 = string | ToolSearchArgs | null;
export type Id8 = string | null;
export type PartKind4 = 'builtin-tool-call';
export type ProviderDetails4 = {
  [k: string]: unknown;
} | null;
export type ProviderName4 = string | null;
export type ToolCallId3 = string;
export type ToolKind3 = 'tool-search';
export type ToolName3 = 'tool_search';
export type Args4 =
  | string
  | {
      [k: string]: unknown;
    }
  | null;
export type Id9 = string | null;
export type PartKind5 = 'builtin-tool-call';
export type ProviderDetails5 = {
  [k: string]: unknown;
} | null;
export type ProviderName5 = string | null;
export type ToolCallId4 = string;
export type ToolKind4 = ('tool-search' | 'capability-load') | null;
export type ToolName4 = string;
export type Description = string | null;
export type Name1 = string;
export type DiscoveredTools = ToolSearchMatch[];
export type Message1 = string;
export type Outcome = 'success' | 'failed' | 'denied';
export type PartKind6 = 'builtin-tool-return';
export type ProviderDetails6 = {
  [k: string]: unknown;
} | null;
export type ProviderName6 = string | null;
export type Timestamp = string;
export type ToolCallId5 = string;
export type ToolKind5 = 'tool-search';
export type ToolName5 = 'tool_search';
export type Outcome1 = 'success' | 'failed' | 'denied';
export type PartKind7 = 'builtin-tool-return';
export type ProviderDetails7 = {
  [k: string]: unknown;
} | null;
export type ProviderName8 = string | null;
export type Timestamp1 = string;
export type ToolCallId6 = string;
export type ToolKind6 = ('tool-search' | 'capability-load') | null;
export type ToolName6 = string;
export type Content1 = string;
export type Id10 = string | null;
export type PartKind8 = 'thinking';
export type ProviderDetails8 = {
  [k: string]: unknown;
} | null;
export type ProviderName9 = string | null;
export type Signature = string | null;
export type Content2 = string | null;
export type Id11 = string | null;
export type PartKind9 = 'compaction';
export type ProviderDetails9 = {
  [k: string]: unknown;
} | null;
export type ProviderName10 = string | null;
export type Data = string;
/**
 * Identifier for the binary content, such as a unique ID.
 *
 * This identifier can be provided to the model in a message to allow it to refer to this file in a tool call argument,
 * and the tool can look up the file in question by iterating over the message history and finding the matching `BinaryContent`.
 *
 * This identifier is only automatically passed to the model when the `BinaryContent` is returned by a tool.
 * If you're passing the `BinaryContent` as a user message, it's up to you to include a separate text part with the identifier,
 * e.g. "This is file <identifier>:" preceding the `BinaryContent`.
 *
 * It's also included in inline-text delimiters for providers that require inlining text documents, so the model can
 * distinguish multiple files.
 */
export type Identifier4 = string;
export type Kind5 = 'binary';
export type MediaType4 =
  | ('audio/wav' | 'audio/mpeg' | 'audio/ogg' | 'audio/flac' | 'audio/aiff' | 'audio/aac')
  | ('image/jpeg' | 'image/png' | 'image/gif' | 'image/webp')
  | (
      | 'application/pdf'
      | 'text/plain'
      | 'text/csv'
      | 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
      | 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
      | 'text/html'
      | 'text/markdown'
      | 'application/msword'
      | 'application/vnd.ms-excel'
    )
  | string;
export type VendorMetadata4 = {
  [k: string]: unknown;
} | null;
export type Id12 = string | null;
export type PartKind10 = 'file';
export type ProviderDetails10 = {
  [k: string]: unknown;
} | null;
export type ProviderName11 = string | null;
export type Parts = (
  | TextPart
  | ToolSearchCallPart
  | LoadCapabilityCallPart
  | ToolCallPart
  | NativeToolSearchCallPart
  | NativeToolCallPart
  | NativeToolSearchReturnPart
  | NativeToolReturnPart
  | ThinkingPart
  | CompactionPart
  | FilePart
)[];
export type ProviderDetails11 = {
  [k: string]: unknown;
} | null;
export type ProviderName12 = string | null;
export type ProviderResponseId = string | null;
export type ProviderUrl = string | null;
export type RunId1 = string | null;
export type State1 = 'complete' | 'incomplete' | 'interrupted';
export type Timestamp2 = string;
export type CacheAudioReadTokens = number;
export type CacheReadTokens = number;
export type CacheWriteTokens = number;
export type InputAudioTokens = number;
export type InputTokens = number;
export type OutputAudioTokens = number;
export type OutputTokens = number;
export type UserInputOutput =
  | string
  | (
      string | TextContent | (ImageUrl | AudioUrl | DocumentUrl | VideoUrl | BinaryContent | UploadedFile) | CachePoint
    )[];
export type Content3 = string;
export type Kind7 = 'text-content';
export type ForceDownload = boolean | 'allow-local';
/**
 * The identifier of the file, such as a unique ID.
 *
 * This identifier can be provided to the model in a message to allow it to refer to this file in a tool call argument,
 * and the tool can look up the file in question by iterating over the message history and finding the matching `FileUrl`.
 *
 * This identifier is only automatically passed to the model when the `FileUrl` is returned by a tool.
 * If you're passing the `FileUrl` as a user message, it's up to you to include a separate text part with the identifier,
 * e.g. "This is file <identifier>:" preceding the `FileUrl`.
 *
 * It's also included in inline-text delimiters for providers that require inlining text documents, so the model can
 * distinguish multiple files.
 */
export type Identifier = string;
export type Kind1 = 'image-url';
/**
 * Return the media type of the file, based on the URL or the provided `media_type`.
 */
export type MediaType = string;
export type Url = string;
export type VendorMetadata = {
  [k: string]: unknown;
} | null;
export type ForceDownload1 = boolean | 'allow-local';
/**
 * The identifier of the file, such as a unique ID.
 *
 * This identifier can be provided to the model in a message to allow it to refer to this file in a tool call argument,
 * and the tool can look up the file in question by iterating over the message history and finding the matching `FileUrl`.
 *
 * This identifier is only automatically passed to the model when the `FileUrl` is returned by a tool.
 * If you're passing the `FileUrl` as a user message, it's up to you to include a separate text part with the identifier,
 * e.g. "This is file <identifier>:" preceding the `FileUrl`.
 *
 * It's also included in inline-text delimiters for providers that require inlining text documents, so the model can
 * distinguish multiple files.
 */
export type Identifier1 = string;
export type Kind2 = 'audio-url';
/**
 * Return the media type of the file, based on the URL or the provided `media_type`.
 */
export type MediaType1 = string;
export type Url1 = string;
export type VendorMetadata1 = {
  [k: string]: unknown;
} | null;
export type ForceDownload2 = boolean | 'allow-local';
/**
 * The identifier of the file, such as a unique ID.
 *
 * This identifier can be provided to the model in a message to allow it to refer to this file in a tool call argument,
 * and the tool can look up the file in question by iterating over the message history and finding the matching `FileUrl`.
 *
 * This identifier is only automatically passed to the model when the `FileUrl` is returned by a tool.
 * If you're passing the `FileUrl` as a user message, it's up to you to include a separate text part with the identifier,
 * e.g. "This is file <identifier>:" preceding the `FileUrl`.
 *
 * It's also included in inline-text delimiters for providers that require inlining text documents, so the model can
 * distinguish multiple files.
 */
export type Identifier2 = string;
export type Kind3 = 'document-url';
/**
 * Return the media type of the file, based on the URL or the provided `media_type`.
 */
export type MediaType2 = string;
export type Url2 = string;
export type VendorMetadata2 = {
  [k: string]: unknown;
} | null;
export type ForceDownload3 = boolean | 'allow-local';
/**
 * The identifier of the file, such as a unique ID.
 *
 * This identifier can be provided to the model in a message to allow it to refer to this file in a tool call argument,
 * and the tool can look up the file in question by iterating over the message history and finding the matching `FileUrl`.
 *
 * This identifier is only automatically passed to the model when the `FileUrl` is returned by a tool.
 * If you're passing the `FileUrl` as a user message, it's up to you to include a separate text part with the identifier,
 * e.g. "This is file <identifier>:" preceding the `FileUrl`.
 *
 * It's also included in inline-text delimiters for providers that require inlining text documents, so the model can
 * distinguish multiple files.
 */
export type Identifier3 = string;
export type Kind4 = 'video-url';
/**
 * Return the media type of the file, based on the URL or the provided `media_type`.
 */
export type MediaType3 = string;
export type Url3 = string;
export type VendorMetadata3 = {
  [k: string]: unknown;
} | null;
export type FileId = string;
/**
 * The identifier of the file, such as a unique ID.
 *
 * This identifier can be provided to the model in a message to allow it to refer to this file in a tool call argument,
 * and the tool can look up the file in question by iterating over the message history and finding the matching `UploadedFile`.
 *
 * This identifier is only automatically passed to the model when the `UploadedFile` is returned by a tool.
 * If you're passing the `UploadedFile` as a user message, it's up to you to include a separate text part with the identifier,
 * e.g. "This is file <identifier>:" preceding the `UploadedFile`.
 */
export type Identifier5 = string;
export type Kind6 = 'uploaded-file';
/**
 * Return the media type of the file, inferred from `file_id` if not explicitly provided.
 *
 * Note: Inference relies on the file extension in `file_id`.
 * For opaque file IDs (e.g., `'file-abc123'`), the media type will default to `'application/octet-stream'`.
 * Inference relies on Python's `mimetypes` module, whose results may vary across platforms.
 *
 * Required by some providers (e.g., Bedrock) for certain file types.
 */
export type MediaType5 = string;
export type ProviderName7 =
  'anthropic' | 'openai' | 'google' | 'google-cloud' | 'google-gla' | 'google-vertex' | 'bedrock' | 'xai';
export type VendorMetadata5 = {
  [k: string]: unknown;
} | null;
export type Kind8 = 'cache-point';
export type Ttl = '5m' | '1h';
export type Id13 = string;
export type InputKind = 'steer' | 'follow_up';
export type Queue = QueuedInput[];
export type CreatedAt = string;
export type Id14 = string;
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
export type Description1 = string;
/**
 * Choice text shown to the user, 1-5 words
 */
export type Label = string;
/**
 * The full question, ending with a question mark
 */
export type Question = string;
export type RunId2 = string;
export type Requests = PendingRequest[];
export type Revision = number;
export type Seq = number;
export type SessionId2 = string;
export type Tokens = number;
export type Window = number | null;
export type CacheAudioReadTokens1 = number;
export type CacheReadTokens1 = number;
export type CacheWriteTokens1 = number;
export type InputAudioTokens1 = number;
export type InputTokens1 = number;
export type OutputAudioTokens1 = number;
export type OutputTokens1 = number;
export type Requests1 = number;
export type ToolCalls = number;
export type SessionId3 = string;
export type ExportFormat = 'markdown' | 'jsonl';
export type SessionId4 = string;
export type Content4 = string;
export type Before = number | null;
export type SessionId5 = string;
export type Agent2 = string;
export type Cwd5 = string;
export type Id15 = string;
export type ProjectedRunStatus = 'running' | RunStatus;
export type RunStatus = 'completed' | 'failed' | 'cancelled' | 'interrupted';
export type Title2 = string | null;
export type UpdatedAt = string;
export type UserInputInput =
  | string
  | (
      | string
      | TextContent1
      | (ImageUrl1 | AudioUrl1 | DocumentUrl1 | VideoUrl1 | BinaryContent1 | UploadedFile1)
      | CachePoint1
    )[];
export type Content5 = string;
export type Kind9 = 'text-content';
export type ForceDownload4 = boolean | 'allow-local';
export type Identifier6 = string | null;
export type Kind10 = 'image-url';
export type MediaType6 = string | null;
export type Url4 = string;
export type VendorMetadata6 = {
  [k: string]: unknown;
} | null;
export type ForceDownload5 = boolean | 'allow-local';
export type Identifier7 = string | null;
export type Kind11 = 'audio-url';
export type MediaType7 = string | null;
export type Url5 = string;
export type VendorMetadata7 = {
  [k: string]: unknown;
} | null;
export type ForceDownload6 = boolean | 'allow-local';
export type Identifier8 = string | null;
export type Kind12 = 'document-url';
export type MediaType8 = string | null;
export type Url6 = string;
export type VendorMetadata8 = {
  [k: string]: unknown;
} | null;
export type ForceDownload7 = boolean | 'allow-local';
export type Identifier9 = string | null;
export type Kind13 = 'video-url';
export type MediaType9 = string | null;
export type Url7 = string;
export type VendorMetadata9 = {
  [k: string]: unknown;
} | null;
export type Data1 = string;
export type Identifier10 = string | null;
export type Kind14 = 'binary';
export type MediaType10 =
  | ('audio/wav' | 'audio/mpeg' | 'audio/ogg' | 'audio/flac' | 'audio/aiff' | 'audio/aac')
  | ('image/jpeg' | 'image/png' | 'image/gif' | 'image/webp')
  | (
      | 'application/pdf'
      | 'text/plain'
      | 'text/csv'
      | 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
      | 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
      | 'text/html'
      | 'text/markdown'
      | 'application/msword'
      | 'application/vnd.ms-excel'
    )
  | string;
export type VendorMetadata10 = {
  [k: string]: unknown;
} | null;
export type FileId1 = string;
export type Identifier11 = string | null;
export type Kind15 = 'uploaded-file';
export type MediaType11 = string | null;
export type ProviderName13 =
  'anthropic' | 'openai' | 'google' | 'google-cloud' | 'google-gla' | 'google-vertex' | 'bedrock' | 'xai';
export type VendorMetadata11 = {
  [k: string]: unknown;
} | null;
export type Kind16 = 'cache-point';
export type Ttl1 = '5m' | '1h';
export type InputId = string;
export type SessionId6 = string;
export type RunId3 = string | null;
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
export type Summary = string;
export type Title3 = string;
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
export type Id16 = string;
export type Interactive2 = boolean;
export type Model2 = string;
export type V = 1;
export type Kind17 = 'session.created';
export type Seq1 = number;
export type Data2 = ModelRequest | ModelResponse;
export type ConversationId1 = string | null;
export type Instructions1 = string | null;
export type Kind18 = 'request';
export type Metadata5 = {
  [k: string]: unknown;
} | null;
export type Content6 = string;
export type DynamicRef = string | null;
export type PartKind11 = 'system-prompt';
export type Timestamp3 = string;
export type Content7 =
  | string
  | (
      string | TextContent | (ImageUrl | AudioUrl | DocumentUrl | VideoUrl | BinaryContent | UploadedFile) | CachePoint
    )[];
export type PartKind12 = 'user-prompt';
export type Timestamp4 = string;
export type Outcome2 = 'success' | 'failed' | 'denied';
export type PartKind13 = 'tool-return';
export type Timestamp5 = string;
export type ToolCallId7 = string;
export type ToolKind7 = 'tool-search';
export type ToolName7 = 'search_tools';
export type Instructions2 = string;
export type Outcome3 = 'success' | 'failed' | 'denied';
export type PartKind14 = 'tool-return';
export type Timestamp6 = string;
export type ToolCallId8 = string;
export type ToolKind8 = 'capability-load';
export type ToolName8 = 'load_capability';
export type ToolReturnContent =
  | (ImageUrl | AudioUrl | DocumentUrl | VideoUrl | BinaryContent | UploadedFile)
  | ToolReturnContent[]
  | {
      [k: string]: ToolReturnContent;
    }
  | unknown;
export type Outcome4 = 'success' | 'failed' | 'denied';
export type PartKind15 = 'tool-return';
export type Timestamp7 = string;
export type ToolCallId9 = string;
export type ToolKind9 = ('tool-search' | 'capability-load') | null;
export type ToolName9 = string;
export type Content8 = ErrorDetails[] | string;
export type Loc = (number | string)[];
export type Msg = string;
export type Type = string;
export type Url8 = string;
export type PartKind16 = 'retry-prompt';
export type Timestamp8 = string;
export type ToolCallId10 = string;
export type ToolName10 = string | null;
export type Parts1 = (
  SystemPromptPart | UserPromptPart | ToolSearchReturnPart | LoadCapabilityReturnPart | ToolReturnPart | RetryPromptPart
)[];
export type RunId4 = string | null;
export type Timestamp9 = string | null;
export type Kind19 = 'message';
export type Seq2 = number;
export type At = string;
export type RunId5 = string;
export type Kind20 = 'run.started';
export type Seq3 = number;
export type At1 = string;
export type ErrorMessage = string | null;
export type RunId6 = string;
export type Kind21 = 'run.ended';
export type Seq4 = number;
export type FirstKept = number;
export type ModifiedFiles = string[];
export type ReadFiles = string[];
export type Summary1 = string;
export type TokensBefore = number;
export type Kind22 = 'compaction';
export type Seq5 = number;
export type Before2 = number;
export type Kind23 = 'prune';
export type Seq6 = number;
export type At2 = string;
export type Model3 = string;
export type Title4 = string | null;
export type Kind24 = 'session.updated';
export type Seq7 = number;
export type Records = SessionRecord[];
export type RequestId = string;
export type Answers = string[][];
export type SessionId9 = string;
export type Model4 = string | null;
export type Thinking1 = boolean | ('minimal' | 'low' | 'medium' | 'high' | 'xhigh') | null;
export type SessionId10 = string;
export type Title5 = string | null;
export type Command = string;
export type SessionId11 = string;
export type Timeout = number;
export type Delivery = 'history' | 'queued';
export type ExitCode = number;
export type Id17 = string;
export type Text = string;
export type Message2 = string;
export type Path = string;
export type Problems = SkillProblem[];
export type Description2 = string;
/**
 * skill 的来源级别；同名时项目级覆盖用户级。
 */
export type SkillLevel = 'user' | 'project';
export type ModelInvocable = boolean;
export type Name2 = string;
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
export type Type1 = 'record';
export type Event = PartStartEvent | PartDeltaEvent | PartEndEvent | FinalResultEvent;
export type EventKind = 'part_start';
export type Index = number;
export type Part =
  | TextPart
  | ToolSearchCallPart
  | LoadCapabilityCallPart
  | ToolCallPart
  | NativeToolSearchCallPart
  | NativeToolCallPart
  | NativeToolSearchReturnPart
  | NativeToolReturnPart
  | ThinkingPart
  | CompactionPart
  | FilePart;
export type PreviousPartKind =
  ('text' | 'thinking' | 'tool-call' | 'builtin-tool-call' | 'builtin-tool-return' | 'compaction' | 'file') | null;
export type Delta = TextPartDelta | ThinkingPartDelta | ToolCallPartDelta;
export type ContentDelta = string;
export type PartDeltaKind = 'text';
export type ProviderDetails12 = {
  [k: string]: unknown;
} | null;
export type ProviderName14 = string | null;
export type ContentDelta1 = string | null;
export type PartDeltaKind1 = 'thinking';
export type ProviderDetails13 = {
  [k: string]: unknown;
} | null;
export type ProviderName15 = string | null;
export type SignatureDelta = string | null;
export type ArgsDelta =
  | string
  | {
      [k: string]: unknown;
    }
  | null;
export type PartDeltaKind2 = 'tool_call';
export type ProviderDetails14 = {
  [k: string]: unknown;
} | null;
export type ProviderName16 = string | null;
export type ToolCallId11 = string | null;
export type ToolNameDelta = string | null;
export type EventKind1 = 'part_delta';
export type Index1 = number;
export type EventKind2 = 'part_end';
export type Index2 = number;
export type NextPartKind =
  ('text' | 'thinking' | 'tool-call' | 'builtin-tool-call' | 'builtin-tool-return' | 'compaction' | 'file') | null;
export type Part1 =
  | TextPart
  | ToolSearchCallPart
  | LoadCapabilityCallPart
  | ToolCallPart
  | NativeToolSearchCallPart
  | NativeToolCallPart
  | NativeToolSearchReturnPart
  | NativeToolReturnPart
  | ThinkingPart
  | CompactionPart
  | FilePart;
export type EventKind3 = 'final_result';
export type ToolCallId12 = string | null;
export type ToolName11 = string | null;
export type RunId7 = string;
export type Type2 = 'model.stream';
export type Attempt = number;
export type Delay = number;
export type RunId8 = string;
export type Type3 = 'model.retrying';
export type RunId9 = string;
export type Type4 = 'tool.called';
export type Part2 = ToolReturnPart | RetryPromptPart;
export type RunId10 = string;
export type Summary2 = string | null;
export type Type5 = 'tool.finished';
export type Pruned = number;
export type RunId11 = string;
export type TokensAfter = number;
export type TokensBefore1 = number;
export type Type6 = 'context.pruned';
export type RunId12 = string | null;
export type CompactionTrigger = 'auto' | 'reactive' | 'manual';
export type Type7 = 'compaction.started';
export type RunId13 = string | null;
export type TokensAfter1 = number;
export type TokensBefore2 = number;
export type Type8 = 'context.compacted';
export type Disabled = boolean;
export type RunId14 = string | null;
export type Type9 = 'compaction.failed';
export type Queue1 = QueuedInput[];
export type Type10 = 'queue.changed';
export type Type11 = 'status.changed';
export type Type12 = 'usage.changed';
export type Type13 = 'request.opened';
export type Outcome5 = 'answered' | 'cancelled';
export type RequestId1 = string;
export type Type14 = 'request.resolved';
export type Revision1 = number;
export type SessionId13 = string;
export type Reason = 'overflow' | 'session_closed';
export type SessionId14 = string;
export type GitCommit1 = string | null;
export type ProtocolVersion2 = 1;
export type ServerVersion1 = string;
export type Type15 = 'stream_header';
export type Result = string | null;
export type RunId15 = string;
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
 */
export interface SessionSnapshot {
  agent: Agent1;
  cwd: Cwd4;
  interactive: Interactive1;
  params: SessionParams;
  partial: ModelResponse | null;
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
 * 会话层对请求设置的覆盖；字段名与 Pydantic AI ModelSettings 的键相同。`None` 表示使用档案与定义的值。
 */
export interface SessionModelSettings {
  thinking: Thinking;
}
/**
 * A response from a model, e.g. a message from the model to the Pydantic AI app.
 */
export interface ModelResponse {
  conversation_id: ConversationId;
  finish_reason: FinishReason;
  kind: Kind;
  metadata: Metadata;
  model_name: ModelName;
  parts: Parts;
  provider_details: ProviderDetails11;
  provider_name: ProviderName12;
  provider_response_id: ProviderResponseId;
  provider_url: ProviderUrl;
  run_id: RunId1;
  state: State1;
  timestamp: Timestamp2;
  usage: RequestUsage;
}
/**
 * A plain text response from a model.
 */
export interface TextPart {
  content: Content;
  id: Id3;
  part_kind: PartKind;
  provider_details: ProviderDetails;
  provider_name: ProviderName;
}
/**
 * Typed view of a [`ToolCallPart`][pydantic_ai.messages.ToolCallPart] for the local `search_tools` function call.
 *
 * Used on the local-fallback path (and as the synthetic-injection target on
 * non-native providers receiving cross-provider history). The native server-side
 * path uses
 * [`NativeToolSearchCallPart`][pydantic_ai.messages.NativeToolSearchCallPart]
 * instead.
 *
 * To detect a tool-search part regardless of execution path (native server-side
 * vs. local fallback), check `part.tool_kind == 'tool-search'` — this works
 * across both call/return and both server/local variants.
 *
 * Shadows `args` with the canonical typed shape. The `str` variant covers the
 * streaming / partial-args case before parsing completes; once parsed,
 * `args` is a [`ToolSearchArgs`][pydantic_ai.messages.ToolSearchArgs]
 * `TypedDict`.
 */
export interface ToolSearchCallPart {
  args: Args;
  id: Id4;
  part_kind: PartKind1;
  provider_details: ProviderDetails1;
  provider_name: ProviderName1;
  tool_call_id: ToolCallId;
  tool_kind: ToolKind;
  tool_name: ToolName;
}
/**
 * Typed arguments for a tool-search call.
 *
 * Carried on
 * [`NativeToolSearchCallPart.args`][pydantic_ai.messages.NativeToolSearchCallPart.args]
 * (native server-side path) and
 * [`ToolSearchCallPart.args`][pydantic_ai.messages.ToolSearchCallPart.args]
 * (local-fallback path) as the canonical cross-provider shape. Each adapter
 * normalizes its provider's wire format into this shape on parse, and rebuilds the
 * wire format from this shape on emit.
 */
export interface ToolSearchArgs {
  queries: Queries;
}
/**
 * Typed `ToolCallPart` for the `load_capability` tool.
 */
export interface LoadCapabilityCallPart {
  args: Args1;
  id: Id6;
  part_kind: PartKind2;
  provider_details: ProviderDetails2;
  provider_name: ProviderName2;
  tool_call_id: ToolCallId1;
  tool_kind: ToolKind1;
  tool_name: ToolName1;
}
/**
 * Typed arguments for a `load_capability` tool call.
 */
export interface LoadCapabilityArgs {
  id: Id5;
}
/**
 * A tool call from a model.
 */
export interface ToolCallPart {
  args: Args2;
  id: Id7;
  part_kind: PartKind3;
  provider_details: ProviderDetails3;
  provider_name: ProviderName3;
  tool_call_id: ToolCallId2;
  tool_kind: ToolKind2;
  tool_name: ToolName2;
}
/**
 * Typed view of a [`NativeToolCallPart`][pydantic_ai.messages.NativeToolCallPart] for tool search.
 *
 * Used on the native server-side tool-search path (Anthropic BM25/regex, OpenAI
 * Responses) where the provider executes the search and emits a native result.
 * The local-fallback path uses
 * [`ToolSearchCallPart`][pydantic_ai.messages.ToolSearchCallPart] instead.
 *
 * To detect a tool-search part regardless of execution path (native server-side
 * vs. local fallback), check `part.tool_kind == 'tool-search'` — this works
 * across both call/return and both server/local variants.
 *
 * Shadows `args` with a narrower type. The `str` variant covers the
 * streaming / partial-args case before parsing completes; once parsed,
 * `args` is a [`ToolSearchArgs`][pydantic_ai.messages.ToolSearchArgs]
 * `TypedDict`.
 */
export interface NativeToolSearchCallPart {
  args: Args3;
  id: Id8;
  part_kind: PartKind4;
  provider_details: ProviderDetails4;
  provider_name: ProviderName4;
  tool_call_id: ToolCallId3;
  tool_kind: ToolKind3;
  tool_name: ToolName3;
}
/**
 * A tool call to a native tool.
 *
 * For native tools with a stable cross-provider shape (currently `tool_search`), this base
 * class can be promoted to a typed subclass with a narrowed `args` `TypedDict`. See
 * [`NativeToolSearchCallPart`][pydantic_ai.messages.NativeToolSearchCallPart] for the
 * canonical example.
 *
 * Adding a typed subclass for a future native tool (see `pydantic_ai._tool_search` for
 * a worked example):
 *
 * 1. Add a sibling `pydantic_ai/_<name>.py` module that defines the cross-provider
 *    `TypedDict`s, the `NativeToolCallPart` / `NativeToolReturnPart` subclasses,
 *    and registers their narrowers into `_NATIVE_CALL_NARROWERS` /
 *    `_NATIVE_RETURN_NARROWERS` keyed by `tool_kind`. Subclass overrides
 *    `tool_kind: Literal['<emitter>']` to match the emitting
 *    [`AbstractNativeTool.kind`][pydantic_ai.native_tools.AbstractNativeTool.kind],
 *    and shadows `args` / `content` with a narrower type.
 * 2. Late-import the new module from this file (alongside the existing tool-search
 *    import) so registration runs whenever `pydantic_ai.messages` is imported.
 * 3. Add the subclass to `ModelResponsePart`'s discriminated union and to
 *    `_model_response_part_discriminator` so Pydantic deserialization auto-promotes
 *    on `model_validate` / `model_validate_json`.
 *
 * Dispatch is by `tool_kind`, not `tool_name`. This protects users whose tools happen to
 * share a name with one of ours from accidentally getting their parts promoted (and
 * failing shape validation against the typed `args`/`content`).
 *
 * The `provider_details` field carries genuinely non-portable provider extras
 * (e.g. Anthropic's `strategy: 'bm25' | 'regex'` for tool search). Promote a field
 * to a typed slot in `args` / `content` only when at least two of OpenAI, Anthropic,
 * and Google support it (cf. [issue #3885](https://github.com/pydantic/pydantic-ai/issues/3885)).
 *
 * MCP server tools land here with `tool_kind='mcp_server'` (label stays in
 * `tool_name='mcp_server:<label>'`); typed-subclass work for MCP is tracked by
 * [issue #3561](https://github.com/pydantic/pydantic-ai/issues/3561).
 */
export interface NativeToolCallPart {
  args: Args4;
  id: Id9;
  part_kind: PartKind5;
  provider_details: ProviderDetails5;
  provider_name: ProviderName5;
  tool_call_id: ToolCallId4;
  tool_kind: ToolKind4;
  tool_name: ToolName4;
}
/**
 * Typed view of a [`NativeToolReturnPart`][pydantic_ai.messages.NativeToolReturnPart] for tool search.
 *
 * Used on the native server-side tool-search path (Anthropic BM25/regex, OpenAI
 * Responses) where the provider executes the search and emits a native result.
 * The local-fallback path uses
 * [`ToolSearchReturnPart`][pydantic_ai.messages.ToolSearchReturnPart] instead.
 *
 * To detect a tool-search part regardless of execution path (native server-side
 * vs. local fallback), check `part.tool_kind == 'tool-search'` — this works
 * across both call/return and both server/local variants.
 *
 * Shadows `content` with a narrower
 * [`ToolSearchReturnContent`][pydantic_ai.messages.ToolSearchReturnContent]
 * `TypedDict`.
 */
export interface NativeToolSearchReturnPart {
  content: ToolSearchReturnContent;
  metadata: Metadata1;
  outcome: Outcome;
  part_kind: PartKind6;
  provider_details: ProviderDetails6;
  provider_name: ProviderName6;
  timestamp: Timestamp;
  tool_call_id: ToolCallId5;
  tool_kind: ToolKind5;
  tool_name: ToolName5;
}
/**
 * Typed return value of the framework-managed tool-search builtin.
 *
 * Carried on
 * [`NativeToolSearchReturnPart.content`][pydantic_ai.messages.NativeToolSearchReturnPart.content]
 * (native server-side path) and
 * [`ToolSearchReturnPart.content`][pydantic_ai.messages.ToolSearchReturnPart.content]
 * (local-fallback path) as the canonical cross-provider shape.
 */
export interface ToolSearchReturnContent {
  discovered_tools: DiscoveredTools;
  message: Message1;
}
/**
 * A single match in a tool-search result.
 */
export interface ToolSearchMatch {
  description: Description;
  name: Name1;
}
export interface Metadata1 {
  [k: string]: unknown;
}
/**
 * A tool return message from a native tool.
 *
 * For native tools with a stable cross-provider shape (currently `tool_search`), a
 * `NativeToolReturnPart` may be promoted to a typed subclass like
 * [`NativeToolSearchReturnPart`][pydantic_ai.messages.NativeToolSearchReturnPart]
 * with a narrowed `content` `TypedDict`. See `NativeToolCallPart` for the pattern.
 */
export interface NativeToolReturnPart {
  content: unknown;
  metadata: Metadata2;
  outcome: Outcome1;
  part_kind: PartKind7;
  provider_details: ProviderDetails7;
  provider_name: ProviderName8;
  timestamp: Timestamp1;
  tool_call_id: ToolCallId6;
  tool_kind: ToolKind6;
  tool_name: ToolName6;
}
export interface Metadata2 {
  [k: string]: unknown;
}
/**
 * A thinking response from a model.
 */
export interface ThinkingPart {
  content: Content1;
  id: Id10;
  part_kind: PartKind8;
  provider_details: ProviderDetails8;
  provider_name: ProviderName9;
  signature: Signature;
}
/**
 * A compaction part that summarizes previous conversation history.
 *
 * Compaction parts contain an opaque or readable summary of prior messages,
 * produced by provider-specific compaction mechanisms. They must be round-tripped
 * back to the same provider in subsequent requests.
 *
 * For Anthropic, `content` contains a readable text summary.
 * For OpenAI, `content` is `None` and the encrypted data is stored in `provider_details`.
 */
export interface CompactionPart {
  content: Content2;
  id: Id11;
  part_kind: PartKind9;
  provider_details: ProviderDetails9;
  provider_name: ProviderName10;
}
/**
 * A file response from a model.
 */
export interface FilePart {
  content: BinaryContent;
  id: Id12;
  part_kind: PartKind10;
  provider_details: ProviderDetails10;
  provider_name: ProviderName11;
}
/**
 * Binary content, e.g. an audio or image file.
 */
export interface BinaryContent {
  data: Data;
  identifier: Identifier4;
  kind: Kind5;
  media_type: MediaType4;
  vendor_metadata: VendorMetadata4;
}
/**
 * LLM usage associated with a single request.
 *
 * This is an implementation of `genai_prices.types.AbstractUsage` so it can be used to calculate the price of the
 * request using [genai-prices](https://github.com/pydantic/genai-prices).
 */
export interface RequestUsage {
  cache_audio_read_tokens: CacheAudioReadTokens;
  cache_read_tokens: CacheReadTokens;
  cache_write_tokens: CacheWriteTokens;
  details: Details;
  input_audio_tokens: InputAudioTokens;
  input_tokens: InputTokens;
  output_audio_tokens: OutputAudioTokens;
  output_tokens: OutputTokens;
}
export interface Details {
  [k: string]: number;
}
/**
 * 一条已接收、尚未交付给模型的输入。
 */
export interface QueuedInput {
  content: UserInputOutput;
  id: Id13;
  kind: InputKind;
}
/**
 * String content that is tagged with additional metadata.
 *
 * This is useful for including metadata that can be accessed programmatically by the application, but is not sent to the LLM.
 */
export interface TextContent {
  content: Content3;
  kind: Kind7;
  metadata: Metadata3;
}
export interface Metadata3 {
  [k: string]: unknown;
}
/**
 * A URL to an image.
 */
export interface ImageUrl {
  force_download: ForceDownload;
  identifier: Identifier;
  kind: Kind1;
  media_type: MediaType;
  url: Url;
  vendor_metadata: VendorMetadata;
}
/**
 * A URL to an audio file.
 */
export interface AudioUrl {
  force_download: ForceDownload1;
  identifier: Identifier1;
  kind: Kind2;
  media_type: MediaType1;
  url: Url1;
  vendor_metadata: VendorMetadata1;
}
/**
 * The URL of the document.
 */
export interface DocumentUrl {
  force_download: ForceDownload2;
  identifier: Identifier2;
  kind: Kind3;
  media_type: MediaType2;
  url: Url2;
  vendor_metadata: VendorMetadata2;
}
/**
 * A URL to a video.
 */
export interface VideoUrl {
  force_download: ForceDownload3;
  identifier: Identifier3;
  kind: Kind4;
  media_type: MediaType3;
  url: Url3;
  vendor_metadata: VendorMetadata3;
}
/**
 * A reference to a file uploaded to a provider's file storage by ID.
 *
 * This allows referencing files that have been uploaded via provider-specific file APIs
 * rather than providing the file content directly.
 *
 * Supported by:
 *
 * - [`AnthropicModel`][pydantic_ai.models.anthropic.AnthropicModel]
 * - [`OpenAIChatModel`][pydantic_ai.models.openai.OpenAIChatModel]
 * - [`OpenAIResponsesModel`][pydantic_ai.models.openai.OpenAIResponsesModel]
 * - [`BedrockConverseModel`][pydantic_ai.models.bedrock.BedrockConverseModel]
 * - [`GoogleModel`][pydantic_ai.models.google.GoogleModel] (Gemini API: [Files API](https://ai.google.dev/gemini-api/docs/files) URIs, Google Cloud: GCS `gs://` URIs)
 * - [`XaiModel`][pydantic_ai.models.xai.XaiModel]
 */
export interface UploadedFile {
  file_id: FileId;
  identifier: Identifier5;
  kind: Kind6;
  media_type: MediaType5;
  provider_name: ProviderName7;
  vendor_metadata: VendorMetadata5;
}
/**
 * A cache point marker for prompt caching.
 *
 * Can be inserted into UserPromptPart.content to mark cache boundaries.
 * Models that don't support caching will filter these out.
 *
 * Supported by:
 *
 * - Anthropic
 * - Amazon Bedrock (Converse API)
 * - OpenRouter (Anthropic and Gemini models)
 */
export interface CachePoint {
  kind: Kind8;
  ttl: Ttl;
}
/**
 * 一个等待用户回答的请求；`id` 是发起它的 tool_call_id，`created_at` 是 ActiveSession 收到它的时刻。
 */
export interface PendingRequest {
  created_at: CreatedAt;
  id: Id14;
  params: UserInputRequest;
  run_id: RunId2;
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
  description: Description1;
  label: Label;
}
/**
 * 会话累计用量与当前上下文占用。
 */
export interface SessionUsage {
  context: ContextUsage;
  total: RunUsage;
}
/**
 * 当前请求视图的大小；比例由 Client 计算。
 */
export interface ContextUsage {
  tokens: Tokens;
  window: Window;
}
/**
 * LLM usage associated with an agent run.
 *
 * Responsibility for calculating request usage is on the model; Pydantic AI simply sums the usage information across requests.
 */
export interface RunUsage {
  cache_audio_read_tokens: CacheAudioReadTokens1;
  cache_read_tokens: CacheReadTokens1;
  cache_write_tokens: CacheWriteTokens1;
  details: Details1;
  input_audio_tokens: InputAudioTokens1;
  input_tokens: InputTokens1;
  output_audio_tokens: OutputAudioTokens1;
  output_tokens: OutputTokens1;
  requests: Requests1;
  tool_calls: ToolCalls;
}
export interface Details1 {
  [k: string]: number;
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
  id: Id15;
  run_status: ProjectedRunStatus | null;
  title: Title2;
  updated_at: UpdatedAt;
  usage: RunUsage;
}
/**
 * 提交一条输入；input_id 由 Client 生成，重发复用同一个。
 */
export interface SessionInputParams {
  content: UserInputInput;
  input_id: InputId;
  kind?: 'steer' | 'follow_up';
  session_id: SessionId6;
}
/**
 * String content that is tagged with additional metadata.
 *
 * This is useful for including metadata that can be accessed programmatically by the application, but is not sent to the LLM.
 */
export interface TextContent1 {
  content: Content5;
  kind?: Kind9;
  metadata?: Metadata4;
}
export interface Metadata4 {
  [k: string]: unknown;
}
/**
 * A URL to an image.
 */
export interface ImageUrl1 {
  force_download?: ForceDownload4;
  identifier?: Identifier6;
  kind?: Kind10;
  media_type?: MediaType6;
  url: Url4;
  vendor_metadata?: VendorMetadata6;
}
/**
 * A URL to an audio file.
 */
export interface AudioUrl1 {
  force_download?: ForceDownload5;
  identifier?: Identifier7;
  kind?: Kind11;
  media_type?: MediaType7;
  url: Url5;
  vendor_metadata?: VendorMetadata7;
}
/**
 * The URL of the document.
 */
export interface DocumentUrl1 {
  force_download?: ForceDownload6;
  identifier?: Identifier8;
  kind?: Kind12;
  media_type?: MediaType8;
  url: Url6;
  vendor_metadata?: VendorMetadata8;
}
/**
 * A URL to a video.
 */
export interface VideoUrl1 {
  force_download?: ForceDownload7;
  identifier?: Identifier9;
  kind?: Kind13;
  media_type?: MediaType9;
  url: Url7;
  vendor_metadata?: VendorMetadata9;
}
/**
 * Binary content, e.g. an audio or image file.
 */
export interface BinaryContent1 {
  data: Data1;
  identifier?: Identifier10;
  kind?: Kind14;
  media_type: MediaType10;
  vendor_metadata?: VendorMetadata10;
}
/**
 * A reference to a file uploaded to a provider's file storage by ID.
 *
 * This allows referencing files that have been uploaded via provider-specific file APIs
 * rather than providing the file content directly.
 *
 * Supported by:
 *
 * - [`AnthropicModel`][pydantic_ai.models.anthropic.AnthropicModel]
 * - [`OpenAIChatModel`][pydantic_ai.models.openai.OpenAIChatModel]
 * - [`OpenAIResponsesModel`][pydantic_ai.models.openai.OpenAIResponsesModel]
 * - [`BedrockConverseModel`][pydantic_ai.models.bedrock.BedrockConverseModel]
 * - [`GoogleModel`][pydantic_ai.models.google.GoogleModel] (Gemini API: [Files API](https://ai.google.dev/gemini-api/docs/files) URIs, Google Cloud: GCS `gs://` URIs)
 * - [`XaiModel`][pydantic_ai.models.xai.XaiModel]
 */
export interface UploadedFile1 {
  file_id: FileId1;
  identifier?: Identifier11;
  kind?: Kind15;
  media_type?: MediaType11;
  provider_name: ProviderName13;
  vendor_metadata?: VendorMetadata11;
}
/**
 * A cache point marker for prompt caching.
 *
 * Can be inserted into UserPromptPart.content to mark cache boundaries.
 * Models that don't support caching will filter these out.
 *
 * Supported by:
 *
 * - Anthropic
 * - Amazon Bedrock (Converse API)
 * - OpenRouter (Anthropic and Gemini models)
 */
export interface CachePoint1 {
  kind?: Kind16;
  ttl?: Ttl1;
}
/**
 * 中断；run_id 为 None 表示当前在做的任何事。
 */
export interface SessionInterruptParams {
  run_id?: RunId3;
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
  summary: Summary;
  title: Title3;
}
/**
 * `session.created` 记录。
 */
export interface HeaderRecord {
  data: SessionHeader;
  kind: Kind17;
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
  id: Id16;
  interactive: Interactive2;
  model: Model2;
  v: V;
}
/**
 * `message` 记录：一条定稿的 ModelMessage。
 */
export interface MessageRecord {
  data: Data2;
  kind: Kind19;
  seq: Seq2;
}
/**
 * A request generated by Pydantic AI and sent to a model, e.g. a message from the Pydantic AI app to the model.
 */
export interface ModelRequest {
  conversation_id: ConversationId1;
  instructions: Instructions1;
  kind: Kind18;
  metadata: Metadata5;
  parts: Parts1;
  run_id: RunId4;
  timestamp: Timestamp9;
}
/**
 * A system prompt, generally written by the application developer.
 *
 * This gives the model context and guidance on how to respond.
 */
export interface SystemPromptPart {
  content: Content6;
  dynamic_ref: DynamicRef;
  part_kind: PartKind11;
  timestamp: Timestamp3;
}
/**
 * A user prompt, generally written by the end user.
 *
 * Content comes from the `user_prompt` parameter of [`Agent.run`][pydantic_ai.agent.AbstractAgent.run],
 * [`Agent.run_sync`][pydantic_ai.agent.AbstractAgent.run_sync], and [`Agent.run_stream`][pydantic_ai.agent.AbstractAgent.run_stream].
 */
export interface UserPromptPart {
  content: Content7;
  part_kind: PartKind12;
  timestamp: Timestamp4;
}
/**
 * Typed view of a [`ToolReturnPart`][pydantic_ai.messages.ToolReturnPart] for the local `search_tools` function return.
 *
 * Used on the local-fallback path (and as the synthetic-injection target on
 * non-native providers receiving cross-provider history). The native server-side
 * path uses
 * [`NativeToolSearchReturnPart`][pydantic_ai.messages.NativeToolSearchReturnPart]
 * instead.
 *
 * To detect a tool-search part regardless of execution path (native server-side
 * vs. local fallback), check `part.tool_kind == 'tool-search'` — this works
 * across both call/return and both server/local variants.
 *
 * Shadows `content` with a narrower
 * [`ToolSearchReturnContent`][pydantic_ai.messages.ToolSearchReturnContent]
 * `TypedDict`.
 */
export interface ToolSearchReturnPart {
  content: ToolSearchReturnContent;
  metadata: Metadata6;
  outcome: Outcome2;
  part_kind: PartKind13;
  timestamp: Timestamp5;
  tool_call_id: ToolCallId7;
  tool_kind: ToolKind7;
  tool_name: ToolName7;
}
export interface Metadata6 {
  [k: string]: unknown;
}
/**
 * Typed `ToolReturnPart` for the `load_capability` tool.
 */
export interface LoadCapabilityReturnPart {
  content: LoadCapabilityReturn;
  metadata: Metadata7;
  outcome: Outcome3;
  part_kind: PartKind14;
  timestamp: Timestamp6;
  tool_call_id: ToolCallId8;
  tool_kind: ToolKind8;
  tool_name: ToolName8;
}
/**
 * Typed return value for the `load_capability` tool.
 */
export interface LoadCapabilityReturn {
  instructions: Instructions2;
}
export interface Metadata7 {
  [k: string]: unknown;
}
/**
 * A tool return message, this encodes the result of running a tool.
 */
export interface ToolReturnPart {
  content: ToolReturnContent;
  metadata: Metadata8;
  outcome: Outcome4;
  part_kind: PartKind15;
  timestamp: Timestamp7;
  tool_call_id: ToolCallId9;
  tool_kind: ToolKind9;
  tool_name: ToolName9;
}
export interface Metadata8 {
  [k: string]: unknown;
}
/**
 * A message back to a model asking it to try again.
 *
 * This can be sent for a number of reasons:
 *
 * * Pydantic validation of tool arguments failed, here content is derived from a Pydantic
 *   [`ValidationError`][pydantic_core.ValidationError]
 * * a tool raised a [`ModelRetry`][pydantic_ai.exceptions.ModelRetry] exception
 * * no tool was found for the tool name
 * * the model returned plain text when a structured response was expected
 * * Pydantic validation of a structured response failed, here content is derived from a Pydantic
 *   [`ValidationError`][pydantic_core.ValidationError]
 * * an output validator raised a [`ModelRetry`][pydantic_ai.exceptions.ModelRetry] exception
 */
export interface RetryPromptPart {
  content: Content8;
  part_kind: PartKind16;
  timestamp: Timestamp8;
  tool_call_id: ToolCallId10;
  tool_name: ToolName10;
}
export interface ErrorDetails {
  ctx: Ctx;
  input: Input;
  loc: Loc;
  msg: Msg;
  type: Type;
  url: Url8;
}
export interface Ctx {
  [k: string]: unknown;
}
export interface Input {
  [k: string]: unknown;
}
/**
 * `run.started` 记录。
 */
export interface RunStartedRecord {
  data: RunStartedData;
  kind: Kind20;
  seq: Seq3;
}
/**
 * 一次运行开始。
 */
export interface RunStartedData {
  at: At;
  run_id: RunId5;
}
/**
 * `run.ended` 记录。
 */
export interface RunEndedRecord {
  data: RunEndedData;
  kind: Kind21;
  seq: Seq4;
}
/**
 * 一次运行结束；`usage` 只在 completed 时记录，`error_code`、`error_message` 只在 failed 时记录。
 *
 * `aborted_usage` 只在 cancelled 或 failed 时出现：流式中断、因此没有写出响应的那次请求中
 * provider 已报告的用量，不与 `ModelResponse` 记录重复计数。
 */
export interface RunEndedData {
  aborted_usage: RequestUsage | null;
  at: At1;
  error_code: ErrorCode | null;
  error_message: ErrorMessage;
  run_id: RunId6;
  status: RunStatus;
  usage: RunUsage | null;
}
/**
 * `compaction` 记录：一个 compaction checkpoint 的全部字段。
 */
export interface CompactionRecord {
  data: Checkpoint;
  kind: Kind22;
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
  summary: Summary1;
  tokens_before: TokensBefore;
  usage: RunUsage;
}
/**
 * `prune` 记录：一次裁剪水位前移。
 */
export interface PruneRecord {
  data: PruneData;
  kind: Kind23;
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
  kind: Kind24;
  seq: Seq7;
}
/**
 * 会话参数更新：写入时刻的全部可变参数（全量快照），之后的 resume 取最后一条。
 */
export interface SessionUpdatedData {
  at: At2;
  model: Model3;
  model_settings: SessionModelSettings1;
  title: Title4;
}
/**
 * 会话层对请求设置的覆盖；字段名与 Pydantic AI ModelSettings 的键相同。`None` 表示使用档案与定义的值。
 */
export interface SessionModelSettings1 {
  thinking: Thinking;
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
  model?: Model4;
  model_settings?: SessionModelSettings2 | null;
  session_id: SessionId10;
  title?: Title5;
}
/**
 * 会话层对请求设置的覆盖；字段名与 Pydantic AI ModelSettings 的键相同。`None` 表示使用档案与定义的值。
 */
export interface SessionModelSettings2 {
  thinking?: Thinking1;
}
/**
 * 在会话的执行环境中运行一条用户命令。
 */
export interface ShellRunParams {
  command: Command;
  session_id: SessionId11;
  timeout?: Timeout;
}
/**
 * 一条用户 shell 命令的结果；`text` 是交给模型的全文。
 */
export interface ShellResult {
  delivery: Delivery;
  exit_code: ExitCode;
  id: Id17;
  text: Text;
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
  message: Message2;
  path: Path;
}
/**
 * 一个有效的 skill；只含 frontmatter 信息，正文由 skill 工具按需读取。
 */
export interface Skill {
  description: Description2;
  level: SkillLevel;
  model_invocable: ModelInvocable;
  name: Name2;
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
  type: Type1;
}
/**
 * 模型流式响应的一个原生事件。
 */
export interface ModelStreamed {
  event: Event;
  run_id: RunId7;
  type: Type2;
}
/**
 * An event indicating that a new part has started.
 *
 * If multiple `PartStartEvent`s are received with the same index,
 * the new one should fully replace the old one.
 */
export interface PartStartEvent {
  event_kind: EventKind;
  index: Index;
  part: Part;
  previous_part_kind: PreviousPartKind;
}
/**
 * An event indicating a delta update for an existing part.
 */
export interface PartDeltaEvent {
  delta: Delta;
  event_kind: EventKind1;
  index: Index1;
}
/**
 * A partial update (delta) for a `TextPart` to append new text content.
 */
export interface TextPartDelta {
  content_delta: ContentDelta;
  part_delta_kind: PartDeltaKind;
  provider_details: ProviderDetails12;
  provider_name: ProviderName14;
}
/**
 * A partial update (delta) for a `ThinkingPart` to append new thinking content.
 */
export interface ThinkingPartDelta {
  content_delta: ContentDelta1;
  part_delta_kind: PartDeltaKind1;
  provider_details: ProviderDetails13;
  provider_name: ProviderName15;
  signature_delta: SignatureDelta;
}
/**
 * A partial update (delta) for a `ToolCallPart` to modify tool name, arguments, or tool call ID.
 */
export interface ToolCallPartDelta {
  args_delta: ArgsDelta;
  part_delta_kind: PartDeltaKind2;
  provider_details: ProviderDetails14;
  provider_name: ProviderName16;
  tool_call_id: ToolCallId11;
  tool_name_delta: ToolNameDelta;
}
/**
 * An event indicating that a part is complete.
 */
export interface PartEndEvent {
  event_kind: EventKind2;
  index: Index2;
  next_part_kind: NextPartKind;
  part: Part1;
}
/**
 * An event indicating the response to the current model request matches the output schema and will produce a result.
 */
export interface FinalResultEvent {
  event_kind: EventKind3;
  tool_call_id: ToolCallId12;
  tool_name: ToolName11;
}
/**
 * 本次模型请求失败并将重试；Client 丢弃本次请求已显示的增量。
 */
export interface ModelRetried {
  attempt: Attempt;
  delay: Delay;
  error: ErrorInfo;
  run_id: RunId8;
  type: Type3;
}
/**
 * 一个工具调用开始执行。
 */
export interface ToolCallStarted {
  display: ToolDisplay;
  part: ToolCallPart;
  run_id: RunId9;
  type: Type4;
}
/**
 * 一个工具调用已有结果。
 */
export interface ToolCallFinished {
  part: Part2;
  run_id: RunId10;
  summary: Summary2;
  type: Type5;
}
/**
 * 较早的大工具结果在请求视图中被裁剪。
 */
export interface ToolOutputPruned {
  pruned: Pruned;
  run_id: RunId11;
  tokens_after: TokensAfter;
  tokens_before: TokensBefore1;
  type: Type6;
}
/**
 * 开始压缩上下文；手动压缩不属于运行，`run_id` 为 None。
 */
export interface CompactionBegan {
  run_id: RunId12;
  trigger: CompactionTrigger;
  type: Type7;
}
/**
 * 上下文已压缩。
 */
export interface CompactionSucceeded {
  run_id: RunId13;
  tokens_after: TokensAfter1;
  tokens_before: TokensBefore2;
  trigger: CompactionTrigger;
  type: Type8;
}
/**
 * 本次压缩失败；`disabled` 表示已停止自动压缩。
 */
export interface CompactionErrored {
  disabled: Disabled;
  error: ErrorInfo;
  run_id: RunId14;
  trigger: CompactionTrigger;
  type: Type9;
}
/**
 * 待交付输入变化后的全量列表。
 */
export interface QueueChanged {
  queue: Queue1;
  type: Type10;
}
/**
 * 会话状态变化。
 */
export interface StatusChanged {
  status: SessionStatus;
  type: Type11;
}
/**
 * 会话累计用量或上下文占用变化。
 */
export interface UsageChanged {
  type: Type12;
  usage: SessionUsage;
}
/**
 * 一个待应答请求开始等待。
 */
export interface RequestOpened {
  request: PendingRequest;
  type: Type13;
}
/**
 * 待应答请求结束；回答随之后的 tool.finished 与工具结果记录到达。
 */
export interface RequestResolved {
  outcome: Outcome5;
  request_id: RequestId1;
  type: Type14;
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
  type: Type15;
}
/**
 * `ello -p --output-format json` 的唯一一行输出。
 */
export interface PrintResult {
  error: ErrorInfo | null;
  result: Result;
  run_id: RunId15;
  session_id: SessionId15;
  status: Status;
  usage: RunUsage;
}
