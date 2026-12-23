import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';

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
 * 在右侧工作区面板中打开对应 `WorkItem` 详情视图（Phase 2 将无缝切换至 `DeckDialog`）：
 * - 强制展开右侧栏、切回 `info -> home`、清空 `botDrill` 与 `selectedInboxId`；
 * - 仅在存在合法 `WorkItem` ID 时选中 `selectedItemId`，绝不误设 `selectedInboxId`。
 */
export function openWorkItemDetailInSidebar(
  itemId: string | null | undefined,
  inboxId: string | null | undefined,
  options?: { onOpen?: (targetId: string) => void },
): void {
  const { normalizedItemId, hasValidWorkItemId, targetId } =
    resolveWorkItemTarget(itemId, inboxId);
  if (!targetId) return;
  getPrefsActions().setRightPanelOpen(true);
  const workbench = getWorkbenchActions();
  workbench.setActiveTab('info');
  workbench.setInspectorTab('home');
  workbench.setBotDrill(null);
  workbench.selectInbox(null);
  if (hasValidWorkItemId) {
    workbench.selectItem(normalizedItemId);
  }
  options?.onOpen?.(targetId);
}
