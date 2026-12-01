import type { MessageKey } from '@/lib/i18n';

/** 上下文窗口上限（单位：k tokens，1000k = 1M）。 */
export const CTX_MAX_K = 1000;

/** 固定常驻上下文占用（单位：k tokens）。 */
export const CTX_FIXED = {
  tools: 31,
  prompt: 12,
  skills: 5,
  memory: 0,
} as const;

/** 自动压缩预留比例（%）。 */
export const CTX_BUFFER_PCT = 3.3;

export interface ContextBreakdownRow {
  key: MessageKey;
  pct: number;
}

export interface ContextStats {
  /** 当前展示的 token 数（k）。运行中展示上一轮估算值。 */
  tok: number;
  /** 已用百分比（0..100）。 */
  usedPct: number;
  /** 是否达到高水位预警阈值（>= 60%）。 */
  hot: boolean;
  /** 空闲态 7 行明细。 */
  rows: readonly ContextBreakdownRow[];
}

/** 计算 Orca 风格双态上下文占用与 7 行明细。 */
export function computeContextStats(
  ctxTokens: number,
  ctxPrevTokens: number,
  running: boolean,
): ContextStats {
  const rawTok = running ? ctxPrevTokens : ctxTokens;
  const tok = Math.max(0, Number.isFinite(rawTok) ? rawTok : 0);
  const pct = (k: number) => (k / CTX_MAX_K) * 100;
  const usedPct = Math.min(100, pct(tok));
  const msgsK = Math.max(
    0,
    tok -
      CTX_FIXED.tools -
      CTX_FIXED.prompt -
      CTX_FIXED.skills -
      CTX_FIXED.memory,
  );
  const rows: ContextBreakdownRow[] = [
    { key: 'ctx.free', pct: Math.max(0, 100 - usedPct - CTX_BUFFER_PCT) },
    { key: 'ctx.buffer', pct: CTX_BUFFER_PCT },
    { key: 'ctx.tools', pct: pct(CTX_FIXED.tools) },
    { key: 'ctx.prompt', pct: pct(CTX_FIXED.prompt) },
    { key: 'ctx.msgs', pct: pct(msgsK) },
    { key: 'ctx.skills', pct: pct(CTX_FIXED.skills) },
    { key: 'ctx.memory', pct: pct(CTX_FIXED.memory) },
  ];
  return { tok, usedPct, hot: usedPct >= 60, rows };
}

/** 格式化以 k 为单位的 token 数量，例如 `52.8k`、`1.0M`。 */
export function formatContextK(k: number): string {
  const safe = Math.max(0, Number.isFinite(k) ? k : 0);
  if (safe >= 1000) return `${(safe / 1000).toFixed(1)}M`;
  return `${safe.toFixed(1)}k`;
}

/** 格式化百分比（< 0.05% 显示 `<0.1%`，整数省略 `.0`）。 */
export function formatContextPct(pct: number): string {
  const safe = Math.max(0, Number.isFinite(pct) ? pct : 0);
  if (safe > 0 && safe < 0.05) return '<0.1%';
  return `${(Math.round(safe * 10) / 10).toFixed(1).replace(/\.0$/, '')}%`;
}
