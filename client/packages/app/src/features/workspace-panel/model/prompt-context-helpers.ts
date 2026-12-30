import type { PromptPreviewResponse } from '../api/prompt-preview-api';

import type { HarnessInfo, SessionContextStats } from '@/lib/api';
import { DEFAULT_CONTEXT_MAX_TOKENS } from '@/lib/composer';

/** 顶部总览比例条的真实线性百分比宽度（0–100，绝不捏造最小底宽）。 */
export interface MonochromeBarSegments {
  promptPct: number;
  toolsPct: number;
  messagesPct: number;
  reservedOutputPct: number;
  freePct: number;
}

/** 顶部上下文总览的诚实聚合结果（严格拉平 Token 恒等式，绝不编造无依据的细分字段）。 */
export interface PromptContextOverview {
  totalUsed: number;
  maxTokens: number;
  usedPct: number;
  freePct: number;
  reservedOutputPct: number;
  /** 编译后系统提示词总 Token（冻结前缀 + 按需增量记忆，或实时分层总和）。 */
  promptTokens: number;
  /** 冻结的系统提示词前缀 Token（仅当 `promptFrozen` 为 true 时有效）。 */
  frozenPromptTokens: number;
  /** 当前会话系统提示词前缀是否已冻结。 */
  promptFrozen: boolean;
  /** 按需 FTS5 记忆增量层 Token 数。 */
  deltaMemoryTokens: number;
  /** 按需 FTS5 记忆增量层条数。 */
  deltaMemoryEntries: number;
  /** 仅当后端独立拆报正数 `breakdown.system_tools` 且未标记含于引擎底座时非 null；否则显示「含于引擎底座」。 */
  toolsTokens: number | null;
  /** 工具定义是否含于引擎底座（未独立拆报）。 */
  toolsIncludedInHarnessBase: boolean;
  /** 净对话历史 Token（`max(0, totalUsed - promptTokens - (toolsTokens ?? 0))`，杜绝重复计入）。 */
  messagesTokens: number;
  /** 输出预留缓冲区 Token（凑平总窗口容量：`totalUsed + freeTokens + reservedOutputTokens === maxTokens`）。 */
  reservedOutputTokens: number;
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
 * 计算单色比例条各段真实线性占比（0–100%）：
 * - 严格按 `tokens / maxTokens * 100` 真实比例绘制，零人工放水底宽；
 * - 极小非零占比（如 `0.2%`）在 UI 层通过 `min-w-[2px]` 保留锐利指示线，同时保持百分比与总账 100% 诚实。
 */
export function computeMonochromeBarSegments(input: {
  promptTokens: number;
  toolsTokens: number | null;
  messagesTokens: number;
  reservedOutputTokens?: number;
  totalUsed: number;
  maxTokens: number;
}): MonochromeBarSegments {
  const safeMax = Math.max(1, clampNonNegInt(input.maxTokens));
  const safePrompt = clampNonNegInt(input.promptTokens);
  const safeTools =
    input.toolsTokens === null ? 0 : clampNonNegInt(input.toolsTokens);
  const safeMessages = clampNonNegInt(input.messagesTokens);
  const safeReserved = clampNonNegInt(input.reservedOutputTokens);

  const promptPct = Math.min(100, (safePrompt / safeMax) * 100);
  const toolsPct = Math.min(
    Math.max(0, 100 - promptPct),
    (safeTools / safeMax) * 100,
  );
  const messagesPct = Math.min(
    Math.max(0, 100 - promptPct - toolsPct),
    (safeMessages / safeMax) * 100,
  );
  const usedPctSum = promptPct + toolsPct + messagesPct;
  const reservedOutputPct = Math.min(
    Math.max(0, 100 - usedPctSum),
    (safeReserved / safeMax) * 100,
  );
  const freePct = Math.max(0, 100 - usedPctSum - reservedOutputPct);

  return {
    promptPct,
    toolsPct,
    messagesPct,
    reservedOutputPct,
    freePct,
  };
}

/**
 * 聚合顶部「上下文占用」总览指标（严格遵守两条 Token 恒等式）：
 * 1. `promptTokens + (toolsTokens ?? 0) + messagesTokens === totalUsed`（消除提示词与对话历史重复计入）；
 * 2. `totalUsed + freeTokens + reservedOutputTokens === maxTokens`（超限时 `freeTokens = 0`）；
 * - 接入冻结前缀与按需 FTS5 增量记忆字段（`prompt_frozen`、`frozen_prompt_tokens`、`delta_memory_tokens`、`delta_memory_entries`）；
 * - 当 `tools_included_in_harness_base` 为 true 或引擎未独立拆报工具定义 Token 时，`toolsTokens = null`（界面显示「含于引擎底座」而非虚假的 `0`）；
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
  const bd = sessionContext?.breakdown;

  const promptFrozen = Boolean(promptPreview?.prompt_frozen);
  const frozenPromptTokens = clampNonNegInt(
    promptPreview?.frozen_prompt_tokens,
  );
  const deltaMemoryTokens = clampNonNegInt(promptPreview?.delta_memory_tokens);
  const deltaMemoryEntries = clampNonNegInt(
    promptPreview?.delta_memory_entries,
  );
  const previewPromptTokens = clampNonNegInt(
    promptPreview?.total_prompt_tokens,
  );
  const compiledPromptTokens =
    promptFrozen && frozenPromptTokens > 0
      ? frozenPromptTokens + deltaMemoryTokens
      : previewPromptTokens + deltaMemoryTokens;

  const rawReserved =
    clampNonNegInt(promptPreview?.reserved_output_tokens) ||
    clampNonNegInt(bd?.autocompact_buffer);
  const reservedOutputTokens = Math.min(maxTokens, rawReserved);

  const buildOverview = (params: {
    totalUsed: number;
    promptTokens: number;
    toolsTokens: number | null;
    toolsIncludedInHarnessBase: boolean;
    hasBreakdown: boolean;
  }): PromptContextOverview => {
    const safeTools =
      params.toolsTokens === null ? 0 : clampNonNegInt(params.toolsTokens);
    const safePrompt = clampNonNegInt(params.promptTokens);
    const totalUsed = Math.max(
      clampNonNegInt(params.totalUsed),
      safePrompt + safeTools,
    );
    const messagesTokens = Math.max(0, totalUsed - safePrompt - safeTools);
    const freeTokens = Math.max(
      0,
      maxTokens - totalUsed - reservedOutputTokens,
    );
    const usedPct = Math.min(100, (totalUsed / maxTokens) * 100);
    const reservedOutputPct = Math.min(
      Math.max(0, 100 - usedPct),
      (reservedOutputTokens / maxTokens) * 100,
    );
    const freePct = Math.max(0, 100 - usedPct - reservedOutputPct);

    return {
      totalUsed,
      maxTokens,
      usedPct,
      freePct,
      reservedOutputPct,
      promptTokens: safePrompt,
      frozenPromptTokens,
      promptFrozen,
      deltaMemoryTokens,
      deltaMemoryEntries,
      toolsTokens: params.toolsTokens,
      toolsIncludedInHarnessBase: params.toolsIncludedInHarnessBase,
      messagesTokens,
      reservedOutputTokens,
      freeTokens,
      hasBreakdown: params.hasBreakdown,
      segments: computeMonochromeBarSegments({
        promptTokens: safePrompt,
        toolsTokens: params.toolsTokens,
        messagesTokens,
        reservedOutputTokens,
        totalUsed,
        maxTokens,
      }),
    };
  };

  if (mode === 'bot') {
    return buildOverview({
      totalUsed: compiledPromptTokens,
      promptTokens: compiledPromptTokens,
      toolsTokens: null,
      toolsIncludedInHarnessBase:
        promptPreview?.tools_included_in_harness_base ?? true,
      hasBreakdown: false,
    });
  }

  const rawTokens = clampNonNegInt(sessionContext?.tokens);
  const rawPrev = clampNonNegInt(sessionContext?.prev_tokens);

  const bdTools = bd ? clampNonNegInt(bd.system_tools) : 0;
  const toolsIncludedInHarnessBase =
    promptPreview?.tools_included_in_harness_base === true || bdTools <= 0;
  const toolsTokens = toolsIncludedInHarnessBase ? null : bdTools;

  const bdPrompt = bd
    ? clampNonNegInt(bd.system_prompt) +
      clampNonNegInt(bd.skills) +
      clampNonNegInt(bd.memory_files)
    : 0;
  const promptTokens =
    compiledPromptTokens > 0 ? compiledPromptTokens : bdPrompt;

  // 流式运行期沿用非零快照，绝不闪回归零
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
    const breakdownSum =
      promptTokens + (toolsTokens ?? 0) + clampNonNegInt(bd?.messages);
    return buildOverview({
      totalUsed: Math.max(runningTotal, bd ? breakdownSum : promptTokens),
      promptTokens,
      toolsTokens,
      toolsIncludedInHarnessBase,
      hasBreakdown: Boolean(bd),
    });
  }

  const breakdownSum =
    promptTokens + (toolsTokens ?? 0) + clampNonNegInt(bd?.messages);
  const totalUsed =
    rawTokens > 0 ? rawTokens : bd ? breakdownSum : promptTokens;

  return buildOverview({
    totalUsed,
    promptTokens,
    toolsTokens,
    toolsIncludedInHarnessBase,
    hasBreakdown: Boolean(bd),
  });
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
