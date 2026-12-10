import type { NotifyTarget } from './notifier';

import { paths } from '@/config/paths';
import { navigate, navigateTo } from '@/lib/navigation';
import { getOverlaysActions } from '@/store/overlays';

/** 点了通知后去目标：先收起会盖住的浮层。 */
export function openNotifyTarget(
  target: NotifyTarget,
  goTo?: (to: string) => void,
): void {
  getOverlaysActions().closeOverlays();
  switch (target.kind) {
    case 'session':
      navigate(target.id);
      return;
    case 'messages':
    case 'approvals': {
      const to = paths.root.getHref();
      if (goTo) goTo(to);
      else navigateTo(to);
      return;
    }
    case 'status':
      getOverlaysActions().openSettings('status');
  }
}
