import type { MessageKey } from '@/lib/i18n';

/** 默认上下文上限（精确整数 Token：1,000,000）。 */
export const DEFAULT_CONTEXT_MAX_TOKENS = 1_000_000;

/** 默认自动压缩预留比例（3.3%）。 */
const AUTOCOMPACT_BUFFER_RATIO = 0.033;

/** 精确整型 7 行上下文构成输入。 */
export interface ExactContextInput {
  maxTokens?: number;
  totalTokens?: number;
  prevTotalTokens?: number;
  systemPromptTokens?: number;
  systemToolsTokens?: number;
  skillsTokens?: number;
  memoryFilesTokens?: number;
  messagesTokens?: number;
  autocompactBufferTokens?: number;
  freeSpaceTokens?: number;
}

/** 兼容千分位入参的统一计算输入。 */
export interface ContextCalculationInput {
  /** 当前已用（单位：k tokens）。 */
  ctxTokens: number;
  /** 上一轮快照（单位：k tokens）。 */
  ctxPrevTokens: number;
  /** 是否运行/流式中。 */
  running: boolean;
  /** 可选精确整型构成明细。 */
  exact?: ExactContextInput;
  /** 历史非零快照（流式中防止归零）。 */
  lastNonZeroTokens?: number;
}

/** 单行精确整型明细。 */
export interface ExactContextRow {
  key: MessageKey;
  tokens: number;
  pct: number;
}

/** 计算完成的双态精确整型上下文指标。 */
export interface ExactContextStats {
  totalTokens: number;
  maxTokens: number;
  usedPct: number;
  hot: boolean;
  rows: readonly ExactContextRow[];
}

function clampNonNegInt(value: number | undefined): number {
  if (value === undefined || !Number.isFinite(value)) return 0;
  return Math.max(0, Math.round(value));
}

/** 计算精确整型 7 行上下文统计；流式中绝不归零。 */
export function computeExactContextStats(
  input: ContextCalculationInput,
): ExactContextStats {
  const maxTokens = Math.max(
    1,
    clampNonNegInt(input.exact?.maxTokens ?? DEFAULT_CONTEXT_MAX_TOKENS),
  );

  const exactTotal =
    input.exact?.totalTokens !== undefined
      ? clampNonNegInt(input.exact.totalTokens)
      : clampNonNegInt(input.ctxTokens * 1000);
  const exactPrev =
    input.exact?.prevTotalTokens !== undefined
      ? clampNonNegInt(input.exact.prevTotalTokens)
      : clampNonNegInt(input.ctxPrevTokens * 1000);
  const fallbackNonZero = clampNonNegInt(input.lastNonZeroTokens);

  let effectiveTotal: number;
  if (input.running) {
    if (exactPrev > 0) effectiveTotal = exactPrev;
    else if (exactTotal > 0) effectiveTotal = exactTotal;
    else effectiveTotal = fallbackNonZero;
  } else {
    effectiveTotal = exactTotal;
  }

  const autocompactBufferTokens =
    input.exact?.autocompactBufferTokens !== undefined
      ? clampNonNegInt(input.exact.autocompactBufferTokens)
      : Math.round(maxTokens * AUTOCOMPACT_BUFFER_RATIO);

  const systemPromptTokens =
    input.exact?.systemPromptTokens !== undefined
      ? clampNonNegInt(input.exact.systemPromptTokens)
      : Math.min(effectiveTotal, 12_000);
  const afterPrompt = Math.max(0, effectiveTotal - systemPromptTokens);

  const systemToolsTokens =
    input.exact?.systemToolsTokens !== undefined
      ? clampNonNegInt(input.exact.systemToolsTokens)
      : Math.min(afterPrompt, 31_000);
  const afterTools = Math.max(0, afterPrompt - systemToolsTokens);

  const skillsTokens =
    input.exact?.skillsTokens !== undefined
      ? clampNonNegInt(input.exact.skillsTokens)
      : Math.min(afterTools, 5_000);
  const afterSkills = Math.max(0, afterTools - skillsTokens);

  const memoryFilesTokens =
    input.exact?.memoryFilesTokens !== undefined
      ? clampNonNegInt(input.exact.memoryFilesTokens)
      : 0;
  const afterMemory = Math.max(0, afterSkills - memoryFilesTokens);

  const messagesTokens =
    input.exact?.messagesTokens !== undefined
      ? clampNonNegInt(input.exact.messagesTokens)
      : afterMemory;

  const freeSpaceTokens =
    input.exact?.freeSpaceTokens !== undefined
      ? clampNonNegInt(input.exact.freeSpaceTokens)
      : Math.max(0, maxTokens - effectiveTotal - autocompactBufferTokens);

  const toPct = (tokens: number) => (tokens / maxTokens) * 100;
  const usedPct = Math.min(100, toPct(effectiveTotal));

  const rows: ExactContextRow[] = [
    {
      key: 'ctx.prompt',
      tokens: systemPromptTokens,
      pct: toPct(systemPromptTokens),
    },
    {
      key: 'ctx.tools',
      tokens: systemToolsTokens,
      pct: toPct(systemToolsTokens),
    },
    { key: 'ctx.skills', tokens: skillsTokens, pct: toPct(skillsTokens) },
    {
      key: 'ctx.memory',
      tokens: memoryFilesTokens,
      pct: toPct(memoryFilesTokens),
    },
    { key: 'ctx.msgs', tokens: messagesTokens, pct: toPct(messagesTokens) },
    {
      key: 'ctx.buffer',
      tokens: autocompactBufferTokens,
      pct: toPct(autocompactBufferTokens),
    },
    { key: 'ctx.free', tokens: freeSpaceTokens, pct: toPct(freeSpaceTokens) },
  ];

  return {
    totalTokens: effectiveTotal,
    maxTokens,
    usedPct,
    hot: usedPct >= 60,
    rows,
  };
}

/** 格式化精确整型 Token 数（千位分隔，例如 `12,480`）。 */
export function formatExactTokens(tokens: number): string {
  return clampNonNegInt(tokens).toLocaleString('en-US');
}

/** 格式化紧凑 Token 摘要（例如 `52.8k`、`1.0M`）。 */
export function formatCompactTokens(tokens: number): string {
  const safe = clampNonNegInt(tokens);
  if (safe >= 1_000_000) return `${(safe / 1_000_000).toFixed(1)}M`;
  return `${(safe / 1000).toFixed(1)}k`;
}

/** 格式化紧凑上限标签（例如 `1M`、`200k`）。 */
export function formatMaxTokensLabel(maxTokens: number): string {
  const safe = Math.max(1, clampNonNegInt(maxTokens));
  if (safe >= 1_000_000) {
    const m = safe / 1_000_000;
    return `${Number.isInteger(m) ? m : m.toFixed(1)}M`;
  }
  return `${Math.round(safe / 1000)}k`;
}

/** 格式化百分比（`< 0.05%` 展示 `<0.1%`，整数省略 `.0`）。 */
export function formatExactContextPct(pct: number): string {
  const safe = Math.max(0, Number.isFinite(pct) ? pct : 0);
  if (safe > 0 && safe < 0.05) return '<0.1%';
  return `${(Math.round(safe * 10) / 10).toFixed(1).replace(/\.0$/, '')}%`;
}
