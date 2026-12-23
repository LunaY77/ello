/**
 * 「一叠（Deck）」右栏只读原话窗口专用轻量安全 Markdown 纯 AST 解析器：
 * - 零 HTML 拼接、零 `dangerouslySetInnerHTML`，输出纯结构化块级/行内节点供 React 安全渲染；
 * - 覆盖 `#`–`######` 标题、普通段落、无序/有序列表、引用块、围栏代码块、紧凑 GFM 表格与行内加粗/代码（支持加粗内嵌行内代码）；
 * - 健壮性铁律：全程 $O(N)$ 线性扫描消除回溯型 ReDoS；绝不静默丢弃 `####` 四级标题、`#tag` 标签行、
 *   非表格普通 `|` 文本行或未闭合围栏代码块，仅在合法 `^#{1,6}\s+\S` 标题与合法带分隔行（`|---|`）的表格处断段。
 */

export type DeckMarkdownInlineNode =
  | { type: 'text'; value: string }
  | { type: 'strong'; children: DeckMarkdownInlineNode[] }
  | { type: 'code'; value: string };

export type DeckMarkdownTableAlignment = 'left' | 'center' | 'right';

export type DeckMarkdownHeadingLevel = 1 | 2 | 3 | 4 | 5 | 6;

export type DeckMarkdownBlock =
  | {
      type: 'heading';
      level: DeckMarkdownHeadingLevel;
      inlines: DeckMarkdownInlineNode[];
    }
  | {
      type: 'paragraph';
      lines: DeckMarkdownInlineNode[][];
    }
  | {
      type: 'list';
      ordered: boolean;
      items: DeckMarkdownInlineNode[][];
    }
  | {
      type: 'blockquote';
      lines: DeckMarkdownInlineNode[][];
    }
  | {
      type: 'code';
      lang: string;
      code: string;
    }
  | {
      type: 'table';
      headers: DeckMarkdownInlineNode[][];
      alignments: readonly DeckMarkdownTableAlignment[];
      rows: DeckMarkdownInlineNode[][][];
    };

const FENCE_OPEN_RE = /^\s*(`{3,}|~{3,})(.*)$/;
const ATX_HEADING_RE = /^\s*(#{1,6})\s+(\S.*)$/;
const BLOCKQUOTE_RE = /^\s*>\s?(.*)$/;
const UNORDERED_LIST_RE = /^\s*[-*+]\s+(\S.*)$/;
const ORDERED_LIST_RE = /^\s*\d+[.)]\s+(\S.*)$/;
const TABLE_SEPARATOR_CELL_RE = /^:?-{1,}:?$/;

function toHeadingLevel(count: number): DeckMarkdownHeadingLevel {
  if (count <= 1) return 1;
  if (count === 2) return 2;
  if (count === 3) return 3;
  if (count === 4) return 4;
  if (count === 5) return 5;
  return 6;
}

function isWhitespaceChar(ch: string | undefined): boolean {
  return ch !== undefined && ch.trim().length === 0;
}

/**
 * 纯线性 $O(N)$ 反向扫描剥离 ATX 标题尾部可选的 ` ###` 闭合井号：
 * - 彻底杜绝 `\s+#+\s*$` 在超长尾随空白行上的 $O(N^2)$ 正则回溯；
 * - 仅当尾部 `#` 前紧邻空白字符时剥离，保留 `### C#` 中的有效 `#`。
 */
function stripTrailingAtxHashes(raw: string): string {
  let end = raw.length;
  while (end > 0 && isWhitespaceChar(raw[end - 1])) {
    end -= 1;
  }
  let hashStart = end;
  while (hashStart > 0 && raw[hashStart - 1] === '#') {
    hashStart -= 1;
  }
  if (
    hashStart < end &&
    hashStart > 0 &&
    isWhitespaceChar(raw[hashStart - 1])
  ) {
    let trimmedEnd = hashStart;
    while (trimmedEnd > 0 && isWhitespaceChar(raw[trimmedEnd - 1])) {
      trimmedEnd -= 1;
    }
    return raw.slice(0, trimmedEnd).trimStart();
  }
  return raw.slice(0, end).trimStart();
}

/** 识别合法围栏代码块起始行（反引号围栏的 info string 不允许含反引号，防止误把单行内联代码当围栏）。 */
function matchFenceOpen(
  line: string,
): { char: '`' | '~'; length: number; lang: string } | null {
  const match = FENCE_OPEN_RE.exec(line);
  if (!match?.[1]) return null;
  const marker = match[1];
  const info = (match[2] ?? '').trim();
  const char: '`' | '~' = marker.startsWith('~') ? '~' : '`';
  if (char === '`' && info.includes('`')) {
    return null;
  }
  const lang = info.split(/\s+/)[0] ?? '';
  return { char, length: marker.length, lang };
}

/** 识别与当前开启围栏字符相同、长度不少于开启长度且无多余正文的闭合围栏行。 */
function isMatchingFenceClose(
  line: string,
  char: '`' | '~',
  minLength: number,
): boolean {
  const trimmed = line.trim();
  if (trimmed.length < minLength) return false;
  for (let i = 0; i < trimmed.length; i += 1) {
    if (trimmed[i] !== char) return false;
  }
  return true;
}

/** 仅接受符合 `^#{1,6}\s+\S` 的合法 ATX 标题，保留 `### C#` 中有效符号并拒绝 `#tag` / 空标题。 */
function matchHeadingLine(
  line: string,
): { level: DeckMarkdownHeadingLevel; text: string } | null {
  const match = ATX_HEADING_RE.exec(line);
  if (!match?.[1] || !match[2]) return null;
  const cleaned = stripTrailingAtxHashes(match[2]);
  if (cleaned.length === 0) return null;
  return {
    level: toHeadingLevel(match[1].length),
    text: cleaned,
  };
}

/**
 * 切分 Markdown 表格行单元格：
 * - 跳过转义竖线 `\|` 与行内反引号代码段内的 `|`，避免破坏 `` `a | b` `` 代码片段；
 * - 可选剥离首尾单根外框竖线。
 */
function splitTableRowCells(line: string): string[] | null {
  const trimmed = line.trim();
  if (!trimmed.includes('|')) return null;

  const hasLeadingPipe = trimmed.startsWith('|');
  const hasTrailingPipe =
    trimmed.endsWith('|') && !trimmed.endsWith('\\|') && trimmed.length > 1;
  const inner = trimmed.slice(
    hasLeadingPipe ? 1 : 0,
    hasTrailingPipe ? trimmed.length - 1 : trimmed.length,
  );

  const cells: string[] = [];
  let current = '';
  let inCode = false;

  for (let i = 0; i < inner.length; i += 1) {
    const ch = inner[i];
    if (ch === '\\' && inner[i + 1] === '|') {
      current += '|';
      i += 1;
      continue;
    }
    if (ch === '`') {
      inCode = !inCode;
      current += ch;
      continue;
    }
    if (ch === '|' && !inCode) {
      cells.push(current.trim());
      current = '';
      continue;
    }
    current += ch ?? '';
  }
  cells.push(current.trim());

  if (cells.length === 0) return null;
  // 单列表格必须同时具备首尾 `|`，避免把普通单竖线文本误判为表格。
  if (cells.length === 1 && !(hasLeadingPipe && hasTrailingPipe)) {
    return null;
  }
  return cells;
}

/** 解析 GFM 表格分隔行（如 `| --- | :---: | ---: |`），非合法分隔行一律返回 `null`。 */
function parseTableSeparatorRow(
  line: string,
): DeckMarkdownTableAlignment[] | null {
  const trimmed = line.trim();
  if (!trimmed.includes('|') || !trimmed.includes('-')) {
    return null;
  }
  const cells = splitTableRowCells(trimmed);
  if (!cells || cells.length === 0) return null;

  const alignments: DeckMarkdownTableAlignment[] = [];
  for (const cell of cells) {
    if (!TABLE_SEPARATOR_CELL_RE.test(cell)) {
      return null;
    }
    const leftColon = cell.startsWith(':');
    const rightColon = cell.endsWith(':');
    if (leftColon && rightColon) {
      alignments.push('center');
    } else if (rightColon) {
      alignments.push('right');
    } else {
      alignments.push('left');
    }
  }
  return alignments;
}

/** 仅当当前行可解析为表头且下一行是列数匹配的合法 `|---|` 分隔行时，才判定为表格起点。 */
function matchTableStart(
  lines: readonly string[],
  index: number,
): {
  headerCells: string[];
  alignments: DeckMarkdownTableAlignment[];
} | null {
  const headerLine = lines[index];
  const separatorLine = lines[index + 1];
  if (headerLine === undefined || separatorLine === undefined) {
    return null;
  }
  const headerCells = splitTableRowCells(headerLine);
  if (!headerCells) return null;
  const alignments = parseTableSeparatorRow(separatorLine);
  if (!alignments || alignments.length !== headerCells.length) {
    return null;
  }
  return { headerCells, alignments };
}

/** 判断指定行是否开启了一个新块级结构（用于段落、表格体与列表续行的统一终止边界判定）。 */
function isBlockBoundaryLine(lines: readonly string[], index: number): boolean {
  const line = lines[index];
  if (line === undefined) return true;
  if (line.trim().length === 0) return true;
  if (matchFenceOpen(line) !== null) return true;
  if (matchHeadingLine(line) !== null) return true;
  if (BLOCKQUOTE_RE.test(line)) return true;
  if (UNORDERED_LIST_RE.test(line) || ORDERED_LIST_RE.test(line)) return true;
  if (matchTableStart(lines, index) !== null) return true;
  return false;
}

/**
 * 从 `fromIndex` 线性扫描与外层 `**` 配对的闭合 `**`：
 * - 遇到合法行内代码段（`` `...` ``）时整体跳过，保证反引号内的 `**` 绝不提前截断加粗；
 * - 遇到空反引号对（`` `` ``）时成对跳过，避免半截消费导致极性反转。
 */
function findClosingBold(input: string, fromIndex: number): number {
  let cursor = fromIndex;
  let hasMoreTicks = true;

  while (cursor < input.length) {
    const ch = input[cursor];
    if (ch === '`') {
      if (hasMoreTicks) {
        const closeTick = input.indexOf('`', cursor + 1);
        if (closeTick === cursor + 1) {
          cursor += 2;
          continue;
        }
        if (closeTick > cursor + 1) {
          cursor = closeTick + 1;
          continue;
        }
        hasMoreTicks = false;
      }
      cursor += 1;
      continue;
    }
    if (ch === '*' && input[cursor + 1] === '*') {
      return cursor;
    }
    cursor += 1;
  }
  return -1;
}

/** 解析加粗内部的行内代码段（支持 `**run \`go test\` now**` 与 `**foo \`a ** b\` bar**`）。 */
function parseBoldChildren(inner: string): DeckMarkdownInlineNode[] {
  const children: DeckMarkdownInlineNode[] = [];
  let plain = '';
  let cursor = 0;
  let hasMoreTicks = true;

  const flush = () => {
    if (plain.length > 0) {
      children.push({ type: 'text', value: plain });
      plain = '';
    }
  };

  while (cursor < inner.length) {
    const ch = inner[cursor];
    if (ch === '`') {
      if (hasMoreTicks) {
        const closeTick = inner.indexOf('`', cursor + 1);
        if (closeTick === cursor + 1) {
          plain += '``';
          cursor += 2;
          continue;
        }
        if (closeTick > cursor + 1) {
          flush();
          children.push({
            type: 'code',
            value: inner.slice(cursor + 1, closeTick),
          });
          cursor = closeTick + 1;
          continue;
        }
        hasMoreTicks = false;
      }
      plain += '`';
      cursor += 1;
      continue;
    }
    plain += ch ?? '';
    cursor += 1;
  }

  flush();
  return children;
}

/**
 * 解析轻量行内 Markdown（`**加粗**` 与 `` `行内代码` ``）：
 * - 行内代码优先级严格高于加粗，反引号内部的 `**` 既不提前闭合外层加粗也不被解析为加粗；
 * - 加粗内部支持递归解析行内代码（如 `**run \`go test\` now**`）；
 * - 空定界符（`` `` `` / `****`）成对原样保留且绝不污染后续样式，未闭合定界符按纯文本保留零丢字。
 */
export function parseDeckInlineMarkdown(
  input: string,
): DeckMarkdownInlineNode[] {
  if (input.length === 0) return [];

  const nodes: DeckMarkdownInlineNode[] = [];
  let plainBuffer = '';
  let index = 0;
  let hasMoreTicks = true;
  let hasMoreBold = true;

  const flushPlain = () => {
    if (plainBuffer.length > 0) {
      nodes.push({ type: 'text', value: plainBuffer });
      plainBuffer = '';
    }
  };

  while (index < input.length) {
    const ch = input[index];

    if (ch === '`') {
      if (hasMoreTicks) {
        const closeIndex = input.indexOf('`', index + 1);
        if (closeIndex === index + 1) {
          plainBuffer += '``';
          index += 2;
          continue;
        }
        if (closeIndex > index + 1) {
          flushPlain();
          nodes.push({
            type: 'code',
            value: input.slice(index + 1, closeIndex),
          });
          index = closeIndex + 1;
          continue;
        }
        hasMoreTicks = false;
      }
      plainBuffer += '`';
      index += 1;
      continue;
    }

    if (ch === '*' && input[index + 1] === '*') {
      if (hasMoreBold) {
        const closeIndex = findClosingBold(input, index + 2);
        if (closeIndex === index + 2) {
          plainBuffer += '****';
          index += 4;
          continue;
        }
        if (closeIndex > index + 2) {
          flushPlain();
          const inner = input.slice(index + 2, closeIndex);
          nodes.push({
            type: 'strong',
            children: parseBoldChildren(inner),
          });
          index = closeIndex + 2;
          continue;
        }
        hasMoreBold = false;
      }
      plainBuffer += '**';
      index += 2;
      continue;
    }

    plainBuffer += ch ?? '';
    index += 1;
  }

  flushPlain();
  return nodes;
}

/**
 * 将助手回复正文解析为轻量安全块级 AST：
 * - 单次线性扫描，零回溯灾难（ReDoS-free），兼容 CRLF / LF；
 * - 所有非空正文行均会被归属至对应块节点，保证零静默丢行。
 */
export function parseDeckMarkdown(source: string): DeckMarkdownBlock[] {
  const normalized = source.replace(/\r\n?/g, '\n');
  if (normalized.trim().length === 0) return [];

  const lines = normalized.split('\n');
  const blocks: DeckMarkdownBlock[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i] ?? '';

    if (line.trim().length === 0) {
      i += 1;
      continue;
    }

    // 1. 围栏代码块（支持未闭合围栏直到文末，零丢行）
    const fence = matchFenceOpen(line);
    if (fence) {
      i += 1;
      const codeLines: string[] = [];
      while (i < lines.length) {
        const candidate = lines[i] ?? '';
        if (isMatchingFenceClose(candidate, fence.char, fence.length)) {
          i += 1;
          break;
        }
        codeLines.push(candidate);
        i += 1;
      }
      blocks.push({
        type: 'code',
        lang: fence.lang,
        code: codeLines.join('\n'),
      });
      continue;
    }

    // 2. 合法 ATX 标题（`#`–`######` + 空白 + 非空文本；放过 `#tag`）
    const heading = matchHeadingLine(line);
    if (heading) {
      blocks.push({
        type: 'heading',
        level: heading.level,
        inlines: parseDeckInlineMarkdown(heading.text),
      });
      i += 1;
      continue;
    }

    // 3. 合法带分隔行的 GFM 紧凑表格（复用统一块边界守卫，绝不吞并紧邻列表或第二张表格）
    const tableStart = matchTableStart(lines, i);
    if (tableStart) {
      const colCount = tableStart.headerCells.length;
      const rows: DeckMarkdownInlineNode[][][] = [];
      i += 2;
      while (i < lines.length) {
        if (isBlockBoundaryLine(lines, i)) {
          break;
        }
        const rowLine = lines[i] ?? '';
        const rawCells = splitTableRowCells(rowLine);
        if (!rawCells) break;

        // 对齐表头列数：不足补空列，超出部分合并至末列确保零内容丢失。
        const alignedCells: string[] = [];
        for (let col = 0; col < colCount; col += 1) {
          if (col === colCount - 1 && rawCells.length > colCount) {
            alignedCells.push(rawCells.slice(col).join(' | '));
          } else {
            alignedCells.push(rawCells[col] ?? '');
          }
        }
        rows.push(alignedCells.map((cell) => parseDeckInlineMarkdown(cell)));
        i += 1;
      }
      blocks.push({
        type: 'table',
        headers: tableStart.headerCells.map((cell) =>
          parseDeckInlineMarkdown(cell),
        ),
        alignments: tableStart.alignments,
        rows,
      });
      continue;
    }

    // 4. 引用块（合并相邻 `>` 行）
    const quoteMatch = BLOCKQUOTE_RE.exec(line);
    if (quoteMatch) {
      const quoteLines: DeckMarkdownInlineNode[][] = [];
      while (i < lines.length) {
        const nextQuote = BLOCKQUOTE_RE.exec(lines[i] ?? '');
        if (!nextQuote) break;
        quoteLines.push(parseDeckInlineMarkdown((nextQuote[1] ?? '').trim()));
        i += 1;
      }
      blocks.push({
        type: 'blockquote',
        lines: quoteLines,
      });
      continue;
    }

    // 5. 无序 / 有序列表（按同类型合并，并承接缩进续行）
    const unorderedMatch = UNORDERED_LIST_RE.exec(line);
    const orderedMatch = unorderedMatch ? null : ORDERED_LIST_RE.exec(line);
    if (unorderedMatch || orderedMatch) {
      const ordered = orderedMatch !== null;
      const itemRegex = ordered ? ORDERED_LIST_RE : UNORDERED_LIST_RE;
      const itemTexts: string[] = [];

      while (i < lines.length) {
        const candidate = lines[i] ?? '';
        const itemMatch = itemRegex.exec(candidate);
        if (itemMatch?.[1]) {
          itemTexts.push(itemMatch[1].trim());
          i += 1;
          continue;
        }
        if (
          /^\s{2,}\S/.test(candidate) &&
          !isBlockBoundaryLine(lines, i) &&
          itemTexts.length > 0
        ) {
          const lastIdx = itemTexts.length - 1;
          itemTexts[lastIdx] =
            `${itemTexts[lastIdx] ?? ''} ${candidate.trim()}`;
          i += 1;
          continue;
        }
        break;
      }

      blocks.push({
        type: 'list',
        ordered,
        items: itemTexts.map((text) => parseDeckInlineMarkdown(text)),
      });
      continue;
    }

    // 6. 普通段落（合并连续非边界行，保留单行换行语义）
    const paragraphLines: DeckMarkdownInlineNode[][] = [];
    while (i < lines.length) {
      const candidate = lines[i] ?? '';
      if (paragraphLines.length > 0 && isBlockBoundaryLine(lines, i)) {
        break;
      }
      paragraphLines.push(parseDeckInlineMarkdown(candidate));
      i += 1;
    }
    blocks.push({
      type: 'paragraph',
      lines: paragraphLines,
    });
  }

  return blocks;
}
