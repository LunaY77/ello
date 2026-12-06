import type { ISearchOptions } from '@xterm/addon-search';
import type { ITheme } from '@xterm/xterm';

function readToken(
  styles: CSSStyleDeclaration,
  name: string,
): string | undefined {
  const raw = styles.getPropertyValue(name).trim();
  return raw || undefined;
}

function readFirstToken(
  styles: CSSStyleDeclaration,
  ...names: string[]
): string | undefined {
  for (const name of names) {
    const value = readToken(styles, name);
    if (value) return value;
  }
  return undefined;
}

/**
 * 运行时从文档根节点读取 Ello 语义 `--term-*` CSS Token 并构造 xterm.js ITheme，
 * 全程零硬编码色值，背景对齐右栏 `--card` 且 ANSI `black` / `white` 亮暗清晰分离。
 */
export function resolveXtermTheme(
  root: Element | null = typeof document !== 'undefined'
    ? document.documentElement
    : null,
): ITheme {
  if (!root || typeof getComputedStyle !== 'function') {
    return {};
  }
  const styles = getComputedStyle(root);

  return {
    background: readFirstToken(styles, '--term-bg', '--card', '--background'),
    foreground: readFirstToken(styles, '--term-fg', '--foreground'),
    cursor: readFirstToken(styles, '--term-cursor', '--primary'),
    cursorAccent: readFirstToken(
      styles,
      '--term-cursor-accent',
      '--primary-foreground',
    ),
    selectionBackground: readFirstToken(styles, '--term-selection', '--accent'),
    black: readFirstToken(styles, '--term-black', '--primary'),
    red: readFirstToken(styles, '--term-red', '--destructive'),
    green: readFirstToken(styles, '--term-green', '--success'),
    yellow: readFirstToken(styles, '--term-yellow', '--warning'),
    blue: readFirstToken(styles, '--term-blue', '--link'),
    magenta: readFirstToken(styles, '--term-magenta', '--hl-kw'),
    cyan: readFirstToken(styles, '--term-cyan', '--hl-cls'),
    white: readFirstToken(styles, '--term-white', '--secondary'),
    brightBlack: readFirstToken(
      styles,
      '--term-bright-black',
      '--muted-foreground',
    ),
    brightRed: readFirstToken(styles, '--term-bright-red', '--destructive'),
    brightGreen: readFirstToken(styles, '--term-bright-green', '--hl-str'),
    brightYellow: readFirstToken(styles, '--term-bright-yellow', '--warning'),
    brightBlue: readFirstToken(styles, '--term-bright-blue', '--link'),
    brightMagenta: readFirstToken(styles, '--term-bright-magenta', '--hl-kw'),
    brightCyan: readFirstToken(styles, '--term-bright-cyan', '--hl-cls'),
    brightWhite: readFirstToken(styles, '--term-bright-white', '--background'),
  };
}

/**
 * 运行时从文档根节点读取终端搜索高亮语义 Token，供 `@xterm/addon-search` decorations 使用。
 */
export function resolveXtermSearchDecorations(
  root: Element | null = typeof document !== 'undefined'
    ? document.documentElement
    : null,
): ISearchOptions['decorations'] | undefined {
  if (!root || typeof getComputedStyle !== 'function') {
    return undefined;
  }
  const styles = getComputedStyle(root);
  const matchBackground = readToken(styles, '--term-match-bg');
  const activeMatchBackground = readToken(styles, '--term-match-active-bg');
  const matchOverviewRuler = readFirstToken(
    styles,
    '--term-match-ruler',
    '--warning-dot',
  );
  const activeMatchColorOverviewRuler = readFirstToken(
    styles,
    '--term-match-active-ruler',
    '--warning',
  );
  if (!matchOverviewRuler || !activeMatchColorOverviewRuler) {
    return undefined;
  }
  return {
    matchBackground,
    activeMatchBackground,
    matchOverviewRuler,
    activeMatchColorOverviewRuler,
  };
}
