import type { ITheme } from '@xterm/xterm';

function readToken(
  styles: CSSStyleDeclaration,
  name: string,
): string | undefined {
  const raw = styles.getPropertyValue(name).trim();
  return raw || undefined;
}

/**
 * 运行时从文档根节点读取 Ello 语义 CSS Token 并构造 xterm.js ITheme，
 * 全程零硬编码色值，亮暗与强调色切换自动同步。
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
  const bg = readToken(styles, '--background');
  const fg = readToken(styles, '--foreground');
  const muted = readToken(styles, '--muted-foreground');
  const primary = readToken(styles, '--primary');
  const primaryFg = readToken(styles, '--primary-foreground');
  const accent = readToken(styles, '--accent');
  const success = readToken(styles, '--success');
  const destructive = readToken(styles, '--destructive');
  const link = readToken(styles, '--link');
  const kw = readToken(styles, '--hl-kw');
  const cls = readToken(styles, '--hl-cls');
  const num = readToken(styles, '--hl-num');
  const str = readToken(styles, '--hl-str');

  return {
    background: bg,
    foreground: fg,
    cursor: primary,
    cursorAccent: primaryFg,
    selectionBackground: accent,
    black: fg,
    red: destructive,
    green: success,
    yellow: num,
    blue: link,
    magenta: kw,
    cyan: cls,
    white: fg,
    brightBlack: muted,
    brightRed: destructive,
    brightGreen: str,
    brightYellow: num,
    brightBlue: link,
    brightMagenta: kw,
    brightCyan: cls,
    brightWhite: fg,
  };
}
