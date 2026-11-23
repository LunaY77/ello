import type { NotificationKind } from '@/store/prefs';

/** 四类通知各自的开关文字：什么时候会通知。 */
export const KIND_TEXT: Record<
  NotificationKind,
  { label: string; hint: string }
> = {
  proactive: {
    label: 'Ello 主动发来的消息',
    hint: 'Ello 通过 App 渠道给你发了消息（比如定时任务的结果）。',
  },
  answer: {
    label: '你在 App 里问的事有了回答',
    hint: '你在 App 里发起的对话，Ello 给出了最终回答。',
  },
  degraded: {
    label: '外壳状态变成需要注意',
    hint: '外壳从正常变成需要注意的那一刻通知一次，正文是原因。',
  },
  approval: {
    label: '有新的审批在等你回答',
    hint: '待回答的审批数增加时通知。外壳还没有审批能力时不会通知。',
  },
};

/** 系统不允许时怎么打开：桌面版在系统设置里，浏览器在地址栏旁的站点设置里。 */
export const DENIED_HOW = {
  desktop:
    '打开「系统设置」→「通知」，在列表里找到 Ello，把“允许通知”打开。改好后回到这里，状态会自动更新。',
  browser:
    '点地址栏左边的站点图标，把这个网站的“通知”改为允许；或者在浏览器的站点设置里改。改好后回到这里，状态会自动更新。',
} as const;

/** 桌面版读不到系统通知开关时的原因。 */
export const NOT_READABLE =
  '桌面版的通知插件不提供系统里通知开关的真实状态，所以 Ello 只能照常发，发不发得出来取决于系统设置。';
