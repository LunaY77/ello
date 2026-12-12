import {
  ELLO_VISUAL_MAX_CARDS_PER_MESSAGE,
  validateElloVisualFilename,
} from './ello-visual-security';
import { isCompleteHtmlDocument } from './html-preview-sanitize';

interface MdastNode {
  type: string;
  lang?: string | null;
  value?: string;
  children?: MdastNode[];
  data?: {
    hName?: string;
    hProperties?: Record<string, string>;
  };
}

const DIRECTIVE_LINE_RE = /^::ello-visual\{([^}]+)\}$/;
const ATTR_PAIR_RE = /\b(file|title)\s*=\s*"([^"]*)"/g;

export interface ParsedElloVisualDirective {
  file: string;
  title: string;
}

/** 解析单行 `::ello-visual{file="foo.html" title="Bar"}` 指令。 */
export function parseElloVisualDirectiveLine(
  rawLine: string,
): ParsedElloVisualDirective | null {
  const match = DIRECTIVE_LINE_RE.exec(rawLine.trim());
  if (!match?.[1]) return null;

  let file = '';
  let title = '';
  let attr: RegExpExecArray | null;
  ATTR_PAIR_RE.lastIndex = 0;
  while ((attr = ATTR_PAIR_RE.exec(match[1])) !== null) {
    if (attr[1] === 'file') file = (attr[2] ?? '').trim();
    if (attr[1] === 'title') title = (attr[2] ?? '').trim();
  }

  if (!file || !validateElloVisualFilename(file)) return null;
  return { file, title: title || file };
}

/** 从一段 Markdown 文本中提取所有合法的 `::ello-visual` 文件名集合（供 Deliverable Pills 去重标记）。 */
export function extractEmbeddedVisualFiles(text: string): Set<string> {
  const result = new Set<string>();
  let inFence = false;
  for (const rawLine of text.split('\n')) {
    const line = rawLine.trim();
    if (/^(`{3,}|~{3,})/.test(line)) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    const parsed = parseElloVisualDirectiveLine(line);
    if (parsed) {
      result.add(parsed.file);
    }
  }
  return result;
}

function wrapInlineCode(content: string): string {
  const backtickRuns = content.match(/`+/g);
  const maxRun = backtickRuns
    ? Math.max(...backtickRuns.map((run) => run.length))
    : 0;
  const fence = '`'.repeat(maxRun + 1);
  const pad = content.startsWith('`') || content.endsWith('`') ? ' ' : '';
  return `${fence}${pad}${content}${pad}${fence}`;
}

/**
 * 消息级 `::ello-visual` 数量硬上限裁剪器（位于 Streamdown 分块解析之前）：
 * - Streamdown 会按空行将整条消息拆分为独立块分别运行 rehype 插件，单块内的局部计数无法跨块生效；
 * - 本函数作为纯函数在消息级识别顶层独立段落中的合法 `::ello-visual{...}` 指令（跳过围栏代码块与非独立段落），
 *   仅保留前 `maxCards`（默认 8）张，超出上限的指令降级为行内代码文本展示，既防刷屏又保证 React StrictMode 与分块重渲染完全幂等。
 */
export function capElloVisualDirectives(
  text: string,
  maxCards: number = ELLO_VISUAL_MAX_CARDS_PER_MESSAGE,
): string {
  if (!text.includes('::ello-visual{')) return text;
  const lines = text.split('\n');
  let fenceChar: '`' | '~' | null = null;
  let fenceLen = 0;
  let seen = 0;
  let modified = false;

  for (let i = 0; i < lines.length; i += 1) {
    const rawLine = lines[i] ?? '';
    const fenceMatch = /^ {0,3}(`{3,}|~{3,})/.exec(rawLine);
    if (fenceMatch?.[1]) {
      const marker = fenceMatch[1];
      const ch = marker[0] as '`' | '~';
      if (fenceChar === null) {
        fenceChar = ch;
        fenceLen = marker.length;
      } else if (
        fenceChar === ch &&
        marker.length >= fenceLen &&
        rawLine.trim().length === marker.length
      ) {
        fenceChar = null;
        fenceLen = 0;
      }
      continue;
    }
    if (fenceChar !== null) continue;
    // 缩进代码块（4 空格或 Tab 开头）不是顶层段落
    if (/^(?: {4}|\t)/.test(rawLine)) continue;

    const prevBlank = i === 0 || (lines[i - 1] ?? '').trim() === '';
    const nextBlank =
      i === lines.length - 1 || (lines[i + 1] ?? '').trim() === '';
    if (!prevBlank || !nextBlank) continue;

    if (!parseElloVisualDirectiveLine(rawLine)) continue;
    seen += 1;
    if (seen > maxCards) {
      lines[i] = wrapInlineCode(rawLine.trim());
      modified = true;
    }
  }

  return modified ? lines.join('\n') : text;
}

/**
 * Remark 顶层块解析插件：
 * - 仅转换文档根层独立段落中的 `::ello-visual{...}`（绝不匹配代码块、引用块、列表内）；
 * - 单条消息上限 8 张；
 * - 注入单次渲染随机 16-byte `renderNonce`，React 渲染器仅认匹配 `renderNonce` 的节点，彻底杜绝手写 HTML 伪造。
 */
export function createRemarkElloVisual(renderNonce: string) {
  return function remarkElloVisual() {
    return (tree: MdastNode) => {
      if (!Array.isArray(tree.children)) return;
      let count = 0;
      for (let i = 0; i < tree.children.length; i += 1) {
        const node = tree.children[i];
        if (!node || node.type !== 'paragraph') continue;
        if (count >= ELLO_VISUAL_MAX_CARDS_PER_MESSAGE) break;
        if (!Array.isArray(node.children) || node.children.length !== 1) {
          continue;
        }
        const onlyChild = node.children[0];
        if (!onlyChild || onlyChild.type !== 'text' || !onlyChild.value) {
          continue;
        }
        const parsed = parseElloVisualDirectiveLine(onlyChild.value);
        if (!parsed) continue;

        count += 1;
        tree.children[i] = {
          type: 'elloVisualCard',
          data: {
            hName: 'ello-visual-card',
            hProperties: {
              'data-ello-visual-file': parsed.file,
              'data-ello-visual-title': parsed.title,
              'data-ello-visual-nonce': renderNonce,
            },
          },
        };
      }
    };
  };
}

interface HastNodeLike {
  type: string;
  tagName?: string;
  value?: string;
  properties?: Record<string, unknown>;
  children?: HastNodeLike[];
}

function readHastPlainText(node: HastNodeLike): string {
  if (node.type === 'text')
    return typeof node.value === 'string' ? node.value : '';
  if (!Array.isArray(node.children)) return '';
  return node.children.map(readHastPlainText).join('');
}

function extractHastCodeLanguage(codeNode: HastNodeLike): string | undefined {
  const rawClass = codeNode.properties?.className;
  const classes = Array.isArray(rawClass)
    ? rawClass.filter((item): item is string => typeof item === 'string')
    : typeof rawClass === 'string'
      ? rawClass.split(/\s+/)
      : [];
  for (const cls of classes) {
    const match = /^language-([a-z0-9_-]+)$/i.exec(cls);
    if (match?.[1]) return match[1];
  }
  return undefined;
}

/**
 * Rehype 顶层 `::ello-visual{...}` 视觉卡转换插件（置于 `defaultRehypePlugins` 之后）：
 * - 仅转换文档根层独立 `<p>` 中的纯文本 `::ello-visual{file="..." title="..."}`（绝不匹配代码块、引用块、列表内）；
 * - 置于 `rehype-sanitize` 之后避免 `<ello-visual-card>` 被清洗剥离，同时通过 16-byte `renderNonce` 杜绝手写原始 HTML 伪造；
 * - 单条消息上限 8 张。
 */
export function createRehypeElloVisual(renderNonce: string) {
  return function rehypeElloVisual() {
    return (tree: HastNodeLike) => {
      if (!Array.isArray(tree.children)) return;
      let count = 0;
      for (let i = 0; i < tree.children.length; i += 1) {
        const child = tree.children[i];
        if (!child || child.type !== 'element' || child.tagName !== 'p') {
          continue;
        }
        if (count >= ELLO_VISUAL_MAX_CARDS_PER_MESSAGE) break;
        if (!Array.isArray(child.children) || child.children.length !== 1) {
          continue;
        }
        const onlyChild = child.children[0];
        if (!onlyChild || onlyChild.type !== 'text' || !onlyChild.value) {
          continue;
        }
        const parsed = parseElloVisualDirectiveLine(onlyChild.value);
        if (!parsed) continue;

        count += 1;
        tree.children[i] = {
          type: 'element',
          tagName: 'ello-visual-card',
          properties: {
            'data-ello-visual-file': parsed.file,
            'data-ello-visual-title': parsed.title,
            'data-ello-visual-nonce': renderNonce,
          },
          children: [],
        };
      }
    };
  };
}

/**
 * Rehype 完整 HTML 代码块转换插件（置于 `defaultRehypePlugins` 之后）：
 * - 仅将满足 `isCompleteHtmlDocument(lang, value)` 的 `<pre><code class="language-html">` 转为 `<ello-html-preview>`；
 * - 置于 `rehype-sanitize` 之后避免自定义节点被剥离，同时通过 `renderNonce` 杜绝手写原始 HTML 伪造；
 * - 彻底避免覆盖 `<Streamdown components={{ pre }}>`，保证 Python / TS / Bash 等普通代码块 100% 走原生 `@streamdown/code` Shiki 卡片。
 */
export function createRehypeHtmlPreview(renderNonce: string) {
  return function rehypeHtmlPreview() {
    const walk = (node: HastNodeLike) => {
      if (!Array.isArray(node.children)) return;
      for (let i = 0; i < node.children.length; i += 1) {
        const child = node.children[i];
        if (!child || child.type !== 'element') continue;
        if (child.tagName === 'pre' && Array.isArray(child.children)) {
          const codeNode = child.children.find(
            (sub) => sub.type === 'element' && sub.tagName === 'code',
          );
          if (codeNode) {
            const lang = extractHastCodeLanguage(codeNode);
            const codeText = readHastPlainText(codeNode);
            if (isCompleteHtmlDocument(lang, codeText)) {
              node.children[i] = {
                type: 'element',
                tagName: 'ello-html-preview',
                properties: {
                  'data-ello-html-code': codeText,
                  'data-ello-html-nonce': renderNonce,
                },
                children: [],
              };
              continue;
            }
          }
        }
        walk(child);
      }
    };
    return (tree: HastNodeLike) => {
      walk(tree);
    };
  };
}
