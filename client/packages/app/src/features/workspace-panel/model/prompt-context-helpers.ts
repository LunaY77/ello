import type { PromptPreviewResponse } from '../api/prompt-preview-api';

import type { HarnessInfo, SessionContextStats } from '@/lib/api';
import { DEFAULT_CONTEXT_MAX_TOKENS } from '@/lib/composer';

/** 4px 单色灰阶条在低占比（<28%）时的最小可视映射宽度（%）。 */
export const MONOCHROME_BAR_LOW_USAGE_FLOOR_PCT = 28;

/** 顶部总览单色比例条的各段百分比宽度（0–100）。 */
export interface MonochromeBarSegments {
  promptPct: number;
  toolsPct: number;
  messagesPct: number;
  freePct: number;
}

/** 顶部上下文总览的诚实聚合结果（绝不编造无依据的细分字段）。 */
export interface PromptContextOverview {
  totalUsed: number;
  maxTokens: number;
  usedPct: number;
  promptTokens: number;
  /** 仅当后端提供真实 `breakdown.system_tools` 时非 null，避免捏造虚假工具 Token。 */
  toolsTokens: number | null;
  messagesTokens: number;
  freeTokens: number;
  hasBreakdown: boolean;
  segments: MonochromeBarSegments;
}

/** 展开态原文单行微弱语义高亮结构（零 `dangerouslySetInnerHTML`）。 */
export interface PromptLineToken {
  kind: 'heading' | 'key-value' | 'plain';
  prefix?: string;
  text: string;
}

function clampNonNegInt(value: number | undefined | null): number {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return 0;
  }
  return Math.max(0, Math.round(value));
}

function positiveFiniteInt(value: number | undefined | null): number | null {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return null;
  }
  const rounded = Math.round(value);
  return rounded > 0 ? rounded : null;
}

/**
 * 解析有效的上下文窗口上限（正整数），与 `session-meta.ts` 共享同一口径：
 * 1. 优先取当前模型在 Harness 目录中的真实 `context_window`（`> 0`），避免会话侧陈旧默认值导致不同入口口径冲突；
 * 2. 若模型目录尚未就绪或未提供正数上限，回退至会话统计中的正数 `sessionWindow`（`> 0`）；
 * 3. 若均未提供，兜底回退至 `DEFAULT_CONTEXT_MAX_TOKENS`，绝不被钳成 `1`。
 */
export function resolveEffectiveContextWindow(input: {
  sessionWindow?: number | null;
  modelContextWindow?: number | null;
}): number {
  return (
    positiveFiniteInt(input.modelContextWindow) ??
    positiveFiniteInt(input.sessionWindow) ??
    DEFAULT_CONTEXT_MAX_TOKENS
  );
}

/**
 * 从 Harness 探测目录中解析当前会话或 Bot 默认模型的真实 `context_window`（正整数）。
 * - 若显式指定了 `harnessId`，仅在该 Harness 目录内按 `sessionModel` -> `botDefaultModel` -> 该 Harness 首个模型匹配；
 *   若目标 Harness 暂未出现在目录中，直接返回 `null`（绝不跨 Harness 扫描错配其他引擎的同名或默认模型）；
 * - 仅当未指定 `harnessId` 时，才允许按显式模型 ID 跨 Harness 精确匹配；
 * - 未命中或非正数时返回 `null`。
 */
export function resolveModelContextWindow(input: {
  harnesses: readonly HarnessInfo[];
  harnessId?: string | null;
  sessionModel?: string | null;
  botDefaultModel?: string | null;
}): number | null {
  const { harnesses, harnessId, sessionModel, botDefaultModel } = input;
  const normalizedHarnessId = harnessId?.trim() || null;
  const trimmedSessionModel = sessionModel?.trim() || null;
  const trimmedBotModel = botDefaultModel?.trim() || null;

  if (normalizedHarnessId !== null) {
    const harnessInfo = harnesses.find(
      (item) => item.harness_id === normalizedHarnessId,
    );
    if (!harnessInfo) {
      return null;
    }
    const matched =
      (trimmedSessionModel
        ? harnessInfo.models.find((m) => m.model_id === trimmedSessionModel)
        : undefined) ??
      (trimmedBotModel
        ? harnessInfo.models.find((m) => m.model_id === trimmedBotModel)
        : undefined) ??
      harnessInfo.models[0];
    return positiveFiniteInt(matched?.context_window);
  }

  for (const candidateModel of [trimmedSessionModel, trimmedBotModel]) {
    if (!candidateModel) continue;
    for (const item of harnesses) {
      const matched = item.models.find((m) => m.model_id === candidateModel);
      const win = positiveFiniteInt(matched?.context_window);
      if (win !== null) return win;
    }
  }

  return null;
}

/**
 * 顶部总览与层级行紧凑 Token 格式化（严格对齐方案 A2：`18.4K` / `1M` / `620` / `981.6K` / `0`）。
 */
export function formatOverviewTokens(tokens: number): string {
  const safe = clampNonNegInt(tokens);
  if (safe >= 1_000_000) {
    const millions = safe / 1_000_000;
    return `${Number.isInteger(millions) ? String(millions) : millions.toFixed(1)}M`;
  }
  if (safe >= 1_000) {
    return `${(safe / 1_000).toFixed(1)}K`;
  }
  return String(safe);
}

/** 格式化总览占比文本（如 `1.8%`、`0.0%`、`<0.1%`）。 */
export function formatOverviewPct(pct: number): string {
  const safe = Math.max(0, Number.isFinite(pct) ? pct : 0);
  if (safe > 0 && safe < 0.05) return '<0.1%';
  return `${safe.toFixed(1)}%`;
}

function rawEstimateTokens(text: string): number {
  if (!text.trim()) return 0;
  const cjkCount = (text.match(/[\u4e00-\u9fff]/g) ?? []).length;
  const otherCount = text.length - cjkCount;
  return Math.max(10, Math.round(cjkCount * 1.45 + otherCount * 0.28));
}

/**
 * 实时估算原地编辑中的 Token 数：
 * - 内容为空白返回 `0`；
 * - 未改动基线原文时严格返回服务端返回的基线 `tokens`；
 * - 修改后基于相对字符差值平滑调整，避免进入编辑态瞬间数字跳变。
 */
export function estimatePromptTokens(
  text: string,
  baseline?: { text: string; tokens: number },
): number {
  if (!text.trim()) return 0;
  const raw = rawEstimateTokens(text);
  if (baseline && baseline.tokens > 0) {
    if (text === baseline.text) return baseline.tokens;
    const baseRaw = rawEstimateTokens(baseline.text);
    if (baseRaw > 0) {
      return Math.max(1, baseline.tokens + (raw - baseRaw));
    }
  }
  return raw;
}

/**
 * 计算 4px 单色灰阶比例条三段已用 + 剩余的视觉宽度百分比：
 * - 当总占比 `0%` 时：全部已用为 `0%`，剩余 `100%`；
 * - 当 `0% < 总占比 < 28%` 时：已用各段按自身占比映射至 `28%` 视觉宽度（剩余 `72%`），避免低占比缩成 1px；
 * - 当总占比 `≥ 28%` 时：按真实占比线性渲染（上限 `100%`）。
 */
export function computeMonochromeBarSegments(input: {
  promptTokens: number;
  toolsTokens: number | null;
  messagesTokens: number;
  totalUsed: number;
  maxTokens: number;
}): MonochromeBarSegments {
  const safeMax = Math.max(1, clampNonNegInt(input.maxTokens));
  const safePrompt = clampNonNegInt(input.promptTokens);
  const safeTools =
    input.toolsTokens === null ? 0 : clampNonNegInt(input.toolsTokens);
  const safeMessages = clampNonNegInt(input.messagesTokens);
  const segSum = safePrompt + safeTools + safeMessages;
  const safeTotal = Math.max(clampNonNegInt(input.totalUsed), segSum);

  if (safeTotal <= 0 || segSum <= 0) {
    return { promptPct: 0, toolsPct: 0, messagesPct: 0, freePct: 100 };
  }

  const realUsedPct = Math.min(100, (safeTotal / safeMax) * 100);
  const visualUsedShare =
    realUsedPct < MONOCHROME_BAR_LOW_USAGE_FLOOR_PCT
      ? MONOCHROME_BAR_LOW_USAGE_FLOOR_PCT
      : realUsedPct;

  const promptPct =
    safePrompt > 0 ? (safePrompt / segSum) * visualUsedShare : 0;
  const toolsPct = safeTools > 0 ? (safeTools / segSum) * visualUsedShare : 0;
  const messagesPct =
    safeMessages > 0 ? (safeMessages / segSum) * visualUsedShare : 0;
  const freePct = Math.max(0, 100 - visualUsedShare);

  return {
    promptPct,
    toolsPct,
    messagesPct,
    freePct,
  };
}

/**
 * 聚合顶部「上下文占用」总览指标：
 * - Bot 无会话预览态：`对话历史 = 0`，`toolsTokens = null`，仅诚实展示提示词实测值与剩余空间；
 * - Session 有真实 `breakdown` 时：合并 `system_prompt + skills + memory_files` 为提示词，`system_tools` 为工具定义，`messages` 为对话历史，`free_space` 为剩余；
 * - Session 无 `breakdown` 时：诚实展示 `promptPreview.total_prompt_tokens` 与真实会话总 Token 差值，绝不伪造工具定义数值；
 * - 流式运行期（`running === true`）：优先沿用 `prev_tokens` 或上一非零快照，绝不闪回归零。
 */
export function computePromptContextOverview(input: {
  mode: 'session' | 'bot';
  sessionContext?: SessionContextStats | null;
  promptPreview?: PromptPreviewResponse | null;
  /** 当前会话或 Bot 默认模型在 Harness 目录中的真实 `context_window`（`sessionContext.window <= 0` 或缺失时作为首选回退）。 */
  modelContextWindow?: number | null;
  running: boolean;
  lastNonZeroSnapshot?: PromptContextOverview | null;
}): PromptContextOverview {
  const {
    mode,
    sessionContext,
    promptPreview,
    modelContextWindow,
    running,
    lastNonZeroSnapshot,
  } = input;

  const maxTokens = resolveEffectiveContextWindow({
    sessionWindow: sessionContext?.window,
    modelContextWindow,
  });
  const sessionWin = positiveFiniteInt(sessionContext?.window);
  const catalogWin = positiveFiniteInt(modelContextWindow);
  const windowOverriddenByCatalog =
    catalogWin !== null && (sessionWin === null || sessionWin !== maxTokens);
  const previewPromptTokens = clampNonNegInt(
    promptPreview?.total_prompt_tokens,
  );

  if (mode === 'bot') {
    const totalUsed = previewPromptTokens;
    const freeTokens = Math.max(0, maxTokens - totalUsed);
    const usedPct = Math.min(100, (totalUsed / maxTokens) * 100);
    return {
      totalUsed,
      maxTokens,
      usedPct,
      promptTokens: previewPromptTokens,
      toolsTokens: null,
      messagesTokens: 0,
      freeTokens,
      hasBreakdown: false,
      segments: computeMonochromeBarSegments({
        promptTokens: previewPromptTokens,
        toolsTokens: null,
        messagesTokens: 0,
        totalUsed,
        maxTokens,
      }),
    };
  }

  const rawTokens = clampNonNegInt(sessionContext?.tokens);
  const rawPrev = clampNonNegInt(sessionContext?.prev_tokens);
  const bd = sessionContext?.breakdown;

  // 流式运行期沿用非零快照，绝不闪回 0
  if (running) {
    const runningTotal =
      rawPrev > 0
        ? rawPrev
        : rawTokens > 0
          ? rawTokens
          : (lastNonZeroSnapshot?.totalUsed ?? 0);
    if (
      runningTotal === 0 &&
      lastNonZeroSnapshot &&
      lastNonZeroSnapshot.totalUsed > 0
    ) {
      return lastNonZeroSnapshot;
    }
    if (
      !bd &&
      lastNonZeroSnapshot &&
      lastNonZeroSnapshot.totalUsed > 0 &&
      rawPrev === 0 &&
      rawTokens === 0
    ) {
      return lastNonZeroSnapshot;
    }
    if (bd) {
      const bdPrompt =
        clampNonNegInt(bd.system_prompt) +
        clampNonNegInt(bd.skills) +
        clampNonNegInt(bd.memory_files);
      const promptTokens =
        previewPromptTokens > 0 && bdPrompt === 0
          ? previewPromptTokens
          : bdPrompt;
      const toolsTokens = clampNonNegInt(bd.system_tools);
      const messagesTokens = clampNonNegInt(bd.messages);
      const totalUsed = Math.max(
        runningTotal,
        promptTokens + toolsTokens + messagesTokens,
      );
      const freeTokens = windowOverriddenByCatalog
        ? Math.max(0, maxTokens - totalUsed)
        : clampNonNegInt(bd.free_space);
      const usedPct = Math.min(100, (totalUsed / maxTokens) * 100);
      return {
        totalUsed,
        maxTokens,
        usedPct,
        promptTokens,
        toolsTokens,
        messagesTokens,
        freeTokens,
        hasBreakdown: true,
        segments: computeMonochromeBarSegments({
          promptTokens,
          toolsTokens,
          messagesTokens,
          totalUsed,
          maxTokens,
        }),
      };
    }
    if (lastNonZeroSnapshot && lastNonZeroSnapshot.hasBreakdown) {
      return {
        ...lastNonZeroSnapshot,
        totalUsed: runningTotal || lastNonZeroSnapshot.totalUsed,
      };
    }
    const totalUsed = Math.max(runningTotal, previewPromptTokens);
    const messagesTokens = Math.max(0, totalUsed - previewPromptTokens);
    const freeTokens = Math.max(0, maxTokens - totalUsed);
    const usedPct = Math.min(100, (totalUsed / maxTokens) * 100);
    return {
      totalUsed,
      maxTokens,
      usedPct,
      promptTokens: previewPromptTokens,
      toolsTokens: null,
      messagesTokens,
      freeTokens,
      hasBreakdown: false,
      segments: computeMonochromeBarSegments({
        promptTokens: previewPromptTokens,
        toolsTokens: null,
        messagesTokens,
        totalUsed,
        maxTokens,
      }),
    };
  }

  if (bd) {
    const bdPrompt =
      clampNonNegInt(bd.system_prompt) +
      clampNonNegInt(bd.skills) +
      clampNonNegInt(bd.memory_files);
    const promptTokens =
      previewPromptTokens > 0 && bdPrompt === 0
        ? previewPromptTokens
        : bdPrompt;
    const toolsTokens = clampNonNegInt(bd.system_tools);
    const messagesTokens = clampNonNegInt(bd.messages);
    const breakdownSum = promptTokens + toolsTokens + messagesTokens;
    const totalUsed = rawTokens > 0 ? rawTokens : breakdownSum;
    const freeTokens = windowOverriddenByCatalog
      ? Math.max(0, maxTokens - totalUsed)
      : clampNonNegInt(bd.free_space);
    const usedPct = Math.min(100, (totalUsed / maxTokens) * 100);
    return {
      totalUsed,
      maxTokens,
      usedPct,
      promptTokens,
      toolsTokens,
      messagesTokens,
      freeTokens,
      hasBreakdown: true,
      segments: computeMonochromeBarSegments({
        promptTokens,
        toolsTokens,
        messagesTokens,
        totalUsed,
        maxTokens,
      }),
    };
  }

  // 无 breakdown 时诚实呈现已知总 Token 与提示词实测值，绝不编造工具定义数值
  const totalUsed = rawTokens > 0 ? rawTokens : previewPromptTokens;
  const messagesTokens = Math.max(0, totalUsed - previewPromptTokens);
  const freeTokens = Math.max(0, maxTokens - totalUsed);
  const usedPct = Math.min(100, (totalUsed / maxTokens) * 100);
  return {
    totalUsed,
    maxTokens,
    usedPct,
    promptTokens: previewPromptTokens,
    toolsTokens: null,
    messagesTokens,
    freeTokens,
    hasBreakdown: false,
    segments: computeMonochromeBarSegments({
      promptTokens: previewPromptTokens,
      toolsTokens: null,
      messagesTokens,
      totalUsed,
      maxTokens,
    }),
  };
}

/**
 * 中文 IME 组字态键盘守卫：防止在拼音选词或候选确认时误触发 `Esc` / `⌘S`。
 */
export function isImeComposingEvent(event: {
  key?: string;
  isComposing?: boolean;
  keyCode?: number;
  nativeEvent?: { isComposing?: boolean; keyCode?: number };
}): boolean {
  return (
    event.nativeEvent?.isComposing === true ||
    event.isComposing === true ||
    event.key === 'Process' ||
    event.nativeEvent?.keyCode === 229 ||
    event.keyCode === 229
  );
}

/** 将提示词原文按行解析为微弱结构化高亮令牌（标题与 `- Key:` 键名）。 */
export function parsePromptLines(content: string): PromptLineToken[] {
  return content.split('\n').map((line) => {
    if (/^#{1,3}\s/.test(line)) {
      return { kind: 'heading', text: line };
    }
    const kvMatch = /^(-\s[^:]+:)(.*)$/.exec(line);
    if (kvMatch?.[1] !== undefined) {
      return {
        kind: 'key-value',
        prefix: kvMatch[1],
        text: kvMatch[2] ?? '',
      };
    }
    return { kind: 'plain', text: line };
  });
}
