import type { NotifyTarget } from './notifier';

import { paths } from '@/config/paths';
import { desktopFocusWindow } from '@/lib/desktop';
import { navigateTo } from '@/lib/navigation';
import { getOverlaysActions } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';

/**
 * 点击系统通知后的精准跳转执行器：
 * 1. 唤起并聚焦当前窗口，关闭遮挡主工作区的模态弹窗与窄屏抽屉；
 * 2. 若携带 `workItemId` / `inboxId`，自动展开右侧栏并定位到对应工作项或待办审批详情；
 * 3. 优先精准直达目标 `sessionId`（`/s/:id`）或 `botId`（`/b/:id`），无会话归属的待办直达 `/mission-control`，绝不跳回空白首页 `/`。
 */
export function openNotifyTarget(
  target: NotifyTarget,
  goTo?: (to: string) => void,
): void {
  if (typeof window !== 'undefined' && typeof window.focus === 'function') {
    window.focus();
  }
  void desktopFocusWindow();
  getOverlaysActions().closeOverlays();

  const jump = (href: string) => {
    if (goTo) goTo(href);
    else navigateTo(href);
  };

  if (target.kind === 'status') {
    getOverlaysActions().openSettings('status');
    return;
  }

  const sessionId =
    target.kind === 'session' ? target.id : (target.sessionId ?? null);
  const botId = target.botId ?? null;
  const workItemId =
    'workItemId' in target ? (target.workItemId ?? null) : null;
  const inboxId = 'inboxId' in target ? (target.inboxId ?? null) : null;

  if ((workItemId || inboxId) && (sessionId || botId)) {
    const wbActions = getWorkbenchActions();
    getPrefsActions().setRightPanelOpen(true);
    wbActions.setInspectorTab('home');
    if (workItemId) {
      wbActions.setPendingItemDetailId(workItemId);
    } else if (inboxId) {
      wbActions.selectInbox(inboxId);
      // 跨 Bot 切换时 ItemsPanel 会在 botId 变化 effect 中清理旧 selectedInboxId，微任务二次确认确保目标 inbox 不被误清
      queueMicrotask(() => {
        getWorkbenchActions().selectInbox(inboxId);
      });
    }
  }

  if (sessionId) {
    jump(paths.session.getHref(sessionId));
    return;
  }
  if (botId) {
    jump(paths.bot.getHref(botId));
    return;
  }
  if (target.kind === 'approvals' || workItemId || inboxId) {
    jump(paths.missionControl.getHref());
    return;
  }

  const savedRoute = getPrefsState().lastActiveRoute;
  if (savedRoute && /^\/(b|s)\/[^/?#]+/.test(savedRoute)) {
    jump(savedRoute);
    return;
  }
  jump(paths.missionControl.getHref());
}
