export type TerminalShellMode = 'system' | 'custom';
export type TerminalShellArgsMode = 'login' | 'custom';
export type TerminalFontPreset =
  'sf-mono' | 'jetbrains-mono' | 'menlo' | 'fira-code' | 'custom';
export type TerminalLineHeight = 1.25 | 1.45 | 1.65;
export type TerminalCursorStyle = 'bar' | 'block' | 'underline';
export type TerminalMacOptionAsMeta = 'off' | 'left' | 'both';
export type TerminalRendererMode = 'auto' | 'webgl' | 'dom';

export const TERMINAL_FONT_SIZE = { min: 11, max: 18, default: 13 } as const;
export const TERMINAL_LINE_HEIGHTS: readonly TerminalLineHeight[] = [
  1.25, 1.45, 1.65,
];
export const TERMINAL_SCROLLBACK = {
  min: 500,
  max: 50_000,
  default: 5000,
  presets: [1000, 5000, 10_000] as const,
} as const;

export const TERMINAL_FONT_STACKS: Record<
  Exclude<TerminalFontPreset, 'custom'>,
  string
> = {
  'sf-mono':
    'ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace',
  'jetbrains-mono': '"JetBrains Mono", "SF Mono", ui-monospace, monospace',
  menlo: 'Menlo, "SF Mono", Monaco, ui-monospace, monospace',
  'fira-code': '"Fira Code", "SF Mono", ui-monospace, monospace',
};

export interface TerminalPrefs {
  shellMode: TerminalShellMode;
  customShellPath: string;
  shellArgsMode: TerminalShellArgsMode;
  customShellArgs: string;
  fontFamily: TerminalFontPreset;
  customFontFamily: string;
  fontSize: number;
  lineHeight: TerminalLineHeight;
  cursorStyle: TerminalCursorStyle;
  cursorBlink: boolean;
  scrollOnUserInput: boolean;
  copyOnSelect: boolean;
  rightClickPaste: boolean;
  macOptionAsMeta: TerminalMacOptionAsMeta;
  renderer: TerminalRendererMode;
  drawBoldTextInBrightColors: boolean;
  scrollback: number;
}

export interface PrefsTerminalState {
  terminal: TerminalPrefs;
}

export const DEFAULT_TERMINAL_PREFS: TerminalPrefs = {
  shellMode: 'system',
  customShellPath: '/bin/zsh',
  shellArgsMode: 'login',
  customShellArgs: '',
  fontFamily: 'sf-mono',
  customFontFamily: '',
  fontSize: TERMINAL_FONT_SIZE.default,
  lineHeight: 1.45,
  cursorStyle: 'block',
  cursorBlink: true,
  scrollOnUserInput: true,
  copyOnSelect: false,
  rightClickPaste: false,
  macOptionAsMeta: 'left',
  renderer: 'auto',
  drawBoldTextInBrightColors: true,
  scrollback: TERMINAL_SCROLLBACK.default,
};

export const initialTerminalState: PrefsTerminalState = {
  terminal: { ...DEFAULT_TERMINAL_PREFS },
};

/** 解析最终传入 xterm.js 与预览卡的等宽字体栈。 */
export function resolveTerminalFontFamily(prefs: TerminalPrefs): string {
  if (prefs.fontFamily === 'custom') {
    const custom = prefs.customFontFamily.trim();
    if (custom.length > 0) {
      return `${custom}, ui-monospace, monospace`;
    }
    return TERMINAL_FONT_STACKS['sf-mono'];
  }
  return TERMINAL_FONT_STACKS[prefs.fontFamily];
}

export type CustomShellPathError = 'empty' | 'whitespace' | null;

/** 校验自定义 Shell 路径：非空且不包含非法空白字符。 */
export function validateCustomShellPath(path: string): CustomShellPathError {
  if (path.trim().length === 0) return 'empty';
  if (/\s/.test(path)) return 'whitespace';
  return null;
}
