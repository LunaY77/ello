import type { LocalizedText } from '@/hooks/use-i18n';

export const SESSIONS_COPY = {
  deleteTitle: (name: string): LocalizedText => ({
    zh: `删除 ${name}`,
    en: `Delete ${name}`,
  }),
  deleteReassignDesc: (name: string, worktrees: number): LocalizedText => ({
    zh:
      worktrees > 0
        ? `彻底删除 ${name}。名下会话、自动化与 ${String(worktrees)} 个工作树将移交给所选 Bot。`
        : `彻底删除 ${name}。名下会话与自动化将移交给所选 Bot。`,
    en:
      worktrees > 0
        ? `Permanently delete ${name}. Sessions, automations, and ${String(worktrees)} worktrees will transfer to the selected bot.`
        : `Permanently delete ${name}. Sessions and automations will transfer to the selected bot.`,
  }),
  deleteOrphanDesc: (name: string): LocalizedText => ({
    zh: `彻底删除 ${name}，不移交资产，历史会话记录将归档保留。`,
    en: `Permanently delete ${name} without transferring assets. Session history will be archived.`,
  }),
  deleteSingleBotDesc: (name: string): LocalizedText => ({
    zh: `当前没有其他活跃 Bot 可接收移交。确认后将彻底删除 ${name}，并归档保留其历史会话记录。`,
    en: `No other active bots are available for transfer. Deleting ${name} will permanently remove this bot and archive its session history.`,
  }),
  deleteReassignLabel: {
    zh: '资产移交目标 Bot',
    en: 'Transfer assets to',
  },
  deleteOrphanOption: {
    zh: '不移交（直接归档历史会话）',
    en: 'Do not transfer (archive session history)',
  },
  deleteConfirmReassign: {
    zh: '确认删除并移交',
    en: 'Delete & transfer',
  },
  deleteConfirmOrphan: {
    zh: '确认彻底删除',
    en: 'Delete permanently',
  },
  deletedReassignToast: (name: string, target: string): LocalizedText => ({
    zh: `已删除 ${name}，资产已移交给 ${target}`,
    en: `Deleted ${name} and transferred assets to ${target}`,
  }),
  deletedOrphanToast: (name: string): LocalizedText => ({
    zh: `已彻底删除 ${name}`,
    en: `Deleted ${name}`,
  }),
  pausedToast: (name: string): LocalizedText => ({
    zh: `已暂停 ${name}`,
    en: `Paused ${name}`,
  }),
  resumedToast: (name: string): LocalizedText => ({
    zh: `已恢复 ${name}`,
    en: `Resumed ${name}`,
  }),
  botMarkedReadToast: (name: string): LocalizedText => ({
    zh: `已将 ${name} 标为已读`,
    en: `Marked ${name} as read`,
  }),
} as const satisfies Record<
  string,
  LocalizedText | ((...args: never[]) => LocalizedText)
>;
