import type { BotItemStatus } from '@/components/status';
import type { WorkItemStatus } from '@/lib/api';

export function toBotItemStatusIcon(
  status: WorkItemStatus,
  pendingInboxCount = 0,
): BotItemStatus {
  if (pendingInboxCount > 0 || status === 'needs_you') return 'needs_you';
  if (status === 'in_progress') return 'in_progress';
  if (status === 'done') return 'done';
  if (status === 'cancelled') return 'canceled';
  return 'waiting';
}
