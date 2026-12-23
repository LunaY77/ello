import { pickText, type Locale, type LocalizedText } from './i18n';
import { isMac } from './platform';

/** 主修饰键（macOS ⌘，其他平台 Ctrl）加可选 ⇧ 与一个键。 */
export interface Chord {
  key: string;
  shift?: boolean;
}

export interface Shortcut {
  id: string;
  chord: Chord;
  /** 快捷键对话框与设置页共用的中英双语说明（单一数据源）。 */
  label: LocalizedText;
  group: 'global' | 'composer';
  /** 浏览器保留该组合时只在桌面版绑定。 */
  desktopOnly?: boolean;
}

/** 快捷键展示列表行模型（供设置页 `ShortcutsSection` 与 `ShortcutsDialog` 共享）。 */
export interface ShortcutRowItem {
  id: string;
  title: string;
  description?: string;
  keys: string;
}

/** 输入框发送键模式（避免 `lib/` 反向依赖 `store/prefs`）。 */
export type ShortcutSendKeyMode = 'enter' | 'cmd-enter';

/** 全局快捷键单一双语数据源；tooltip、菜单、设置页与快捷键对话框均由此派生。 */
export const SHORTCUTS = {
  'app.new-session': {
    id: 'app.new-session',
    chord: { key: 'o', shift: true },
    label: { zh: '新会话', en: 'New conversation' },
    group: 'global',
  },
  'app.new-session-desktop': {
    id: 'app.new-session-desktop',
    chord: { key: 'n' },
    label: { zh: '新会话', en: 'New conversation' },
    group: 'global',
    desktopOnly: true,
  },
  'app.sidebar': {
    id: 'app.sidebar',
    chord: { key: 'b' },
    label: { zh: '收起或展开侧栏', en: 'Toggle sidebar' },
    group: 'global',
  },
  'app.palette': {
    id: 'app.palette',
    chord: { key: 'k' },
    label: { zh: '命令面板与搜索', en: 'Command palette & search' },
    group: 'global',
  },
  'app.zoom-all-bots': {
    id: 'app.zoom-all-bots',
    chord: { key: 'h', shift: true },
    label: { zh: '前往所有 Bot 画布', en: 'Go to All Bots canvas' },
    group: 'global',
  },
  'app.zoom-bot-overview': {
    id: 'app.zoom-bot-overview',
    chord: { key: 'l', shift: true },
    label: { zh: '前往当前 Bot 概览', en: 'Go to current Bot overview' },
    group: 'global',
  },
  'app.split-pane': {
    id: 'app.split-pane',
    chord: { key: '\\' },
    label: { zh: '开启或收起双栏分屏', en: 'Toggle split view' },
    group: 'global',
  },
  'app.terminal': {
    id: 'app.terminal',
    chord: { key: 'j' },
    label: { zh: '打开或收起工作区终端', en: 'Toggle workspace terminal' },
    group: 'global',
  },
  'app.usage': {
    id: 'app.usage',
    chord: { key: 'u' },
    label: { zh: '打开用量与成本分析', en: 'Open usage & cost analytics' },
    group: 'global',
  },
  'app.mission-control-urgent': {
    id: 'app.mission-control-urgent',
    chord: { key: 'u', shift: true },
    label: {
      zh: '急跳 Mission Control 待拍板事项',
      en: 'Jump to urgent Mission Control item',
    },
    group: 'global',
  },
  'app.settings': {
    id: 'app.settings',
    chord: { key: ',' },
    label: { zh: '打开设置', en: 'Open settings' },
    group: 'global',
    desktopOnly: true,
  },
  'app.shortcuts': {
    id: 'app.shortcuts',
    chord: { key: '/' },
    label: { zh: '键盘快捷键', en: 'Keyboard shortcuts' },
    group: 'global',
  },
  'app.zoom-in': {
    id: 'app.zoom-in',
    chord: { key: '=' },
    label: { zh: '放大界面', en: 'Zoom in' },
    group: 'global',
    desktopOnly: true,
  },
  'app.zoom-out': {
    id: 'app.zoom-out',
    chord: { key: '-' },
    label: { zh: '缩小界面', en: 'Zoom out' },
    group: 'global',
    desktopOnly: true,
  },
  'app.zoom-reset': {
    id: 'app.zoom-reset',
    chord: { key: '0' },
    label: { zh: '恢复界面字号', en: 'Reset zoom' },
    group: 'global',
    desktopOnly: true,
  },
} as const satisfies Record<string, Shortcut>;

export type ShortcutId = keyof typeof SHORTCUTS;

const SHORTCUT_ENTRIES = Object.entries(SHORTCUTS) as [ShortcutId, Shortcut][];

/** 按语言取快捷键的人类可读名称。 */
export function shortcutLabel(
  id: ShortcutId,
  locale: Locale = 'zh-CN',
): string {
  return pickText(locale, SHORTCUTS[id].label);
}

/**
 * 构造输入框与全局两组双语快捷键列表（单一真相源，供 `ShortcutsSection` 与 `ShortcutsDialog` 共享）：
 * - 实时跟随 `locale`、`sendKeyMode`、`mac` 与 `desktop`；
 * - 桌面端自动去重 `app.new-session` 与 `app.new-session-desktop`，杜绝两条重复「新会话」。
 */
export function buildShortcutGroups(options: {
  locale?: Locale;
  desktop: boolean;
  mac?: boolean;
  sendKeyMode: ShortcutSendKeyMode;
}): {
  composerRows: ShortcutRowItem[];
  globalRows: ShortcutRowItem[];
} {
  const locale = options.locale ?? 'zh-CN';
  const mac = options.mac ?? isMac();
  const { desktop, sendKeyMode } = options;
  const pick = (value: LocalizedText) => pickText(locale, value);

  const cmdEnter = mac ? '⌘↩' : 'Ctrl+↩';
  const altCmdEnter = mac ? '⌥⌘↩' : 'Ctrl+Alt+↩';
  const cmdEnterLabel = mac ? '⌘Enter' : 'Ctrl+Enter';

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
              zh: `当前为 ${cmdEnterLabel} 发送模式`,
              en: `Active in ${cmdEnterLabel}-to-send mode`,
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
      id: 'zoom.out',
      title: pick({
        zh: '向上变焦（会话 → Bot → 所有 Bot）',
        en: 'Zoom out (Session → Bot → All Bots)',
      }),
      keys: mac ? '⌘↑' : 'Alt+↑',
    },
    {
      id: 'zoom.in',
      title: pick({
        zh: '向下变焦（所有 Bot → Bot → 会话）',
        en: 'Zoom in (All Bots → Bot → Session)',
      }),
      keys: mac ? '⌘↓' : 'Alt+↓',
    },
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
    }).map(([id, shortcut]) => ({
      id,
      title: pick(shortcut.label),
      keys: shortcutText(id, mac),
    })),
    ...extraWorkspaceRows,
  ];

  return { composerRows, globalRows };
}

const KEY_NAMES: Record<string, { mac: string; other: string; aria: string }> =
  {
    Enter: { mac: '↩', other: 'Enter', aria: 'Enter' },
    ',': { mac: ',', other: ',', aria: 'Comma' },
    '/': { mac: '/', other: '/', aria: 'Slash' },
    '\\': { mac: '\\', other: '\\', aria: 'Backslash' },
    '=': { mac: '=', other: '=', aria: 'Equal' },
    '-': { mac: '-', other: '-', aria: 'Minus' },
  };

/** tooltip 与对话框中显示的键位：macOS “⌘⇧O”，其他平台 “Ctrl+Shift+O”。 */
export function shortcutText(id: ShortcutId, mac = isMac()): string {
  const chord: Chord = SHORTCUTS[id].chord;
  const name = KEY_NAMES[chord.key];
  const key = name ? (mac ? name.mac : name.other) : chord.key.toUpperCase();
  if (mac) return `⌘${chord.shift ? '⇧' : ''}${key}`;
  return ['Ctrl', ...(chord.shift ? ['Shift'] : []), key].join('+');
}

/** `aria-keyshortcuts` 的值：macOS “Meta+Shift+O”，其他平台 “Control+Shift+O”。 */
export function ariaShortcut(id: ShortcutId, mac = isMac()): string {
  const chord: Chord = SHORTCUTS[id].chord;
  const key = KEY_NAMES[chord.key]?.aria ?? chord.key.toUpperCase();
  return [
    mac ? 'Meta' : 'Control',
    ...(chord.shift ? ['Shift'] : []),
    key,
  ].join('+');
}

/** 只按下主修饰键（可加 ⇧）：macOS 上 metaKey 且无 ctrlKey，其他平台 ctrlKey 且无 metaKey；从不使用 ⌥。 */
export function primaryModifier(
  event: KeyboardEvent | React.KeyboardEvent,
  mac = isMac(),
): boolean {
  if (event.altKey) return false;
  return mac
    ? event.metaKey && !event.ctrlKey
    : event.ctrlKey && !event.metaKey;
}

/**
 * 守卫中文/日文/韩文输入法组合态按键事件（统一覆盖 `isComposing`、`key === 'Process'` 与 `keyCode === 229`），
 * 防止候选词回车、方向键或 Esc 误触发快捷键、弹层选择与提交。
 */
export function isImeComposingKeyEvent(event: {
  readonly isComposing?: boolean;
  readonly key?: string;
  readonly keyCode?: number;
  readonly nativeEvent?: {
    readonly isComposing?: boolean;
    readonly key?: string;
    readonly keyCode?: number;
  };
}): boolean {
  if (event.isComposing || event.nativeEvent?.isComposing) return true;
  if (event.key === 'Process' || event.nativeEvent?.key === 'Process') {
    return true;
  }
  if (event.nativeEvent?.keyCode === 229 || event.keyCode === 229) return true;
  return false;
}

/** 事件是否是该快捷键；忽略组字、长按重复与已处理的事件。 */
export function matches(
  event: KeyboardEvent,
  id: ShortcutId,
  options: { mac?: boolean; desktop: boolean },
): boolean {
  const shortcut: Shortcut = SHORTCUTS[id];
  if (shortcut.desktopOnly && !options.desktop) return false;
  if (isImeComposingKeyEvent(event) || event.repeat || event.defaultPrevented) {
    return false;
  }
  if (!primaryModifier(event, options.mac)) return false;
  if (Boolean(shortcut.chord.shift) !== event.shiftKey) return false;
  const key = event.key.length === 1 ? event.key.toLowerCase() : event.key;
  // ⇧ 改变了字符（⇧/ 为 ?）时按物理键比较。
  return (
    key === shortcut.chord.key || codeKey(event.code) === shortcut.chord.key
  );
}

function codeKey(code: string): string {
  if (code.startsWith('Key')) return code.slice(3).toLowerCase();
  if (code.startsWith('Digit')) return code.slice(5);
  return (
    {
      Slash: '/',
      Backslash: '\\',
      Comma: ',',
      Equal: '=',
      Minus: '-',
      Enter: 'Enter',
    }[code] ?? ''
  );
}
