export interface MarkdownTocItem {
  id: string;
  level: number;
  text: string;
}

/** 为 Markdown 标题生成确定性且去重的锚点 slug，供 TOC 提取与 DOM 标题注入共用。 */
export function nextMarkdownHeadingSlug(
  rawText: string,
  slugCount: Map<string, number>,
): string {
  const cleanText = rawText.replace(/[*_`~[\]]/g, '').trim();
  const baseSlug =
    cleanText
      .toLowerCase()
      .replace(/[^\p{L}\p{N}\s-]/gu, '')
      .replace(/\s+/g, '-') || 'section';
  const seen = slugCount.get(baseSlug) ?? 0;
  slugCount.set(baseSlug, seen + 1);
  return seen === 0 ? baseSlug : `${baseSlug}-${seen}`;
}

/** 从 Markdown 原文提取 `#`–`###` 标题大纲（跳过围栏代码块内部）。 */
export function extractMarkdownToc(markdown: string): MarkdownTocItem[] {
  const lines = markdown.split('\n');
  const items: MarkdownTocItem[] = [];
  let inFence = false;
  const slugCount = new Map<string, number>();

  for (const rawLine of lines) {
    const line = rawLine.trimEnd();
    if (/^\s*(`{3,}|~{3,})/.test(line)) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    const match = /^(#{1,3})\s+(.+?)\s*#*$/.exec(line);
    if (!match?.[1] || !match[2]) continue;
    const level = match[1].length;
    const text = match[2].replace(/[*_`~[\]]/g, '').trim();
    if (!text) continue;
    const id = nextMarkdownHeadingSlug(text, slugCount);
    items.push({ id, level, text });
  }
  return items;
}

export interface MarkdownSegment {
  kind: 'markdown' | 'mermaid';
  content: string;
}

/** 将 Markdown 拆分为普通文本段与独立 `mermaid` 图表段，便于为 Mermaid 挂交互缩放/平移视口。 */
export function splitMermaidBlocks(markdown: string): MarkdownSegment[] {
  const regex = /```mermaid[^\n]*\n([\s\S]*?)```/gi;
  const segments: MarkdownSegment[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = regex.exec(markdown)) !== null) {
    if (match.index > lastIndex) {
      segments.push({
        kind: 'markdown',
        content: markdown.slice(lastIndex, match.index),
      });
    }
    segments.push({
      kind: 'mermaid',
      content: (match[1] ?? '').trim(),
    });
    lastIndex = match.index + match[0].length;
  }
  if (lastIndex < markdown.length) {
    segments.push({
      kind: 'markdown',
      content: markdown.slice(lastIndex),
    });
  }
  return segments;
}

export interface ParsedMermaidNode {
  id: string;
  label: string;
}

export interface ParsedMermaidEdge {
  from: string;
  to: string;
  label?: string;
}

export interface ParsedMermaidFlow {
  nodes: ParsedMermaidNode[];
  edges: ParsedMermaidEdge[];
}

const MERMAID_SKIP_LINE_RE =
  /^(flowchart|graph|sequenceDiagram|subgraph|end|direction|classDef|class|style|linkStyle|click)\b/i;

/** 匹配节点 ID 及可选标签容器（支持 `[label]`、`["Quoted (info)"]`、`("label")`、`{label}`、`([label])`、`((label))`、`[[label]]`，允许标签含空格与引号内嵌套括号）。 */
const MERMAID_NODE_TOKEN_RE =
  /^([\p{L}\p{N}_.]+(?:-[\p{L}\p{N}_.]+)*)(?:\[\[([^\]]+)\]\]|\(\[([^\]]+)\]\)|\(\(([^)]+)\)\)|\[(?:"([^"]+)"|'([^']+)'|([^\]]+))\]|\((?:"([^"]+)"|'([^']+)'|([^)]+))\)|\{(?:"([^"]+)"|'([^']+)'|([^}]+))\})?/u;

/** 匹配常见流程图与时序图箭头，以及可选的 `|label|` 或 `-- label -->` 边标签。 */
const MERMAID_ARROW_RE =
  /^\s*(?:--\s+([^-\n]+?)\s+-->|(?:-->|-->>|->>|==>|-\.->|->)\s*(?:\|([^|]+)\|)?)\s*/;

function cleanMermaidLabel(raw: string | undefined): string | undefined {
  if (!raw) return undefined;
  let text = raw.trim();
  if (
    (text.startsWith('"') && text.endsWith('"')) ||
    (text.startsWith("'") && text.endsWith("'"))
  ) {
    text = text.slice(1, -1).trim();
  }
  return text || undefined;
}

function consumeMermaidNodeToken(input: string): {
  id: string;
  label?: string;
  rest: string;
} | null {
  const match = MERMAID_NODE_TOKEN_RE.exec(input);
  if (!match?.[1]) return null;
  const rawLabel =
    match[2] ??
    match[3] ??
    match[4] ??
    match[5] ??
    match[6] ??
    match[7] ??
    match[8] ??
    match[9] ??
    match[10] ??
    match[11] ??
    match[12] ??
    match[13];
  return {
    id: match[1].trim(),
    label: cleanMermaidLabel(rawLabel),
    rest: input.slice(match[0].length),
  };
}

/**
 * 解析轻量 Mermaid 流程图/时序图：
 * - 按节点 `id` 建表去重，优先保留显式 `[label]` 展示文案（允许含空格且不残留前缀 ID）；
 * - 边以节点 `id` 建链，避免后续引用裸 `id` 时与带 `[label]` 的首次声明断链；
 * - 支持单行链式边（`A[Step 1] --> B[Step 2] --> C[Step 3]`）与 `-->|label|` / `-- label -->` 边标签。
 */
export function parseSimpleMermaidFlow(source: string): ParsedMermaidFlow {
  const nodeMap = new Map<string, ParsedMermaidNode>();
  const edges: ParsedMermaidEdge[] = [];

  const registerNode = (id: string, explicitLabel?: string): string => {
    const existing = nodeMap.get(id);
    if (!existing) {
      nodeMap.set(id, { id, label: explicitLabel ?? id });
    } else if (explicitLabel) {
      existing.label = explicitLabel;
    }
    return id;
  };

  for (const rawLine of source.split('\n')) {
    const line = rawLine.replace(/%%.*$/, '').trim().replace(/;$/, '').trim();
    if (!line || MERMAID_SKIP_LINE_RE.test(line)) {
      continue;
    }

    const first = consumeMermaidNodeToken(line);
    if (!first) continue;

    let current = first;
    let remaining = first.rest;
    let matchedAnyEdge = false;

    while (remaining.length > 0) {
      const arrowMatch = MERMAID_ARROW_RE.exec(remaining);
      if (!arrowMatch) break;

      const afterArrow = remaining.slice(arrowMatch[0].length);
      const next = consumeMermaidNodeToken(afterArrow);
      if (!next) break;

      matchedAnyEdge = true;
      const fromId = registerNode(current.id, current.label);
      const toId = registerNode(next.id, next.label);

      let edgeLabel = cleanMermaidLabel(arrowMatch[1] ?? arrowMatch[2]);
      remaining = next.rest;

      if (!edgeLabel) {
        const seqLabelMatch = /^\s*:\s*(.+)$/.exec(remaining);
        if (seqLabelMatch?.[1]) {
          edgeLabel = seqLabelMatch[1].trim();
          remaining = '';
        }
      }

      edges.push(
        edgeLabel
          ? { from: fromId, to: toId, label: edgeLabel }
          : { from: fromId, to: toId },
      );
      current = next;
    }

    // 支持独立节点声明行（如 `Bridge[Internal Bridge]`）补充展示标签
    if (!matchedAnyEdge && first.label && remaining.trim() === '') {
      registerNode(first.id, first.label);
    }
  }

  return {
    nodes: Array.from(nodeMap.values()),
    edges,
  };
}
