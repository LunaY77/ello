import { create } from 'zustand';

const DISMISSED_REWIND_STORAGE_KEY = 'ello.dismissed_rewind_ids';
const MAX_DISMISSED_REWIND_ENTRIES = 200;

/** 从 `localStorage` 安全读取已由用户确认丢弃的回溯节点映射（容错无存储/坏 JSON）。 */
export function readPersistedDismissedRewindIds(): Record<
  string,
  string | undefined
> {
  if (typeof window === 'undefined') return {};
  try {
    const raw = window.localStorage.getItem(DISMISSED_REWIND_STORAGE_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {};
    }
    const entries = Object.entries(parsed as Record<string, unknown>).filter(
      (entry): entry is [string, string] =>
        typeof entry[0] === 'string' &&
        entry[0].length > 0 &&
        typeof entry[1] === 'string' &&
        entry[1].length > 0,
    );
    const bounded = entries.slice(-MAX_DISMISSED_REWIND_ENTRIES);
    return Object.fromEntries(bounded);
  } catch {
    return {};
  }
}

function writePersistedDismissedRewindIds(
  map: Record<string, string | undefined>,
): Record<string, string | undefined> {
  const entries = Object.entries(map).filter(
    (entry): entry is [string, string] =>
      typeof entry[1] === 'string' && entry[1].length > 0,
  );
  const bounded = entries.slice(-MAX_DISMISSED_REWIND_ENTRIES);
  const normalized: Record<string, string | undefined> =
    Object.fromEntries(bounded);
  if (typeof window !== 'undefined') {
    try {
      if (bounded.length === 0) {
        window.localStorage.removeItem(DISMISSED_REWIND_STORAGE_KEY);
      } else {
        window.localStorage.setItem(
          DISMISSED_REWIND_STORAGE_KEY,
          JSON.stringify(normalized),
        );
      }
    } catch {
      // 隐私模式或存储配额不足时优雅降级为内存态
    }
  }
  return normalized;
}

function clearPersistedDismissedRewindIds(): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.removeItem(DISMISSED_REWIND_STORAGE_KEY);
  } catch {
    // 忽略受限存储环境异常
  }
}

/** 过程降噪三档：显示全部 / 隐藏成功步骤 / 专注模式（待处理审批与报错永不隐藏）。 */
export type ProcessNoiseLevel = 'show_all' | 'hide_successful' | 'zen';

/** 服务端原子回退回执：UI 层仅持有 `rewindId`，绝不缓存或回传巨型 records 数组。 */
export interface RewindReceipt {
  rewindId: string;
  sessionId: string;
  discardedCount: number;
  diskChangesKept: boolean;
  rewoundAt: string;
  targetExcerpt: string;
}

/** 吸附在输入框上方的引用回复锚点（对应 `reply_to_node_id`）。 */
export interface ReplyQuote {
  nodeId: string;
  stepKey: string;
  seq: number;
  excerpt: string;
  fullText: string;
  authorLabel?: string;
}

/** 跨 Harness 移交策略。 */
export type HandoffStrategy =
  'latest_status' | 'recent_turns' | 'full_transcript';

/** 关联新会话的移交溯源信息。 */
export interface HandoffOrigin {
  sourceSessionId: string;
  sourceTitle: string;
  sourceBotId: string | null;
  targetBotId: string;
  targetHarness: string;
  strategy: HandoffStrategy;
  note?: string;
  handedOffAt: string;
}

/** `memory_tidy_runs.diff_summary_json` 对齐结构。 */
export interface MemoryTidyDiffAdd {
  uri: string;
  summary: string;
}

export interface MemoryTidyDiffUpdate {
  uri: string;
  before_rev: string;
  after_rev: string;
  summary: string;
}

export interface MemoryTidyDiffDelete {
  uri: string;
  summary: string;
}

export interface MemoryTidyDiffSkipped {
  uri: string;
  reason_code: string;
  detail?: string;
}

export interface MemoryTidyDiffSummary {
  adds: MemoryTidyDiffAdd[];
  updates: MemoryTidyDiffUpdate[];
  deletes: MemoryTidyDiffDelete[];
  skipped: MemoryTidyDiffSkipped[];
  memory_md_diff?: string;
}

export type MemoryTidyUndoScope = 'index_only' | 'full';

export interface MemoryTidyRun {
  id: string;
  botId: string;
  createdAt: string;
  sessionsScanned: number;
  durationMs: number;
  changesCount: number;
  status: 'completed' | 'running' | 'undone' | 'error';
  errorMessage?: string;
  undoneScope?: MemoryTidyUndoScope;
  skippedModifiedTopics?: string[];
  diffSummary: MemoryTidyDiffSummary;
}

/** 中断 / 模型不可用 / 未登录恢复条的状态覆盖（供实时回放、测试与 Storybook 使用）。 */
export interface ResumeBannerOverride {
  kind: 'interrupted' | 'model_unavailable' | 'auth_required';
  reason?: string;
  unavailableModel?: string;
  currentHarness?: string;
  fallbackModels?: { model: string; harness: string }[];
  resolved?: boolean;
}

interface TranscriptState {
  noiseLevel: ProcessNoiseLevel;
  rewindReceipts: Record<string, RewindReceipt | undefined>;
  /** 会话级已由用户主动确认丢弃的回溯节点 ID，避免重进前重复弹出同一恢复条。 */
  dismissedRewindIds: Record<string, string | undefined>;
  replyQuotes: Record<string, ReplyQuote | undefined>;
  /** 按 sessionId + 发送顺序/文本记录用户附带 reply_to_node_id 的引用锚点，支持回跳。 */
  sentReplies: Record<string, Record<string, ReplyQuote>>;
  handoffOrigins: Record<string, HandoffOrigin | undefined>;
  resumeOverrides: Record<string, ResumeBannerOverride | undefined>;
  /** 会话级已恢复/忽略的中断 run 标记，避免同一中断 run 重复提示。 */
  dismissedResumeRuns: Record<string, string | undefined>;
  setNoiseLevel: (level: ProcessNoiseLevel) => void;
  setRewindReceipt: (sessionId: string, receipt: RewindReceipt | null) => void;
  dismissRewind: (sessionId: string, rewindId: string) => void;
  setReplyQuote: (sessionId: string, quote: ReplyQuote | null) => void;
  recordSentReply: (
    sessionId: string,
    messageText: string,
    quote: ReplyQuote,
  ) => void;
  setHandoffOrigin: (sessionId: string, origin: HandoffOrigin) => void;
  setResumeOverride: (
    sessionId: string,
    override: ResumeBannerOverride | null,
  ) => void;
  dismissResumeForRun: (sessionId: string, runKey: string) => void;
  reset: () => void;
}

const initialState = {
  noiseLevel: 'hide_successful' as ProcessNoiseLevel,
  rewindReceipts: {} as Record<string, RewindReceipt | undefined>,
  dismissedRewindIds: {} as Record<string, string | undefined>,
  replyQuotes: {} as Record<string, ReplyQuote | undefined>,
  sentReplies: {} as Record<string, Record<string, ReplyQuote>>,
  handoffOrigins: {} as Record<string, HandoffOrigin | undefined>,
  resumeOverrides: {} as Record<string, ResumeBannerOverride | undefined>,
  dismissedResumeRuns: {} as Record<string, string | undefined>,
};

export const useTranscriptStore = create<TranscriptState>((set) => ({
  ...initialState,
  dismissedRewindIds: readPersistedDismissedRewindIds(),

  setNoiseLevel: (noiseLevel) => {
    set({ noiseLevel });
  },

  setRewindReceipt: (sessionId, receipt) => {
    set((state) => {
      if (!receipt) {
        return {
          rewindReceipts: {
            ...state.rewindReceipts,
            [sessionId]: undefined,
          },
        };
      }
      const nextDismissed: Record<string, string | undefined> = {};
      for (const [k, v] of Object.entries(state.dismissedRewindIds)) {
        if (k !== sessionId && v) nextDismissed[k] = v;
      }
      return {
        rewindReceipts: {
          ...state.rewindReceipts,
          [sessionId]: receipt,
        },
        dismissedRewindIds: writePersistedDismissedRewindIds(nextDismissed),
      };
    });
  },

  dismissRewind: (sessionId, rewindId) => {
    set((state) => {
      // 删除旧键后重插到末尾，确保超过上限时优先淘汰最久未用的记录
      const nextDismissed: Record<string, string | undefined> = {};
      for (const [k, v] of Object.entries(state.dismissedRewindIds)) {
        if (k !== sessionId && v) nextDismissed[k] = v;
      }
      nextDismissed[sessionId] = rewindId;
      return {
        rewindReceipts: {
          ...state.rewindReceipts,
          [sessionId]: undefined,
        },
        dismissedRewindIds: writePersistedDismissedRewindIds(nextDismissed),
      };
    });
  },

  setReplyQuote: (sessionId, quote) => {
    set((state) => ({
      replyQuotes: {
        ...state.replyQuotes,
        [sessionId]: quote ?? undefined,
      },
    }));
  },

  recordSentReply: (sessionId, messageText, quote) => {
    const key = messageText.trim();
    if (!key) return;
    set((state) => ({
      sentReplies: {
        ...state.sentReplies,
        [sessionId]: {
          ...(state.sentReplies[sessionId] ?? {}),
          [key]: quote,
        },
      },
    }));
  },

  setHandoffOrigin: (sessionId, origin) => {
    set((state) => ({
      handoffOrigins: {
        ...state.handoffOrigins,
        [sessionId]: origin,
      },
    }));
  },

  setResumeOverride: (sessionId, override) => {
    set((state) => ({
      resumeOverrides: {
        ...state.resumeOverrides,
        [sessionId]: override ?? undefined,
      },
    }));
  },

  dismissResumeForRun: (sessionId, runKey) => {
    set((state) => ({
      dismissedResumeRuns: {
        ...state.dismissedResumeRuns,
        [sessionId]: runKey,
      },
    }));
  },

  reset: () => {
    clearPersistedDismissedRewindIds();
    set({
      ...initialState,
      rewindReceipts: {},
      dismissedRewindIds: {},
      replyQuotes: {},
      sentReplies: {},
      handoffOrigins: {},
      resumeOverrides: {},
      dismissedResumeRuns: {},
    });
  },
}));

export function getTranscriptState(): TranscriptState {
  return useTranscriptStore.getState();
}

export interface AuthFailureBannerMatch {
  runKey: string;
  reason: string | null;
}

/**
 * 判断当前会话的最新一轮 Run 是否因 `harness.auth_required` 失败：
 * - 优先采信最新落盘的 `lastEndedStep`；
 * - 历史 `runErrors` 中的流式认证报错仅在尚无 `lastEndedStep` 或 `runId` 精确匹配最新失败 Run 时生效，
 *   防止后续新 Run 正常完成后仍误弹旧的未登录拦截横幅。
 */
export function resolveAuthRequiredFailure(
  lastEndedStep: {
    status: string;
    errorCode?: string | null;
    errorMessage?: string | null;
    runId?: string | null;
  } | null,
  runErrors: readonly {
    runId: string;
    code: string | null;
    message: string;
  }[],
): AuthFailureBannerMatch | null {
  if (
    lastEndedStep?.status === 'failed' &&
    lastEndedStep.errorCode === 'harness.auth_required'
  ) {
    return {
      runKey: lastEndedStep.runId ?? 'auth_required',
      reason: lastEndedStep.errorMessage ?? null,
    };
  }
  const latestAuthStreamError = [...runErrors]
    .reverse()
    .find((err) => err.code === 'harness.auth_required');
  if (!latestAuthStreamError) return null;
  const belongsToLatestRun =
    lastEndedStep === null ||
    (lastEndedStep.status === 'failed' &&
      lastEndedStep.runId === latestAuthStreamError.runId);
  if (!belongsToLatestRun) return null;
  return {
    runKey: latestAuthStreamError.runId || 'auth_required',
    reason: latestAuthStreamError.message || null,
  };
}

const AWAITING_COMMAND_ARG_KEYS = [
  'command',
  'cmd',
  'script',
  'file_path',
  'path',
  'url',
  'query',
  'task',
  'text',
] as const;

const TRUNCATED_JSON_OBJECT_RE = /^\{\s*"/;

function decodePartialJsonStringValue(raw: string): string {
  return raw
    .replace(/\\$/g, '')
    .replace(/\\(["\\/bfnrt])/g, (_match, ch: string) => {
      switch (ch) {
        case '"':
          return '"';
        case '\\':
          return '\\';
        case '/':
          return '/';
        case 'b':
          return '\b';
        case 'f':
          return '\f';
        case 'n':
          return ' ';
        case 'r':
          return ' ';
        case 't':
          return ' ';
        default:
          return ch;
      }
    })
    .replace(/\s+/g, ' ')
    .trim();
}

function extractTruncatedJsonCommandArg(raw: string): string | null {
  for (const key of AWAITING_COMMAND_ARG_KEYS) {
    const match = new RegExp(`"${key}"\\s*:\\s*"((?:[^"\\\\]|\\\\.)*)`).exec(
      raw,
    );
    if (match?.[1] !== undefined) {
      const decoded = decodePartialJsonStringValue(match[1]);
      if (decoded) return decoded;
    }
  }
  return null;
}

/**
 * 提取挂起审批工具的单行干净摘要：
 * - 当 `args` 为完整 JSON 对象字符串时先 `JSON.parse` 还原转义字符，再按优先键提取真实命令/路径；
 * - 当 `args` 为流式未闭合截断的 JSON 对象串（以 `{"` 开头且 `JSON.parse` 失败）时，轻量提取优先键字符串前缀或回退工具名，绝不裸露 `{"command":`；
 * - 普通非 JSON 文本（含 `{ cmd1; cmd2; }` 复合 shell 命令）安全压缩空白后原样保留。
 */
export function formatAwaitingCommandSummary(
  tool: string,
  args: unknown,
): string {
  let obj: Record<string, unknown> | null = null;
  if (typeof args === 'string') {
    const trimmed = args.trim();
    if (trimmed.startsWith('{')) {
      try {
        const parsed: unknown = JSON.parse(trimmed);
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
          obj = parsed as Record<string, unknown>;
        }
      } catch {
        if (TRUNCATED_JSON_OBJECT_RE.test(trimmed)) {
          return extractTruncatedJsonCommandArg(trimmed) ?? tool;
        }
      }
    }
    if (!obj) {
      const cleaned = trimmed.replace(/\s+/g, ' ');
      if (cleaned) return cleaned;
    }
  } else if (args && typeof args === 'object' && !Array.isArray(args)) {
    obj = args as Record<string, unknown>;
  }
  if (obj) {
    for (const key of AWAITING_COMMAND_ARG_KEYS) {
      const value = obj[key];
      if (typeof value === 'string' && value.trim()) {
        return value.replace(/\s+/g, ' ').trim();
      }
    }
  }
  return tool;
}
