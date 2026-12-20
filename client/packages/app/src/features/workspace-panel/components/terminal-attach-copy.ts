import type { LocalizedText } from '@/lib/i18n';

/**
 * 本地双语文案：Agent 附着终端关闭确认与视图解绑动作（严禁触碰共享 `lib/i18n/messages.ts`）。
 */
export const TERMINAL_ATTACH_COPY = {
  closeAttachedBtn: {
    zh: '关闭或停止附着终端',
    en: 'Close or stop attached terminal',
  },
  closeAttachedTitle: {
    zh: '关闭已附着的后台终端？',
    en: 'Close attached terminal?',
  },
  closeAttachedDesc: {
    zh: '可以选择仅关闭当前终端视图（后台服务继续运行），或一并停止后台进程。',
    en: 'You can close only this view while keeping the background process running, or stop the process as well.',
  },
  closeViewOnly: {
    zh: '仅关闭视图',
    en: 'Close view only',
  },
  stopAndClose: {
    zh: '停止进程并关闭',
    en: 'Stop process & close',
  },
  attachedEndedBanner: {
    zh: '原附着终端会话已结束或不存在',
    en: 'Original attached terminal session has ended',
  },
  openNewWorktreeTerminal: {
    zh: '新建工作树终端',
    en: 'New worktree terminal',
  },
  closeEndedTab: {
    zh: '关闭标签',
    en: 'Close tab',
  },
} as const satisfies Record<string, LocalizedText>;
