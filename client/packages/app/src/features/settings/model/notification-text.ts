import type { LocalizedText } from '@/lib/i18n';
import type { NotificationKind } from '@/store/prefs';

/** 四类通知各自的开关文字（双语）：什么时候会通知。 */
export const KIND_TEXT: Record<
  NotificationKind,
  { label: LocalizedText; hint: LocalizedText }
> = {
  proactive: {
    label: { zh: 'Ello 主动发来的消息', en: 'Proactive messages from Ello' },
    hint: {
      zh: 'Ello 通过 App 渠道给你发了消息（比如定时任务的结果）。',
      en: 'Ello sent a message via the app channel (for example, scheduled run output).',
    },
  },
  answer: {
    label: { zh: '你在 App 里问的事有了回答', en: 'Replies to your questions' },
    hint: {
      zh: '你在 App 里发起的对话，Ello 给出了最终回答。',
      en: 'Ello finished replying to a conversation you started in the app.',
    },
  },
  degraded: {
    label: { zh: '服务状态异常', en: 'Service degraded' },
    hint: {
      zh: '服务从正常变成异常的那一刻通知一次，正文是原因。',
      en: 'Notify once with the reason when service health becomes degraded.',
    },
  },
  approval: {
    label: { zh: '有新的待审批请求', en: 'New approval requests' },
    hint: {
      zh: '待审批数增加时通知。当前服务版本不支持此功能时不会通知。',
      en: 'Notify when pending approvals increase (if supported by the server).',
    },
  },
};

/** 系统不允许时怎么打开：桌面版在系统设置里，浏览器在地址栏旁的站点设置里。 */
export const DENIED_HOW: Record<'desktop' | 'browser', LocalizedText> = {
  desktop: {
    zh: '打开「系统设置」→「通知」，在列表里找到 Ello，把“允许通知”打开。改好后回到这里，状态会自动更新。',
    en: 'Enable notifications for Ello in System Settings → Notifications, then return here.',
  },
  browser: {
    zh: '点地址栏左边的站点图标，把这个网站的“通知”改为允许；或者在浏览器的站点设置里改。改好后回到这里，状态会自动更新。',
    en: 'Allow notifications for this site in your browser site settings, then return here.',
  },
};

/** 桌面版读不到系统通知开关时的原因。 */
export const NOT_READABLE: LocalizedText = {
  zh: '桌面版的通知插件不提供系统里通知开关的真实状态，所以 Ello 只能照常发，发不发得出来取决于系统设置。',
  en: 'The desktop notification bridge cannot read OS notification permission directly, so delivery depends on System Settings.',
};
