import {
  desktopNotificationRequest,
  desktopNotify,
  desktopOnNotificationClick,
} from './desktop';
import { isDesktop } from './platform';

/**
 * 系统允许通知吗：
 * - `granted` 允许；`default` 还没问过；`denied` 你在系统里关了；
 * - `unsupported` 这个环境没有通知（浏览器没有 Notification）；
 * - `unknown` 桌面版：通知插件在桌面上恒报“允许”，读不到系统里通知开关的真实状态，
 *   所以不知道。界面照实说“无法确认”，发通知仍照常尝试。
 */
export type NotificationPermission =
  'granted' | 'default' | 'denied' | 'unsupported' | 'unknown';

export interface SystemNotification {
  title: string;
  body: string;
  /** 同一个 tag 的通知在浏览器里互相替换；也用来在测试里认出是哪一条。 */
  tag: string;
}

/**
 * 通知的出口：界面只通过它发系统通知，测试换成假的。
 * `onClick` 在你点了通知后调用，由发通知的一方决定回到哪里。
 */
export interface NotificationSink {
  permission(): Promise<NotificationPermission>;
  /** 向系统请求权限，返回之后的状态；系统弹窗只会出现一次。 */
  request(): Promise<NotificationPermission>;
  show(notification: SystemNotification, onClick: () => void): Promise<void>;
}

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
    if (typeof Notification === 'undefined') return Promise.resolve();
    try {
      const notification = new Notification(title, { body, tag });
      notification.onclick = () => {
        window.focus();
        notification.close();
        onClick();
      };
      return Promise.resolve();
    } catch (error) {
      return Promise.reject(
        error instanceof Error ? error : new Error(String(error)),
      );
    }
  },
};

/**
 * 桌面版：点击靠通知插件自己的 `onAction` 事件（`tap`），事件带着那条通知的 id，
 * 用 id 找回发它时登记的回调，所以点哪条跳哪条。事件拿不到通知 id 时什么都不做，
 * 不用窗口焦点去猜。插件要求先有监听再发通知，所以第一次发之前先注册。
 * 授权状态：插件在桌面上的 `isPermissionGranted` / `requestPermission` 恒返回允许，
 * 不去问系统，所以这里不能据此说“允许”，一律报 `unknown`。
 */
function createDesktopSink(): NotificationSink {
  const clicks = new Map<number, () => void>();
  let nextId = 1;
  let listening: Promise<void> | null = null;
  const listen = () =>
    (listening ??= desktopOnNotificationClick((id) => {
      const onClick = clicks.get(id);
      clicks.delete(id);
      onClick?.();
    })
      .then(() => undefined)
      .catch((error: unknown) => {
        listening = null;
        throw error;
      }));
  return {
    permission: () => Promise.resolve('unknown'),
    async request() {
      await desktopNotificationRequest();
      return 'unknown';
    },
    async show({ title, body }, onClick) {
      await listen();
      const id = nextId++;
      // 没点的通知不会清掉自己：只留最近 200 条，免得一直涨。
      if (clicks.size >= 200) {
        const oldest = clicks.keys().next().value;
        if (oldest !== undefined) clicks.delete(oldest);
      }
      clicks.set(id, onClick);
      await desktopNotify(id, title, body);
    },
  };
}

let system: NotificationSink | null = null;

/** 这个环境的真实出口：桌面版走 Electron 系统通知，浏览器走 Web Notification。 */
export function systemNotificationSink(): NotificationSink {
  system ??= isDesktop() ? createDesktopSink() : browserSink;
  return system;
}

/** 窗口现在在前台：可见并且有焦点。 */
export function windowInForeground(): boolean {
  return document.visibilityState === 'visible' && document.hasFocus();
}
