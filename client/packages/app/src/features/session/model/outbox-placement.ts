import type { Step } from './steps';

import type { DeliveryRow } from '@/components/delivery';

/** 会话级投递队列行（用于兼容历史外发/主动推送记录展示）。 */
export interface OutboxRow extends DeliveryRow {
  id: string | number;
  kind: string;
  text: string;
  error?: string | null;
  run_id?: string | null;
  created_at: string;
}

/** 待发送队列行在对话里的位置：某一步之后、最前面（早于已加载的记录）、或最后（任务还没结束）。 */
export interface OutboxPlacement {
  leading: OutboxRow[];
  after: Map<string, OutboxRow[]>;
  tail: OutboxRow[];
}

/**
 * 把待发送队列行按时间穿插进对话。行带 `run_id` 且那次任务已加载时，放在这次任务结束之后（任务还开着时放在
 * 最后）；否则按 `created_at` 放在最后一个不晚于它的带时间的步骤（用户的话、事件、任务的开始与结束）
 * 之后。步骤里文字和工具没有时间，所以不拿它们来比。
 */
export function placeOutbox(
  steps: readonly Step[],
  rows: readonly OutboxRow[],
): OutboxPlacement {
  const placement: OutboxPlacement = {
    leading: [],
    after: new Map(),
    tail: [],
  };
  if (!rows.length) return placement;
  const started = new Set<string>();
  const ended = new Map<string, string>();
  const timed: { key: string; at: number }[] = [];
  for (const step of steps) {
    if (step.kind === 'run.started') started.add(step.runId);
    if (step.kind === 'run.ended') ended.set(step.runId, step.key);
    if (
      step.kind === 'owner' ||
      step.kind === 'event' ||
      step.kind === 'resume' ||
      step.kind === 'run.started' ||
      step.kind === 'run.ended'
    )
      timed.push({ key: step.key, at: Date.parse(step.at) });
  }
  const put = (key: string, row: OutboxRow) => {
    const list = placement.after.get(key) ?? [];
    list.push(row);
    placement.after.set(key, list);
  };
  for (const row of rows) {
    if (row.run_id && (started.has(row.run_id) || ended.has(row.run_id))) {
      const key = ended.get(row.run_id);
      if (key) put(key, row);
      else placement.tail.push(row);
      continue;
    }
    const created = Date.parse(row.created_at);
    let found = -1;
    timed.forEach((entry, index) => {
      if (entry.at <= created) found = index;
    });
    if (found === -1) placement.leading.push(row);
    else if (found === timed.length - 1) placement.tail.push(row);
    else {
      const target = timed[found];
      if (target) put(target.key, row);
    }
  }
  return placement;
}
