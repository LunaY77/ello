export type TokenKind = 'plain' | 'kw' | 'str' | 'fn' | 'cls' | 'com' | 'num';

export interface CodeToken {
  text: string;
  kind: TokenKind;
}

const PY_KEYWORDS = new Set([
  'and',
  'as',
  'assert',
  'async',
  'await',
  'break',
  'class',
  'continue',
  'def',
  'del',
  'elif',
  'else',
  'except',
  'False',
  'finally',
  'for',
  'from',
  'if',
  'import',
  'in',
  'is',
  'lambda',
  'None',
  'nonlocal',
  'not',
  'or',
  'pass',
  'raise',
  'return',
  'True',
  'try',
  'while',
  'with',
  'yield',
]);

const TS_KEYWORDS = new Set([
  'as',
  'async',
  'await',
  'boolean',
  'break',
  'case',
  'catch',
  'class',
  'const',
  'continue',
  'default',
  'else',
  'enum',
  'export',
  'extends',
  'false',
  'finally',
  'for',
  'from',
  'function',
  'if',
  'implements',
  'import',
  'in',
  'interface',
  'let',
  'new',
  'null',
  'number',
  'of',
  'private',
  'public',
  'readonly',
  'return',
  'static',
  'string',
  'switch',
  'throw',
  'true',
  'try',
  'type',
  'typeof',
  'undefined',
  'var',
  'void',
  'while',
]);

const C_LIKE_KEYWORDS = new Set([
  ...TS_KEYWORDS,
  'auto',
  'chan',
  'crate',
  'defer',
  'fn',
  'func',
  'go',
  'impl',
  'match',
  'mod',
  'mut',
  'package',
  'pub',
  'range',
  'ref',
  'select',
  'self',
  'struct',
  'trait',
  'use',
  'where',
]);

const PY_PATTERN =
  /(#.*$|"""[\s\S]*?"""|'''[\s\S]*?'''|f?"(?:\\.|[^"\\])*"|f?'(?:\\.|[^'\\])*'|@[A-Za-z_]\w*|\b\d+(?:\.\d+)?\b|\b[A-Za-z_]\w*\b)/g;

const TS_PATTERN =
  /(\/\/.*$|\/\*[\s\S]*?\*\/|`(?:\\.|[^`\\])*`|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\b\d+(?:\.\d+)?\b|\b[A-Za-z_$][\w$]*\b)/g;

const CSS_PATTERN =
  /(\/\*[\s\S]*?\*\/|--[a-zA-Z0-9-]+|:[a-zA-Z-]+|#[0-9a-fA-F]{3,8}\b|\b\d+(?:\.\d+)?(?:px|rem|em|%|vh|vw|s|ms)?\b|[a-zA-Z-]+(?=\s*:))/g;

/** 提取文件路径末段文件名。 */
export function baseName(filePath: string): string {
  const idx = filePath.lastIndexOf('/');
  return idx >= 0 ? filePath.slice(idx + 1) : filePath;
}

/** 格式化单行或区间：`14` 或 `14-20`。 */
export function formatLineRange(start: number, end: number): string {
  const lo = Math.min(start, end);
  const hi = Math.max(start, end);
  return lo === hi ? `${lo}` : `${lo}-${hi}`;
}

function classifyWord(
  word: string,
  prevWord: string,
  nextChar: string,
  keywords: Set<string>,
): TokenKind {
  if (keywords.has(word)) return 'kw';
  if (prevWord === 'class' || prevWord === 'struct' || prevWord === 'trait') {
    return 'cls';
  }
  if (
    prevWord === 'def' ||
    prevWord === 'function' ||
    prevWord === 'fn' ||
    prevWord === 'func'
  ) {
    return 'fn';
  }
  if (nextChar === '(') return 'fn';
  if (/^[A-Z][A-Za-z0-9_]*$/.test(word)) return 'cls';
  return 'plain';
}

function tokenizeCode(
  line: string,
  pattern: RegExp,
  keywords: Set<string>,
  commentPrefix: string,
): CodeToken[] {
  const tokens: CodeToken[] = [];
  let cursor = 0;
  let prevWord = '';
  const regex = new RegExp(pattern.source, 'g');
  let match: RegExpExecArray | null;

  while ((match = regex.exec(line)) !== null) {
    const start = match.index;
    const raw = match[0];
    if (start > cursor) {
      tokens.push({ text: line.slice(cursor, start), kind: 'plain' });
    }
    let kind: TokenKind;
    if (
      raw.startsWith(commentPrefix) ||
      raw.startsWith('/*') ||
      raw.startsWith('"""') ||
      raw.startsWith("'''")
    ) {
      kind =
        raw.startsWith(commentPrefix) || raw.startsWith('/*') ? 'com' : 'str';
    } else if (
      raw.startsWith('"') ||
      raw.startsWith("'") ||
      raw.startsWith('`') ||
      raw.startsWith('f"') ||
      raw.startsWith("f'")
    ) {
      kind = 'str';
    } else if (raw.startsWith('@')) {
      kind = 'fn';
    } else if (/^\d/.test(raw)) {
      kind = 'num';
    } else {
      const nextChar = line[start + raw.length] ?? '';
      kind = classifyWord(raw, prevWord, nextChar, keywords);
      prevWord = raw;
    }
    tokens.push({ text: raw, kind });
    cursor = start + raw.length;
  }

  if (cursor < line.length) {
    tokens.push({ text: line.slice(cursor), kind: 'plain' });
  }
  return tokens;
}

function tokenizeCss(line: string): CodeToken[] {
  const tokens: CodeToken[] = [];
  let cursor = 0;
  const regex = new RegExp(CSS_PATTERN.source, 'g');
  let match: RegExpExecArray | null;

  while ((match = regex.exec(line)) !== null) {
    const start = match.index;
    const raw = match[0];
    if (start > cursor) {
      tokens.push({ text: line.slice(cursor, start), kind: 'plain' });
    }
    let kind: TokenKind;
    if (raw.startsWith('/*')) kind = 'com';
    else if (raw.startsWith('--')) kind = 'fn';
    else if (raw.startsWith(':')) kind = 'cls';
    else if (raw.startsWith('#') || /^\d/.test(raw)) kind = 'num';
    else kind = 'kw';
    tokens.push({ text: raw, kind });
    cursor = start + raw.length;
  }

  if (cursor < line.length) {
    tokens.push({ text: line.slice(cursor), kind: 'plain' });
  }
  return tokens;
}

/** 对单行代码执行无注入词法高亮（开放 language 字符串契约，兼容任意语言回退）。 */
export function tokenizeLine(line: string, language: string): CodeToken[] {
  if (!line) return [{ text: ' ', kind: 'plain' }];
  const lang = language.trim().toLowerCase();
  if (lang === 'css' || lang === 'scss' || lang === 'less') {
    return tokenizeCss(line);
  }
  if (
    lang === 'typescript' ||
    lang === 'javascript' ||
    lang === 'tsx' ||
    lang === 'jsx' ||
    lang === 'ts' ||
    lang === 'js' ||
    lang === 'mjs' ||
    lang === 'cjs' ||
    lang === 'json' ||
    lang === 'jsonc'
  ) {
    return tokenizeCode(line, TS_PATTERN, TS_KEYWORDS, '//');
  }
  if (
    lang === 'rust' ||
    lang === 'rs' ||
    lang === 'go' ||
    lang === 'java' ||
    lang === 'kotlin' ||
    lang === 'swift' ||
    lang === 'c' ||
    lang === 'cpp' ||
    lang === 'csharp'
  ) {
    return tokenizeCode(line, TS_PATTERN, C_LIKE_KEYWORDS, '//');
  }
  if (
    lang === 'python' ||
    lang === 'py' ||
    lang === 'yaml' ||
    lang === 'yml' ||
    lang === 'toml' ||
    lang === 'shell' ||
    lang === 'bash' ||
    lang === 'sh' ||
    lang === 'zsh' ||
    lang === 'ruby'
  ) {
    return tokenizeCode(line, PY_PATTERN, PY_KEYWORDS, '#');
  }
  if (
    lang === 'markdown' ||
    lang === 'md' ||
    lang === 'text' ||
    lang === 'plain'
  ) {
    return [{ text: line, kind: 'plain' }];
  }
  return tokenizeCode(line, TS_PATTERN, C_LIKE_KEYWORDS, '//');
}
