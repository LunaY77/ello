import { isDesktop } from './platform';
import {
  desktopNotificationGranted,
  desktopNotificationRequest,
  desktopNotify,
} from './tauri';

/**
 * 系统允许通知吗：
 * - `granted` 允许；`default` 还没问过；`denied` 主人在系统里关了；
 * - `unsupported` 这个环境没有通知（浏览器没有 Notification）。
 */
export type NotificationPermission =
  'granted' | 'default' | 'denied' | 'unsupported';

export interface SystemNotification {
  title: string;
  body: string;
  /** 同一个 tag 的通知在浏览器里互相替换；也用来在测试里认出是哪一条。 */
  tag: string;
}

/**
 * 通知的出口：界面只通过它发系统通知，测试换成假的。
 * `onClick` 在主人点了通知后调用，由发通知的一方决定回到哪里。
 */
export interface NotificationSink {
  permission(): Promise<NotificationPermission>;
  /** 向系统请求权限，返回之后的状态；系统弹窗只会出现一次。 */
  request(): Promise<NotificationPermission>;
  show(notification: SystemNotification, onClick: () => void): Promise<void>;
}

/** 桌面版没有“点了通知”的事件：通知发出后这段时间内窗口重新得到焦点，就当作点了它。 */
export const DESKTOP_CLICK_WINDOW = 60_000;

function browserPermission(): NotificationPermission {
  if (typeof Notification === 'undefined') return 'unsupported';
  return Notification.permission;
}

const browserSink: NotificationSink = {
  permission: () => Promise.resolve(browserPermission()),
  async request() {
    if (typeof Notification === 'undefined') return 'unsupported';
    await Notification.requestPermission();
    return browserPermission();
  },
  show({ title, body, tag }, onClick) {
    const notification = new Notification(title, { body, tag });
    notification.onclick = () => {
      window.focus();
      notification.close();
      onClick();
    };
    return Promise.resolve();
  },
};

/** 桌面版：只能知道允许或不允许，系统没有单独的“还没问过”可读。 */
function createDesktopSink(): NotificationSink {
  let asked = false;
  let waiting: { onClick: () => void; at: number } | null = null;
  const onFocus = () => {
    const pending = waiting;
    waiting = null;
    if (pending && Date.now() - pending.at <= DESKTOP_CLICK_WINDOW)
      pending.onClick();
  };
  return {
    async permission() {
      if (await desktopNotificationGranted()) return 'granted';
      return asked ? 'denied' : 'default';
    },
    async request() {
      asked = true;
      return (await desktopNotificationRequest()) ? 'granted' : 'denied';
    },
    async show({ title, body }, onClick) {
      await desktopNotify(title, body);
      if (!waiting) window.addEventListener('focus', onFocus, { once: true });
      waiting = { onClick, at: Date.now() };
    },
  };
}

let system: NotificationSink | null = null;

/** 这个环境的真实出口：桌面版走 Tauri 的通知插件，浏览器走 Web Notification。 */
export function systemNotificationSink(): NotificationSink {
  system ??= isDesktop() ? createDesktopSink() : browserSink;
  return system;
}

/** 窗口现在在前台：可见并且有焦点。 */
export function windowInForeground(): boolean {
  return document.visibilityState === 'visible' && document.hasFocus();
}
