import { getOverlaysActions } from '@/store/overlays';

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;

/**
 * 规范化工作项与收件箱 ID 目标：
 * 严禁将 `inb_*` 收件箱 ID 误当作 `WorkItem` ID 路由，确保所有详情跳转 100% 指向真实工作项或回退追溯。
 */
export function resolveWorkItemTarget(
  itemId: string | null | undefined,
  inboxId: string | null | undefined,
): {
  normalizedItemId: string;
  hasValidWorkItemId: boolean;
  normalizedInboxId: string;
  targetId: string | null;
} {
  const normalizedItemId = itemId?.trim() ?? '';
  const hasValidWorkItemId =
    normalizedItemId.length > 0 && !INBOX_ID_PREFIX_RE.test(normalizedItemId);
  const normalizedInboxId = inboxId?.trim() ?? '';
  const targetId = hasValidWorkItemId
    ? normalizedItemId
    : normalizedInboxId || null;
  return {
    normalizedItemId,
    hasValidWorkItemId,
    normalizedInboxId,
    targetId,
  };
}

/**
 * 统一打开全局唯一「一叠（Deck）」浮层审阅指定 `WorkItem`：
 * - 严格过滤 `inb_*` 非工作项 ID，仅对真实 `WorkItem` ID 唤起全局 `LiveDeckOverlay`；
 * - 可传入 `queueOrder`（如 Mission Control 当前筛选可见队列顺序），缺省由 `LiveDeckOverlay` 自动衔接跨 Bot 待处理队列；
 * - 保持当前 URL 与右侧栏折叠态不变。
 */
export function openWorkItemInDeck(
  itemId: string | null | undefined,
  options?: {
    inboxId?: string | null;
    queueOrder?: readonly string[];
    onOpen?: (targetId: string) => void;
  },
): boolean {
  const { normalizedItemId, hasValidWorkItemId } = resolveWorkItemTarget(
    itemId,
    options?.inboxId,
  );
  if (!hasValidWorkItemId) return false;
  getOverlaysActions().openDeckItem(normalizedItemId, options?.queueOrder);
  options?.onOpen?.(normalizedItemId);
  return true;
}

/**
 * 兼容旧入口别名（供 `SessionView`、`Transcript` 等现有调用方无缝归口至全局唯一一叠）：
 * Phase 2 彻底移除旧侧栏 `ItemDetailView`，所有工作项点击统一唤起 `LiveDeckOverlay`。
 */
export function openWorkItemDetailInSidebar(
  itemId: string | null | undefined,
  inboxId: string | null | undefined,
  options?: {
    queueOrder?: readonly string[];
    onOpen?: (targetId: string) => void;
  },
): void {
  openWorkItemInDeck(itemId, {
    inboxId,
    queueOrder: options?.queueOrder,
    onOpen: options?.onOpen,
  });
}
