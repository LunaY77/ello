import {
  ELLO_VISUAL_MAX_CARDS_PER_MESSAGE,
  validateElloVisualFilename,
} from './ello-visual-security';

interface MdastNode {
  type: string;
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
