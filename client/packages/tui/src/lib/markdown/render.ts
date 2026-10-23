// Terminal Markdown rendering, ported from pi (packages/tui/src/components/markdown.ts).
// Copyright (c) 2025 Mario Zechner. MIT License: https://github.com/badlogic/pi-mono/blob/main/LICENSE
// Changes for Ello: string-width based wrapping, theme tokens, list bullets by depth, task boxes,
// table fallback to "header: value" rows, no LaTeX or OSC 8 links, remend for streamed tails.
import { highlight, supportsLanguage } from 'cli-highlight';
import { Marked, Tokenizer, type Token, type Tokens } from 'marked';
import remend from 'remend';

import { width as visibleWidth, wrapAnsi } from '@/lib/text/ansi';
import type { Theme } from '@/lib/theme/tokens';

const STRICT_STRIKETHROUGH =
  /^(~~)(?=[^\s~])((?:\\.|[^\\])*?(?:\\.|[^\s~\\]))\1(?=[^~]|$)/;

/** 只有 `~~x~~` 是删除线，单个 `~` 保持原样。 */
class StrictStrikethroughTokenizer extends Tokenizer {
  override del(src: string): Tokens.Del | undefined {
    const match = STRICT_STRIKETHROUGH.exec(src);
    if (!match) return undefined;
    const text = match[2]!;
    return {
      type: 'del',
      raw: match[0],
      text,
      tokens: this.lexer.inlineTokens(text),
    };
  }
}

const parser = new Marked();
parser.setOptions({ tokenizer: new StrictStrikethroughTokenizer() });

export interface RenderOptions {
  /** 流式尾部：先经 remend 补全未闭合的行内语法，并裁掉只到达一半的代码块收尾围栏。 */
  streaming?: boolean;
}

/** 顶层 token：渐进提交以它为单位切分稳定前缀。 */
export function lexBlocks(text: string): Token[] {
  return parser.lexer(text);
}

/** 渲染为带 ANSI 样式、已按宽度折行的行。 */
export function renderMarkdown(
  text: string,
  columns: number,
  theme: Theme,
  options: RenderOptions = {},
): string[] {
  if (!text.trim()) return [];
  const source = options.streaming
    ? remend(text, { linkMode: 'text-only' })
    : text;
  const tokens = parser.lexer(source.replace(/\t/g, '    '));
  if (options.streaming) trimPartialClosingFences(tokens);
  const renderer = new Renderer(theme);
  const lines: string[] = [];
  tokens.forEach((token, index) =>
    lines.push(...renderer.block(token, columns, tokens[index + 1]?.type)),
  );
  while (lines.length && lines[lines.length - 1] === '') lines.pop();
  return lines.flatMap((line) => wrapAnsi(line, columns));
}

/** 流式尾部的代码块收尾围栏只到达一半时裁掉它，避免代码块收缩闪烁。 */
function trimPartialClosingFences(tokens: Token[]): void {
  const token = tokens[tokens.length - 1];
  if (token?.type === 'list')
    return trimPartialClosingFences(
      (token as Tokens.List).items.at(-1)?.tokens ?? [],
    );
  if (token?.type === 'blockquote')
    return trimPartialClosingFences((token as Tokens.Blockquote).tokens ?? []);
  if (token?.type !== 'code') return;
  const marker = /^(`{3,}|~{3,})/.exec(token.raw)?.[1];
  const last = token.raw.split('\n').pop();
  if (
    !marker ||
    !last ||
    last.length >= marker.length ||
    last !== marker[0]!.repeat(last.length)
  )
    return;
  (token as Tokens.Code).text = (token as Tokens.Code).text
    .slice(0, -last.length)
    .replace(/\n$/, '');
}

const BULLETS = ['•', '◦', '▪'];

class Renderer {
  constructor(private readonly theme: Theme) {}

  block(token: Token, columns: number, next?: string): string[] {
    const theme = this.theme;
    const spacer = next && next !== 'space' ? [''] : [];
    switch (token.type) {
      case 'heading': {
        const heading = token as Tokens.Heading;
        const style =
          heading.depth === 1
            ? (s: string) => theme.bold(theme.underline(s))
            : heading.depth === 2
              ? (s: string) => theme.bold(theme.markdownHeading(s))
              : (s: string) => theme.bold(s);
        return [this.inline(heading.tokens, style), ...spacer];
      }
      case 'paragraph':
        return [
          this.inline((token as Tokens.Paragraph).tokens),
          ...(next && next !== 'list' && next !== 'space' ? [''] : []),
        ];
      case 'text': {
        const text = token as Tokens.Text;
        return [text.tokens ? this.inline(text.tokens) : text.text];
      }
      case 'code':
        return [...this.code(token as Tokens.Code), ...spacer];
      case 'list':
        return this.list(token as Tokens.List, 0, columns);
      case 'table':
        return [...this.table(token as Tokens.Table, columns), ...spacer];
      case 'blockquote': {
        const inner: string[] = [];
        const children = (token as Tokens.Blockquote).tokens ?? [];
        children.forEach((child, index) =>
          inner.push(
            ...this.block(
              child,
              Math.max(1, columns - 2),
              children[index + 1]?.type,
            ),
          ),
        );
        while (inner.length && inner[inner.length - 1] === '') inner.pop();
        const lines = inner.flatMap((line) =>
          wrapAnsi(theme.markdownQuote(line), Math.max(1, columns - 2)),
        );
        return [...lines.map((line) => theme.muted('│ ') + line), ...spacer];
      }
      case 'hr':
        return [theme.muted('─'.repeat(Math.min(columns, 80))), ...spacer];
      case 'html':
        return [(token as Tokens.HTML).raw.trim()];
      case 'space':
        return [''];
      default:
        return 'text' in token && typeof token.text === 'string'
          ? [token.text]
          : [];
    }
  }

  inline(
    tokens: readonly Token[] | undefined,
    style: (s: string) => string = (s) => s,
  ): string {
    const theme = this.theme;
    let out = '';
    for (const token of tokens ?? []) {
      switch (token.type) {
        case 'text': {
          const text = token as Tokens.Text;
          out += text.tokens?.length
            ? this.inline(text.tokens, style)
            : style(text.text);
          break;
        }
        case 'escape':
          out += style((token as Tokens.Escape).text);
          break;
        case 'strong':
          out += theme.bold(
            this.inline((token as Tokens.Strong).tokens, style),
          );
          break;
        case 'em':
          out += theme.italic(this.inline((token as Tokens.Em).tokens, style));
          break;
        case 'del':
          out += theme.strikethrough(
            this.inline((token as Tokens.Del).tokens, style),
          );
          break;
        case 'codespan':
          out += theme.markdownCode((token as Tokens.Codespan).text);
          break;
        case 'link': {
          const link = token as Tokens.Link;
          const label = theme.markdownLink(
            theme.underline(this.inline(link.tokens)),
          );
          const href = link.href.startsWith('mailto:')
            ? link.href.slice(7)
            : link.href;
          out +=
            link.text === link.href || link.text === href
              ? label
              : label + theme.muted(` (${link.href})`);
          break;
        }
        case 'image':
          out += theme.muted(`[image: ${(token as Tokens.Image).text}]`);
          break;
        case 'br':
          out += '\n';
          break;
        case 'html':
          out += style((token as Tokens.HTML).raw);
          break;
        default:
          if ('text' in token && typeof token.text === 'string')
            out += style(token.text);
      }
    }
    return out;
  }

  private code(token: Tokens.Code): string[] {
    const theme = this.theme;
    const fence = theme.muted('```' + (token.lang ?? ''));
    return [
      fence,
      ...this.highlight(token.text, token.lang).map((line) => `  ${line}`),
      theme.muted('```'),
    ];
  }

  private highlight(code: string, lang: string | undefined): string[] {
    const theme = this.theme;
    const plain = () =>
      code.split('\n').map((line) => theme.markdownCode(line));
    const language = lang?.trim().split(/\s+/)[0];
    if (!language || !supportsLanguage(language)) return plain();
    try {
      const highlighted = highlight(code, {
        language,
        ignoreIllegals: true,
        theme: {
          keyword: theme.syntaxKeyword,
          built_in: theme.syntaxKeyword,
          literal: theme.syntaxNumber,
          number: theme.syntaxNumber,
          string: theme.syntaxString,
          regexp: theme.syntaxString,
          comment: theme.syntaxComment,
          doctag: theme.syntaxComment,
          function: theme.syntaxFunction,
          title: theme.syntaxFunction,
          section: theme.syntaxFunction,
          type: theme.syntaxKeyword,
          default: theme.text,
        },
      });
      return highlighted.split('\n');
    } catch {
      return plain();
    }
  }

  private list(token: Tokens.List, depth: number, columns: number): string[] {
    const theme = this.theme;
    const lines: string[] = [];
    const indent = '  '.repeat(depth);
    const start = typeof token.start === 'number' ? token.start : 1;
    token.items.forEach((item, index) => {
      const ordered = /^ {0,3}(\d{1,9}[.)])/.exec(item.raw)?.[1];
      let marker = token.ordered
        ? `${ordered ?? `${start + index}.`} `
        : `${BULLETS[depth % BULLETS.length]} `;
      if (item.task) marker += item.checked ? '☑ ' : '☐ ';
      const first = indent + theme.muted(marker);
      const rest = indent + ' '.repeat(visibleWidth(marker));
      const itemColumns = Math.max(1, columns - visibleWidth(first));
      let started = false;
      for (const child of item.tokens) {
        if (child.type === 'list') {
          lines.push(...this.list(child as Tokens.List, depth + 1, columns));
          started = true;
          continue;
        }
        if (child.type === 'checkbox') continue;
        for (const line of this.block(child, itemColumns)) {
          for (const wrapped of wrapAnsi(line, itemColumns)) {
            lines.push((started ? rest : first) + wrapped);
            started = true;
          }
        }
      }
      if (!started) lines.push(first);
      if (token.loose && index < token.items.length - 1) lines.push('');
    });
    return lines;
  }

  private table(token: Tokens.Table, columns: number): string[] {
    const theme = this.theme;
    const count = token.header.length;
    if (!count) return [];
    const header = token.header.map((cell) => this.inline(cell.tokens));
    const rows = token.rows.map((row) =>
      row.map((cell) => this.inline(cell.tokens)),
    );
    const overhead = 3 * count + 1;
    const available = columns - overhead;
    const longestWord = (text: string) =>
      Math.max(
        1,
        ...text.split(/\s+/).map((word) => Math.min(30, visibleWidth(word))),
      );
    const natural = header.map((cell, i) =>
      Math.max(
        visibleWidth(cell),
        ...rows.map((row) => visibleWidth(row[i] ?? '')),
      ),
    );
    const minimum = header.map((cell, i) =>
      Math.max(
        longestWord(cell),
        ...rows.map((row) => longestWord(row[i] ?? '')),
      ),
    );
    if (available < minimum.reduce((a, b) => a + b, 0)) {
      // 一列也放不下：每行 `表头: 值`
      const out: string[] = [];
      rows.forEach((row, r) => {
        if (r > 0) out.push('');
        header.forEach((cell, i) =>
          out.push(`${theme.bold(cell)}: ${row[i] ?? ''}`),
        );
      });
      return out;
    }
    let widths = natural;
    if (natural.reduce((a, b) => a + b, 0) > available) {
      const extra = available - minimum.reduce((a, b) => a + b, 0);
      const potential = natural.reduce(
        (total, w, i) => total + (w - minimum[i]!),
        0,
      );
      widths = minimum.map(
        (min, i) =>
          min +
          (potential > 0
            ? Math.floor(((natural[i]! - min) / potential) * extra)
            : 0),
      );
      let left = available - widths.reduce((a, b) => a + b, 0);
      for (let i = 0; left > 0 && i < count; i = (i + 1) % count) {
        if (widths[i]! < natural[i]!) {
          widths[i]! += 1;
          left -= 1;
        } else if (widths.every((w, j) => w >= natural[j]!)) break;
      }
    }
    const border = (left: string, mid: string, right: string) =>
      theme.muted(
        left + widths.map((w) => '─'.repeat(w + 2)).join(mid) + right,
      );
    const row = (cells: string[], bold: boolean) => {
      const wrapped = cells.map((cell, i) => wrapAnsi(cell, widths[i]!));
      const height = Math.max(...wrapped.map((lines) => lines.length));
      const out: string[] = [];
      for (let line = 0; line < height; line++) {
        const parts = wrapped.map((lines, i) => {
          const text = lines[line] ?? '';
          const padded =
            text + ' '.repeat(Math.max(0, widths[i]! - visibleWidth(text)));
          return bold ? theme.bold(padded) : padded;
        });
        out.push(
          theme.muted('│ ') +
            parts.join(theme.muted(' │ ')) +
            theme.muted(' │'),
        );
      }
      return out;
    };
    const out = [
      border('┌', '┬', '┐'),
      ...row(header, true),
      border('├', '┼', '┤'),
    ];
    rows.forEach((cells, index) => {
      out.push(
        ...row(
          header.map((_, i) => cells[i] ?? ''),
          false,
        ),
      );
      if (index < rows.length - 1) out.push(border('├', '┼', '┤'));
    });
    out.push(border('└', '┴', '┘'));
    return out;
  }
}
