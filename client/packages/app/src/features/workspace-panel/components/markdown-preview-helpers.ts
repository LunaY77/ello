export interface MarkdownTocItem {
  id: string;
  level: number;
  text: string;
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
    const baseSlug =
      text
        .toLowerCase()
        .replace(/[^\p{L}\p{N}\s-]/gu, '')
        .replace(/\s+/g, '-') || 'section';
    const seen = slugCount.get(baseSlug) ?? 0;
    slugCount.set(baseSlug, seen + 1);
    const id = seen === 0 ? baseSlug : `${baseSlug}-${seen}`;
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
