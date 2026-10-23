import { Chalk, type ChalkInstance } from 'chalk';

export type ThemeName = 'dark' | 'light';

export const THEME_NAMES: readonly ThemeName[] = ['dark', 'light'];

export const TOKENS = [
  'text',
  'muted',
  'border',
  'borderActive',
  'accent',
  'success',
  'warning',
  'error',
  'selection',
  'diffAdded',
  'diffRemoved',
  'diffContext',
  'markdownHeading',
  'markdownCode',
  'markdownLink',
  'markdownQuote',
  'syntaxKeyword',
  'syntaxString',
  'syntaxNumber',
  'syntaxComment',
  'syntaxFunction',
] as const;

export type ThemeToken = (typeof TOKENS)[number];
type Palette = Record<ThemeToken, string>;

const PALETTES: Record<ThemeName, Palette> = {
  // Tokyo Night Storm
  dark: {
    text: '#c0caf5',
    muted: '#565f89',
    border: '#3b4261',
    borderActive: '#7aa2f7',
    accent: '#7dcfff',
    success: '#9ece6a',
    warning: '#e0af68',
    error: '#f7768e',
    selection: '#283457',
    diffAdded: '#9ece6a',
    diffRemoved: '#f7768e',
    diffContext: '#a9b1d6',
    markdownHeading: '#bb9af7',
    markdownCode: '#7dcfff',
    markdownLink: '#7aa2f7',
    markdownQuote: '#9aa5ce',
    syntaxKeyword: '#bb9af7',
    syntaxString: '#9ece6a',
    syntaxNumber: '#ff9e64',
    syntaxComment: '#565f89',
    syntaxFunction: '#7aa2f7',
  },
  // GitHub Light
  light: {
    text: '#1f2328',
    muted: '#656d76',
    border: '#d0d7de',
    borderActive: '#0969da',
    accent: '#0550ae',
    success: '#1a7f37',
    warning: '#9a6700',
    error: '#cf222e',
    selection: '#ddf4ff',
    diffAdded: '#1a7f37',
    diffRemoved: '#cf222e',
    diffContext: '#57606a',
    markdownHeading: '#8250df',
    markdownCode: '#0550ae',
    markdownLink: '#0969da',
    markdownQuote: '#57606a',
    syntaxKeyword: '#cf222e',
    syntaxString: '#0a3069',
    syntaxNumber: '#0550ae',
    syntaxComment: '#6e7781',
    syntaxFunction: '#8250df',
  },
};

type Paint = (text: string) => string;

/** 主题：每个 token 一个着色函数，另有选中底色与 SGR 样式。组件与渲染函数只经它取色。 */
export interface Theme extends Record<ThemeToken, Paint> {
  readonly name: ThemeName;
  /** 列表选中项的底色。 */
  readonly selected: Paint;
  readonly bold: Paint;
  readonly italic: Paint;
  readonly underline: Paint;
  readonly strikethrough: Paint;
  readonly inverse: Paint;
}

/** 由内置调色板构造主题；`chalk` 缺省按终端探测色彩级别（遵循 NO_COLOR、FORCE_COLOR）。 */
export function createTheme(
  name: ThemeName,
  chalk: ChalkInstance = new Chalk(),
): Theme {
  const palette = PALETTES[name];
  const paints = {} as Record<ThemeToken, Paint>;
  for (const token of TOKENS) paints[token] = chalk.hex(palette[token]);
  return {
    ...paints,
    name,
    selected: chalk.bgHex(palette.selection),
    bold: chalk.bold,
    italic: chalk.italic,
    underline: chalk.underline,
    strikethrough: chalk.strikethrough,
    inverse: chalk.inverse,
  };
}

/** 无色主题：测试与快照用，所有样式都是恒等函数。 */
export function plainTheme(name: ThemeName = 'dark'): Theme {
  return createTheme(name, new Chalk({ level: 0 }));
}
