import type { BotItemStatus } from '@/components/status';
import type {
  WorkItemProgressSummary,
  WorkItemStatus,
  WorkItemView,
} from '@/lib/api';
import { formatWorkItemNum as baseFormatWorkItemNum } from '@/utils/format';

export { formatCompactAge } from '@/utils/format';

/**
 * 格式化 WorkItem 编号，复用全局 `formatWorkItemNum` 并兜底阻断 `#0` 伪编号
 * （例如非标准 ID `witem_sub_0` 或以 `0` 结尾的数字串）。
 */
export function formatWorkItemNum(id: string): string {
  const formatted = baseFormatWorkItemNum(id);
  if (formatted !== '#0') return formatted;
  const cleaned = id
    .replace(/^(?:witem|wi|item)[_-]?/i, '')
    .replace(/[^A-Za-z0-9]/g, '');
  const tail = cleaned.slice(-4).toUpperCase();
  if (!tail || /^0+$/.test(tail)) return '#ITEM';
  return `#${tail}`;
}

export function toBotItemStatusIcon(
  status: WorkItemStatus,
  pendingInboxCount = 0,
): BotItemStatus {
  if (pendingInboxCount > 0 || status === 'needs_you') return 'needs_you';
  if (status === 'planned') return 'planned';
  if (status === 'in_progress') return 'in_progress';
  if (status === 'done') return 'done';
  if (status === 'cancelled') return 'canceled';
  return 'waiting';
}

/** 去除 Bot 名称前缀的 `@`，严格满足全局铁律（全界面具体 Bot 名称零 `@` 前缀）。 */
export function pureBotName(raw: string | null | undefined): string {
  if (!raw) return '';
  return raw.replace(/^@+/, '').trim();
}

/** 与 C27 Mission Control 同源的进度汇总：`cancelled` 不计入分母 `total`。 */
export function computeChildrenProgress(
  children: readonly Pick<WorkItemView, 'status'>[],
): WorkItemProgressSummary {
  let done = 0;
  let in_progress = 0;
  let needs_you = 0;
  let waiting = 0;
  let cancelled = 0;
  let total = 0;
  for (const child of children) {
    if (child.status === 'cancelled') {
      cancelled += 1;
      continue;
    }
    total += 1;
    if (child.status === 'done') done += 1;
    else if (child.status === 'in_progress') in_progress += 1;
    else if (child.status === 'needs_you') needs_you += 1;
    else if (child.status === 'waiting') waiting += 1;
  }
  return { total, done, in_progress, needs_you, waiting, cancelled };
}
