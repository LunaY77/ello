import type { ILink, ILinkProvider, Terminal as XTerm } from '@xterm/xterm';

export interface ParsedFileLink {
  raw: string;
  path: string;
  line?: number;
  column?: number;
  startIndex: number;
  endIndex: number;
}

const FILE_LINK_PATTERN =
  /(?<![A-Za-z0-9_:/.-])(?:((?:\.\.?\/|\/)?(?:[A-Za-z0-9_@.-]+\/)+[A-Za-z0-9_.-]+\.[A-Za-z0-9]{1,10})(?::(\d+)(?::(\d+))?|\((\d+)(?:,(\d+))?\))?|([A-Za-z0-9_.-]+\.[A-Za-z0-9]{1,10})(?::(\d+)(?::(\d+))?|\((\d+)(?:,(\d+))?\)))/g;

function isInsideUrl(line: string, startIndex: number): boolean {
  const prefix = line.slice(Math.max(0, startIndex - 12), startIndex);
  return /(?:https?|wss?|file):\/\/\S*$/i.test(prefix);
}

/**
 * 清理相对前缀（`./`）并保留工作区内相对路径语义。
 */
export function normalizeTerminalFilePath(rawPath: string): string {
  return rawPath.replace(/^\.\//, '').replace(/\/+/g, '/');
}

/**
 * 从终端单行文本中识别常见文件路径链接（如 `src/foo/bar.ts:42`、`src/foo/bar.py:10:5`、`path/to/file.tsx(12,4)`、`README.md:12`）。
 * 自动跳过 `http(s)://` / `ws(s)://` URL，避免与 `@xterm/addon-web-links` 冲突。
 */
export function findFileLinksInLine(lineText: string): ParsedFileLink[] {
  const results: ParsedFileLink[] = [];
  if (!lineText) return results;

  FILE_LINK_PATTERN.lastIndex = 0;
  let match: RegExpExecArray | null = FILE_LINK_PATTERN.exec(lineText);
  while (match !== null) {
    const raw = match[0];
    const rawPath = match[1] ?? match[6];
    const startIndex = match.index;
    const endIndex = startIndex + raw.length;

    if (rawPath && !isInsideUrl(lineText, startIndex)) {
      const lineStr = match[2] ?? match[4] ?? match[7] ?? match[9];
      const colStr = match[3] ?? match[5] ?? match[8] ?? match[10];
      const line = lineStr ? Number.parseInt(lineStr, 10) : undefined;
      const column = colStr ? Number.parseInt(colStr, 10) : undefined;
      results.push({
        raw,
        path: normalizeTerminalFilePath(rawPath),
        line: line && line > 0 ? line : undefined,
        column: column && column > 0 ? column : undefined,
        startIndex,
        endIndex,
      });
    }
    match = FILE_LINK_PATTERN.exec(lineText);
  }
  return results;
}

/**
 * 为 xterm.js 构造轻量级文件路径 LinkProvider，点击后回调打开右侧 C22 代码视图并高亮对应行。
 */
export function createTerminalFileLinkProvider(
  term: XTerm,
  onOpenFile: (filePath: string, line?: number) => void,
): ILinkProvider {
  return {
    provideLinks(bufferLineNumber, callback) {
      const line = term.buffer.active.getLine(bufferLineNumber - 1);
      if (!line) {
        callback(undefined);
        return;
      }
      const text = line.translateToString(true);
      const matches = findFileLinksInLine(text);
      if (matches.length === 0) {
        callback(undefined);
        return;
      }
      const links: ILink[] = matches.map((item) => ({
        range: {
          start: { x: item.startIndex + 1, y: bufferLineNumber },
          end: { x: item.endIndex, y: bufferLineNumber },
        },
        text: item.raw,
        activate: () => {
          onOpenFile(item.path, item.line);
        },
      }));
      callback(links);
    },
  };
}
