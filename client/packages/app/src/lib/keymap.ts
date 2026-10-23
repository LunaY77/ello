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
  group: 'global' | 'composer' | 'palette';
  /** 浏览器保留该组合时只在桌面版绑定。 */
  desktopOnly?: boolean;
}

/** 全局快捷键；键位不放在任何注册表的条目中，面板与菜单只显示文本。 */
export const SHORTCUTS = {
  'app.palette': {
    id: 'app.palette',
    chord: { key: 'j' },
    label: '打开或关闭命令面板',
    group: 'global',
  },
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
  'composer.queue': {
    id: 'composer.queue',
    chord: { key: 'Enter' },
    label: '运行中排队（本轮结束后交付）',
    group: 'composer',
  },
} as const satisfies Record<string, Shortcut>;

export type ShortcutId = keyof typeof SHORTCUTS;

/** 不带修饰键的按键说明（快捷键对话框）。 */
export const PLAIN_KEYS: readonly {
  keys: string;
  label: string;
  group: Shortcut['group'];
}[] = [
  { keys: '↩', label: '空闲时发送；运行中追加', group: 'composer' },
  { keys: '⇧↩', label: '换行', group: 'composer' },
  { keys: '↑ / ↓', label: '输入框为空时浏览已发送的消息', group: 'composer' },
  { keys: 'esc', label: '关闭浮层；运行中中断', group: 'composer' },
  {
    keys: '/  @  $  !',
    label: '命令、文件、skill、shell 命令',
    group: 'composer',
  },
  { keys: '↑ / ↓', label: '移动高亮', group: 'palette' },
  { keys: '↩', label: '打开或进入子页', group: 'palette' },
  { keys: '⌫', label: '输入框为空时返回上一页', group: 'palette' },
];

const KEY_NAMES: Record<string, { mac: string; other: string; aria: string }> =
  {
    Enter: { mac: '↩', other: 'Enter', aria: 'Enter' },
    ',': { mac: ',', other: ',', aria: 'Comma' },
    '/': { mac: '/', other: '/', aria: 'Slash' },
    '=': { mac: '=', other: '=', aria: 'Equal' },
    '-': { mac: '-', other: '-', aria: 'Minus' },
  };

/** tooltip、面板与对话框中显示的键位：macOS “⌘⇧O”，其他平台 “Ctrl+Shift+O”。 */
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
    { Slash: '/', Comma: ',', Equal: '=', Minus: '-', Enter: 'Enter' }[code] ??
    ''
  );
}
