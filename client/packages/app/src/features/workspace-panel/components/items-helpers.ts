import type { BotItemStatus } from '@/components/status';
import type {
  WorkItemProgressSummary,
  WorkItemStatus,
  WorkItemView,
} from '@/lib/api';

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

/** 紧凑编号展示：从 `wi_183` / `wi_001` 提取 `#183` / `#1`，若无数字则返回短截 ID。 */
export function formatWorkItemNum(id: string): string {
  const numMatch = /(\d+)$/.exec(id);
  if (numMatch?.[1]) {
    const parsed = Number.parseInt(numMatch[1], 10);
    if (Number.isFinite(parsed)) return `#${String(parsed)}`;
  }
  return `#${id.slice(-4)}`;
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

/** 极短相对时间（如 `2m` / `18m` / `1h` / `2d`），用于 30px 紧凑 BotItemRow。 */
export function formatCompactAge(iso: string): string {
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return 'now';
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${String(mins)}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${String(hours)}h`;
  const days = Math.floor(hours / 24);
  return `${String(days)}d`;
}
