import { create } from 'zustand';

import { translate, type Locale } from '@/lib/i18n';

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

/** 跨 Harness 移交策略（对齐 D3 & RFC §2.4）。 */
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

/** `memory_tidy_runs.diff_summary_json` 对齐结构（RFC §3.3 & §6.4 #6）。 */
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
  replyQuotes: Record<string, ReplyQuote | undefined>;
  /** 按 sessionId + 发送顺序/文本记录用户附带 reply_to_node_id 的引用锚点，支持回跳。 */
  sentReplies: Record<string, Record<string, ReplyQuote>>;
  handoffOrigins: Record<string, HandoffOrigin | undefined>;
  memoryTidyByBot: Record<string, MemoryTidyRun | undefined>;
  resumeOverrides: Record<string, ResumeBannerOverride | undefined>;
  /** 会话级已恢复/忽略的中断 run 标记，避免同一中断 run 重复提示。 */
  dismissedResumeRuns: Record<string, string | undefined>;
  setNoiseLevel: (level: ProcessNoiseLevel) => void;
  setRewindReceipt: (sessionId: string, receipt: RewindReceipt | null) => void;
  setReplyQuote: (sessionId: string, quote: ReplyQuote | null) => void;
  recordSentReply: (
    sessionId: string,
    messageText: string,
    quote: ReplyQuote,
  ) => void;
  setHandoffOrigin: (sessionId: string, origin: HandoffOrigin) => void;
  setMemoryTidyRun: (botId: string, run: MemoryTidyRun) => void;
  undoMemoryTidy: (
    botId: string,
    tidyId: string,
    scope: MemoryTidyUndoScope,
    locale?: Locale,
  ) => Promise<{ skippedModifiedTopics: string[] }>;
  setResumeOverride: (
    sessionId: string,
    override: ResumeBannerOverride | null,
  ) => void;
  dismissResumeForRun: (sessionId: string, runKey: string) => void;
  reset: () => void;
}

/** 为开启记忆整理的 Bot Home Chat 提供可审计的默认夜间整理记录（模拟后端接入前的真实契约）。 */
export function defaultMemoryTidyForBot(
  botId: string,
  locale: Locale = 'zh-CN',
): MemoryTidyRun {
  const isEn = locale === 'en';
  const baseDiff = isEn
    ? [
        '@@ -3,5 +3,7 @@',
        ' - [owner-role](memory/owner-role.md): Backend engineer working primarily in Python and Go',
        '-- [legacy-auth](memory/legacy-auth.md): Legacy session authentication convention',
        '+- [commit-prefix](memory/commit-prefix.md): Use Conventional Commits without Co-Authored-By trailers',
        '+- [sqlite-wal-uow](memory/sqlite-wal-uow.md): Always use BEGIN IMMEDIATE for write transactions to avoid SQLITE_BUSY',
      ].join('\n')
    : [
        '@@ -3,5 +3,7 @@',
        ' - [owner-role](memory/owner-role.md): 后端工程师，主要写 Python 和 Go',
        '-- [legacy-auth](memory/legacy-auth.md): 旧版会话鉴权约定',
        '+- [commit-prefix](memory/commit-prefix.md): 提交信息用中文，使用 Conventional Commits 且不加署名行',
        '+- [sqlite-wal-uow](memory/sqlite-wal-uow.md): 写事务统一使用 BEGIN IMMEDIATE，避免 SQLITE_BUSY',
      ].join('\n');

  return {
    id: `tidy_${botId}_20261201`,
    botId,
    createdAt: '2026-12-01T02:15:00.000Z',
    sessionsScanned: 9,
    durationMs: 3840,
    changesCount: 3,
    status: 'completed',
    diffSummary: {
      adds: [
        {
          uri: `ello://bots/${botId}/memory/sqlite-wal-uow`,
          summary: isEn
            ? 'Recorded SQLite WAL write rule: always use BEGIN IMMEDIATE and keep write transactions under 10ms.'
            : '记录了 SQLite WAL 写入规范：统一使用 BEGIN IMMEDIATE 并控制短事务 < 10ms。',
        },
      ],
      updates: [
        {
          uri: `ello://bots/${botId}/memory/commit-prefix`,
          before_rev: 'sha256:9a41c0',
          after_rev: 'sha256:e71b2f',
          summary: isEn
            ? 'Updated Conventional Commits prefix guideline and no-Co-Authored-By rule.'
            : '补充了 Conventional Commits 前缀与禁止 Co-Authored-By 约定。',
        },
      ],
      deletes: [
        {
          uri: `ello://bots/${botId}/memory/legacy-auth`,
          summary: isEn
            ? 'Archived expired legacy token authentication draft entry.'
            : '归档已过期的旧版 Token 鉴权草稿条目。',
        },
      ],
      skipped: [
        {
          uri: `ello://bots/${botId}/memory/no-mock-db`,
          reason_code: 'manual_maintenance',
          detail: 'frontmatter maintenance: manual',
        },
      ],
      memory_md_diff: baseDiff,
    },
  };
}

const initialState = {
  noiseLevel: 'show_all' as ProcessNoiseLevel,
  rewindReceipts: {} as Record<string, RewindReceipt | undefined>,
  replyQuotes: {} as Record<string, ReplyQuote | undefined>,
  sentReplies: {} as Record<string, Record<string, ReplyQuote>>,
  handoffOrigins: {} as Record<string, HandoffOrigin | undefined>,
  memoryTidyByBot: {} as Record<string, MemoryTidyRun | undefined>,
  resumeOverrides: {} as Record<string, ResumeBannerOverride | undefined>,
  dismissedResumeRuns: {} as Record<string, string | undefined>,
};

export const useTranscriptStore = create<TranscriptState>((set, get) => ({
  ...initialState,

  setNoiseLevel: (noiseLevel) => {
    set({ noiseLevel });
  },

  setRewindReceipt: (sessionId, receipt) => {
    set((state) => ({
      rewindReceipts: {
        ...state.rewindReceipts,
        [sessionId]: receipt ?? undefined,
      },
    }));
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

  setMemoryTidyRun: (botId, run) => {
    set((state) => ({
      memoryTidyByBot: {
        ...state.memoryTidyByBot,
        [botId]: run,
      },
    }));
  },

  undoMemoryTidy: async (botId, tidyId, scope, locale = 'zh-CN') => {
    const current =
      get().memoryTidyByBot[botId] ?? defaultMemoryTidyForBot(botId, locale);
    if (current.id !== tidyId) {
      throw new Error(translate(locale, 'tidy.snapshotMissing'));
    }
    const skippedModifiedTopics =
      scope === 'full'
        ? current.diffSummary.skipped.map((item) => item.uri)
        : [];
    const updated: MemoryTidyRun = {
      ...current,
      status: 'undone',
      undoneScope: scope,
      skippedModifiedTopics,
    };
    set((state) => ({
      memoryTidyByBot: {
        ...state.memoryTidyByBot,
        [botId]: updated,
      },
    }));
    return Promise.resolve({ skippedModifiedTopics });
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
    set({
      ...initialState,
      rewindReceipts: {},
      replyQuotes: {},
      sentReplies: {},
      handoffOrigins: {},
      memoryTidyByBot: {},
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
 * 判断当前会话的最新一轮 Run 是否因 `HARNESS_AUTH_REQUIRED` 失败：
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
    lastEndedStep.errorCode === 'HARNESS_AUTH_REQUIRED'
  ) {
    return {
      runKey: lastEndedStep.runId ?? 'auth_required',
      reason: lastEndedStep.errorMessage ?? null,
    };
  }
  const latestAuthStreamError = [...runErrors]
    .reverse()
    .find((err) => err.code === 'HARNESS_AUTH_REQUIRED');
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
