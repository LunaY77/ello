/** dock 各部分的行数；全部行数账集中在这里。 */
export interface FrameInput {
  rows: number;
  panelRows: number;
  suggestionRows: number;
  /** composer 可见文本行数（不含边框）。 */
  composerRows: number;
  /** Multi-Agent 设计填写，当前恒为 0。 */
  agentListRows: number;
}

export interface FrameLayout {
  dockRows: number;
  liveRows: number;
  /** false：终端太矮，live 区为 0 行，接受整屏重绘。 */
  fits: boolean;
}

/** 状态行 1、composer 边框 2、footer 1。 */
export const DOCK_FIXED_ROWS = 4;

/** 动态帧必须矮于终端：多扣 1 行，保证 frame <= rows - 1。 */
export function layoutFrame(input: FrameInput): FrameLayout {
  const dockRows =
    input.panelRows +
    input.suggestionRows +
    DOCK_FIXED_ROWS +
    input.composerRows +
    input.agentListRows;
  return {
    dockRows,
    liveRows: Math.max(0, input.rows - dockRows - 1),
    fits: dockRows <= input.rows - 1,
  };
}

/** composer 可见文本行数上限：矮终端上 composer 不吃掉 live 区。 */
export function composerMaxRows(rows: number): number {
  return Math.max(1, Math.min(8, Math.floor((rows - 6) / 3)));
}

/** 面板列表的可见行数。 */
export function panelVisibleRows(
  rows: number,
  headerRows: number,
  composerRows: number,
): number {
  return Math.max(
    3,
    Math.min(8, rows - (DOCK_FIXED_ROWS + composerRows) - headerRows - 2),
  );
}

export interface LiveSections {
  thinking: string | null;
  /** assistant 尾部的全部行（只显示末尾）。 */
  tail: readonly string[];
  /** 工具卡片，按 transcript 顺序；每张已渲染为至多 3 行。 */
  tools: readonly (readonly string[])[];
  compacting: string | null;
  /** 队列：标题之外的条目行。 */
  queue: readonly string[];
  queueTitle: string;
  /** 被折叠的卡片与队列项的提示行。 */
  moreTools: (count: number) => string;
  moreQueued: (count: number) => string;
}

const QUEUE_SHOWN = 3;
const CARD_ROWS = 4;

/** live 区内容按预算分配，返回不超过 rows 行；预算不足时依次让出旧卡片、队列项，最后压缩尾部。 */
export function allocateLive(rows: number, live: LiveSections): string[] {
  if (rows <= 0) return [];
  let budget = rows;
  const fixed: { thinking: string[]; compacting: string[] } = {
    thinking: [],
    compacting: [],
  };
  if (live.thinking !== null && budget > 0) {
    fixed.thinking = [live.thinking];
    budget -= 1;
  }
  if (live.compacting !== null && budget > 0) {
    fixed.compacting = [live.compacting];
    budget -= 1;
  }
  const tailMin = Math.min(3, live.tail.length, budget);
  budget -= tailMin;

  // 队列：标题 + 至多 3 项，其余计数
  let queueLines: string[] = [];
  if (live.queue.length) {
    const shown = live.queue.slice(0, QUEUE_SHOWN);
    const extra = live.queue.length - shown.length;
    queueLines = [
      '',
      live.queueTitle,
      ...shown,
      ...(extra > 0 ? [live.moreQueued(extra)] : []),
    ];
    // 放不下时只留标题与计数行
    if (queueLines.length > budget)
      queueLines = ['', live.queueTitle, live.moreQueued(live.queue.length)];
    if (queueLines.length > budget)
      queueLines = queueLines.slice(queueLines.length - Math.max(0, budget));
    budget -= queueLines.length;
  }

  // 工具卡片：从最新的开始，每张至多 4 行（含间隔），放不下的折叠
  const cards: string[][] = [];
  let hidden = 0;
  for (let i = live.tools.length - 1; i >= 0; i--) {
    const card = ['', ...live.tools[i]!.slice(0, CARD_ROWS - 1)];
    const reserve = i > 0 ? 1 : 0; // 给折叠提示留一行
    if (card.length + reserve <= budget) {
      cards.unshift(card);
      budget -= card.length;
    } else {
      hidden = i + 1;
      break;
    }
  }
  const toolLines = [
    ...(hidden > 0 && budget > 0 ? [live.moreTools(hidden)] : []),
    ...cards.flat(),
  ];
  if (hidden > 0 && budget > 0) budget -= 1;

  const tailRows = Math.min(live.tail.length, tailMin + Math.max(0, budget));
  const tail = live.tail.slice(live.tail.length - tailRows);
  return [
    ...fixed.thinking,
    ...tail,
    ...toolLines,
    ...fixed.compacting,
    ...queueLines,
  ].slice(0, rows);
}
