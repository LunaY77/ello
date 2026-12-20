import { isMac } from './platform';

/** 主修饰键（macOS ⌘，其他平台 Ctrl）加可选 ⇧ 与一个键。 */
export interface Chord {
  key: string;
  shift?: boolean;
}

export interface Shortcut {
  id: string;
  chord: Chord;
  /** 快捷键对话框中的说明。 */
  label: string;
  group: 'global' | 'composer';
  /** 浏览器保留该组合时只在桌面版绑定。 */
  desktopOnly?: boolean;
}

/** 全局快捷键；tooltip、菜单与快捷键对话框只显示这里的文本。 */
export const SHORTCUTS = {
  'app.new-session': {
    id: 'app.new-session',
    chord: { key: 'o', shift: true },
    label: '新会话',
    group: 'global',
  },
  'app.new-session-desktop': {
    id: 'app.new-session-desktop',
    chord: { key: 'n' },
    label: '新会话',
    group: 'global',
    desktopOnly: true,
  },
  'app.sidebar': {
    id: 'app.sidebar',
    chord: { key: 'b' },
    label: '收起或展开侧栏',
    group: 'global',
  },
  'app.palette': {
    id: 'app.palette',
    chord: { key: 'k' },
    label: '命令面板与搜索',
    group: 'global',
  },
  'app.right-panel': {
    id: 'app.right-panel',
    chord: { key: 'l' },
    label: '展开或收起右侧栏',
    group: 'global',
  },
  'app.right-panel-max': {
    id: 'app.right-panel-max',
    chord: { key: 'm', shift: true },
    label: '最大化或还原右侧栏',
    group: 'global',
  },
  'app.split-pane': {
    id: 'app.split-pane',
    chord: { key: '\\' },
    label: '开启或收起双栏分屏',
    group: 'global',
  },
  'app.terminal': {
    id: 'app.terminal',
    chord: { key: 'j' },
    label: '打开或收起工作区终端',
    group: 'global',
  },
  'app.usage': {
    id: 'app.usage',
    chord: { key: 'u' },
    label: '打开用量与成本分析',
    group: 'global',
  },
  'app.mission-control-urgent': {
    id: 'app.mission-control-urgent',
    chord: { key: 'u', shift: true },
    label: '急跳 Mission Control 待拍板事项',
    group: 'global',
  },
  'app.settings': {
    id: 'app.settings',
    chord: { key: ',' },
    label: '打开设置',
    group: 'global',
    desktopOnly: true,
  },
  'app.shortcuts': {
    id: 'app.shortcuts',
    chord: { key: '/' },
    label: '键盘快捷键',
    group: 'global',
  },
  'app.zoom-in': {
    id: 'app.zoom-in',
    chord: { key: '=' },
    label: '放大界面',
    group: 'global',
    desktopOnly: true,
  },
  'app.zoom-out': {
    id: 'app.zoom-out',
    chord: { key: '-' },
    label: '缩小界面',
    group: 'global',
    desktopOnly: true,
  },
  'app.zoom-reset': {
    id: 'app.zoom-reset',
    chord: { key: '0' },
    label: '恢复界面字号',
    group: 'global',
    desktopOnly: true,
  },
} as const satisfies Record<string, Shortcut>;

export type ShortcutId = keyof typeof SHORTCUTS;

/** 不带修饰键的按键说明（快捷键对话框）。 */
export const PLAIN_KEYS: readonly {
  keys: string;
  label: string;
  group: Shortcut['group'];
}[] = [
  {
    keys: '↩',
    label: '发送（运行中也可以发，会并入当前运行）',
    group: 'composer',
  },
  { keys: '⇧↩', label: '换行', group: 'composer' },
  { keys: '↑ / ↓', label: '输入框为空时浏览已发送的消息', group: 'composer' },
];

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

/** 事件是否是该快捷键；忽略组字、长按重复与已处理的事件。 */
export function matches(
  event: KeyboardEvent,
  id: ShortcutId,
  options: { mac?: boolean; desktop: boolean },
): boolean {
  const shortcut: Shortcut = SHORTCUTS[id];
  if (shortcut.desktopOnly && !options.desktop) return false;
  if (event.isComposing || event.repeat || event.defaultPrevented) return false;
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
