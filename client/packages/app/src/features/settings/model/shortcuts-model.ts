import { useMemo } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import {
  SHORTCUTS,
  shortcutText,
  type Shortcut,
  type ShortcutId,
} from '@/lib/keymap';
import { isDesktop, isMac } from '@/lib/platform';
import { useSendKeyMode } from '@/store/prefs';

export interface ShortcutRowItem {
  id: string;
  title: string;
  description?: string;
  keys: string;
}

const SHORTCUT_ENTRIES = Object.entries(SHORTCUTS) as [ShortcutId, Shortcut][];

const GLOBAL_LABELS: Record<ShortcutId, { zh: string; en: string }> = {
  'app.new-session': { zh: '新会话', en: 'New conversation' },
  'app.new-session-desktop': { zh: '新会话', en: 'New conversation' },
  'app.sidebar': { zh: '收起或展开侧栏', en: 'Toggle sidebar' },
  'app.palette': { zh: '命令面板与搜索', en: 'Command palette & search' },
  'app.right-panel': { zh: '展开或收起右侧栏', en: 'Toggle side panel' },
  'app.right-panel-max': {
    zh: '最大化或还原右侧栏',
    en: 'Maximize or restore side panel',
  },
  'app.split-pane': {
    zh: '开启或收起双栏分屏',
    en: 'Toggle split view',
  },
  'app.terminal': {
    zh: '打开或收起工作区终端',
    en: 'Toggle workspace terminal',
  },
  'app.usage': { zh: '打开用量与成本分析', en: 'Open usage & cost analytics' },
  'app.mission-control-urgent': {
    zh: '急跳 Mission Control 待拍板事项',
    en: 'Jump to urgent Mission Control item',
  },
  'app.settings': { zh: '打开设置', en: 'Open settings' },
  'app.shortcuts': { zh: '键盘快捷键', en: 'Keyboard shortcuts' },
  'app.zoom-in': { zh: '放大界面', en: 'Zoom in' },
  'app.zoom-out': { zh: '缩小界面', en: 'Zoom out' },
  'app.zoom-reset': { zh: '恢复界面字号', en: 'Reset zoom' },
};

/**
 * 快捷键单一数据源 Hook（供 `ShortcutsSection` 与 `ShortcutsDialog` 共用）：
 * - 实时跟随 `sendKeyMode` 与中/英双语；
 * - 桌面端自动去重 `app.new-session` 与 `app.new-session-desktop`，杜绝出现两条重复「新会话」。
 */
export function useShortcutGroups(): {
  composerRows: ShortcutRowItem[];
  globalRows: ShortcutRowItem[];
} {
  const { pick } = useI18n();
  const desktop = isDesktop();
  const mac = isMac();
  const sendKeyMode = useSendKeyMode();

  return useMemo(() => {
    const cmdEnter = mac ? '⌘↩' : 'Ctrl+↩';
    const altCmdEnter = mac ? '⌥⌘↩' : 'Ctrl+Alt+↩';

    const sendRows: ShortcutRowItem[] =
      sendKeyMode === 'enter'
        ? [
            {
              id: 'send',
              title: pick({ zh: '发送消息', en: 'Send message' }),
              description: pick({
                zh: '当前为 Enter 发送模式',
                en: 'Active in Enter-to-send mode',
              }),
              keys: '↩',
            },
            {
              id: 'newline',
              title: pick({ zh: '插入换行', en: 'Insert newline' }),
              keys: '⇧↩',
            },
            {
              id: 'reverse-steer-queue',
              title: pick({
                zh: '运行中反转 Steer ↔ Queue',
                en: 'Reverse Steer ↔ Queue while running',
              }),
              description: pick({
                zh: '运行中按此组合键在立即引导与排队之间切换',
                en: 'Toggle between steering immediately and queueing while a run is active',
              }),
              keys: cmdEnter,
            },
          ]
        : [
            {
              id: 'send',
              title: pick({ zh: '发送消息', en: 'Send message' }),
              description: pick({
                zh: '当前为 ⌘Enter 发送模式',
                en: 'Active in ⌘Enter-to-send mode',
              }),
              keys: cmdEnter,
            },
            {
              id: 'newline',
              title: pick({ zh: '插入换行', en: 'Insert newline' }),
              keys: '↩',
            },
            {
              id: 'reverse-steer-queue',
              title: pick({
                zh: '运行中反转 Steer ↔ Queue',
                en: 'Reverse Steer ↔ Queue while running',
              }),
              description: pick({
                zh: '运行中按此组合键在立即引导与排队之间切换',
                en: 'Toggle between steering immediately and queueing while a run is active',
              }),
              keys: altCmdEnter,
            },
          ];

    const composerRows: ShortcutRowItem[] = [
      ...sendRows,
      {
        id: 'history',
        title: pick({
          zh: '浏览已发送消息历史',
          en: 'Browse sent message history',
        }),
        description: pick({
          zh: '输入框为空时按上下方向键回溯',
          en: 'Press Up / Down when the composer is empty',
        }),
        keys: '↑ / ↓',
      },
      {
        id: 'close-settings',
        title: pick({
          zh: '返回应用 / 关闭浮层',
          en: 'Return to app / close overlay',
        }),
        keys: 'Esc',
      },
    ];

    const modPrefix = mac ? '⌘' : 'Ctrl+';
    const extraWorkspaceRows: ShortcutRowItem[] = [
      {
        id: 'nav.back',
        title: pick({ zh: '后退上一视图', en: 'Navigate back' }),
        keys: mac ? '⌘[' : 'Alt+←',
      },
      {
        id: 'nav.forward',
        title: pick({ zh: '前进下一视图', en: 'Navigate forward' }),
        keys: mac ? '⌘]' : 'Alt+→',
      },
      {
        id: 'space.new-tab',
        title: pick({ zh: '新建子会话标签页', en: 'New sub-session tab' }),
        keys: `${modPrefix}T`,
      },
      {
        id: 'space.close-tab',
        title: pick({ zh: '关闭当前标签页', en: 'Close active tab' }),
        keys: `${modPrefix}W`,
      },
      {
        id: 'workspace.select-by-index',
        title: pick({
          zh: '切换侧栏第 1–9 个 Bot 工作区',
          en: 'Select Bot workspace 1–9',
        }),
        keys: `${modPrefix}1–9`,
      },
      {
        id: 'space.switch-tab',
        title: pick({
          zh: '切换当前分屏第 1–9 个标签页',
          en: 'Select tab 1–9 in active pane',
        }),
        keys: mac ? '⌃1–9' : 'Alt+1–9',
      },
      {
        id: 'app.focus-cycle',
        title: pick({
          zh: '跨区域循环切换焦点',
          en: 'Cycle focus across landmarks',
        }),
        keys: 'F6 / ⇧F6',
      },
    ];

    const globalRows: ShortcutRowItem[] = [
      ...SHORTCUT_ENTRIES.filter(([id, shortcut]) => {
        if (shortcut.group !== 'global') return false;
        if (shortcut.desktopOnly && !desktop) return false;
        // 桌面端仅保留 ⌘N（`app.new-session-desktop`），隐藏浏览器回退键 `app.new-session`，彻底消除重复项
        if (desktop && id === 'app.new-session') return false;
        if (!desktop && id === 'app.new-session-desktop') return false;
        return true;
      }).map(([id]) => ({
        id,
        title: pick(GLOBAL_LABELS[id]),
        keys: shortcutText(id, mac),
      })),
      ...extraWorkspaceRows,
    ];

    return { composerRows, globalRows };
  }, [desktop, mac, pick, sendKeyMode]);
}
