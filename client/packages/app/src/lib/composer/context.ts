import type { SessionContextStats } from '@/lib/api';
import type { MessageKey } from '@/lib/i18n';

export {
  formatCompactTokens,
  formatExactContextPct,
  formatExactTokens,
  formatMaxTokensLabel,
} from '@/utils/format';

/** 默认上下文上限（精确整数 Token：1,000,000）。 */
export const DEFAULT_CONTEXT_MAX_TOKENS = 1_000_000;

/** 默认自动压缩预留比例（3.3%）。 */
const AUTOCOMPACT_BUFFER_RATIO = 0.033;

/** 精确整型上下文计算输入（直接使用后端整型 Token，彻底废弃浮点 k-tokens）。 */
export interface ContextCalculationInput {
  /** 当前精确整型已用 Token 数。 */
  tokens: number;
  /** 上一轮快照精确整型 Token 数。 */
  prevTokens: number;
  /** 上下文窗口上限（精确整型 Token）。 */
  window?: number;
  /** 是否运行/流式中。 */
  running: boolean;
  /** 服务端下发的 7 行精确或估算分解。 */
  breakdown?: SessionContextStats['breakdown'];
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

function clampNonNegInt(value: number | undefined | null): number {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return 0;
  }
  return Math.max(0, Math.round(value));
}

/** 计算精确整型 7 行上下文统计；流式中绝不归零。 */
export function computeExactContextStats(
  input: ContextCalculationInput,
): ExactContextStats {
  const maxTokens = Math.max(
    1,
    clampNonNegInt(input.window ?? DEFAULT_CONTEXT_MAX_TOKENS),
  );

  const exactTotal = clampNonNegInt(input.tokens);
  const exactPrev = clampNonNegInt(input.prevTokens);
  const fallbackNonZero = clampNonNegInt(input.lastNonZeroTokens);

  let effectiveTotal: number;
  if (input.running) {
    if (exactPrev > 0) effectiveTotal = exactPrev;
    else if (exactTotal > 0) effectiveTotal = exactTotal;
    else effectiveTotal = fallbackNonZero;
  } else {
    effectiveTotal = exactTotal;
  }

  const bd = input.breakdown;

  const autocompactBufferTokens =
    bd?.autocompact_buffer !== undefined
      ? clampNonNegInt(bd.autocompact_buffer)
      : Math.round(maxTokens * AUTOCOMPACT_BUFFER_RATIO);

  const systemPromptTokens =
    bd?.system_prompt !== undefined
      ? clampNonNegInt(bd.system_prompt)
      : Math.min(effectiveTotal, 12_000);
  const afterPrompt = Math.max(0, effectiveTotal - systemPromptTokens);

  const systemToolsTokens =
    bd?.system_tools !== undefined
      ? clampNonNegInt(bd.system_tools)
      : Math.min(afterPrompt, 31_000);
  const afterTools = Math.max(0, afterPrompt - systemToolsTokens);

  const skillsTokens =
    bd?.skills !== undefined
      ? clampNonNegInt(bd.skills)
      : Math.min(afterTools, 5_000);
  const afterSkills = Math.max(0, afterTools - skillsTokens);

  const memoryFilesTokens =
    bd?.memory_files !== undefined ? clampNonNegInt(bd.memory_files) : 0;
  const afterMemory = Math.max(0, afterSkills - memoryFilesTokens);

  const messagesTokens =
    bd?.messages !== undefined ? clampNonNegInt(bd.messages) : afterMemory;

  const freeSpaceTokens =
    bd?.free_space !== undefined
      ? clampNonNegInt(bd.free_space)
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
