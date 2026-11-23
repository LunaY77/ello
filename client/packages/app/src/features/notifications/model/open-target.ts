import type { NotifyTarget } from './notifier';

import { paths } from '@/config/paths';
import { navigate, navigateActivity } from '@/lib/navigation';
import { getUiState } from '@/store/ui';

/** 点通知后去目标：先收起会盖住的浮层。 */
export function openNotifyTarget(target: NotifyTarget): void {
  // 设置、快捷键、窄屏的会话抽屉都会盖住要去的地方，先全部收起再跳。
  getUiState().closeOverlays();
  switch (target.kind) {
    case 'session':
      navigate(target.id);
      return;
    case 'messages':
      navigateActivity('messages');
      return;
    case 'status':
      getUiState().openSettings('status');
      return;
    case 'approvals':
      location.hash = paths.approvals.getHref();
  }
}
