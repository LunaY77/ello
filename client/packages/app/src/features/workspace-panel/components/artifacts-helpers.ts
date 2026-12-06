export interface ArtifactHeading {
  id: string;
  level: 1 | 2 | 3;
  text: string;
  index: number;
}

export function extractMarkdownHeadings(markdown: string): ArtifactHeading[] {
  const headings: ArtifactHeading[] = [];
  const lines = markdown.split(/\r?\n/);
  let inFence = false;
  let headingIdx = 0;

  for (const raw of lines) {
    const trimmed = raw.trim();
    if (trimmed.startsWith('```') || trimmed.startsWith('~~~')) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    const match = /^(#{1,3})\s+(.+?)\s*#*$/.exec(trimmed);
    if (!match) continue;
    const hashes = match[1] ?? '#';
    const text = (match[2] ?? '').trim();
    if (!text) continue;
    const level = Math.min(3, Math.max(1, hashes.length)) as 1 | 2 | 3;
    const slug = text
      .toLowerCase()
      .replace(/[^\p{L}\p{N}\s-]/gu, '')
      .trim()
      .replace(/\s+/g, '-');
    headings.push({
      id: `${slug || 'section'}-${headingIdx}`,
      level,
      text,
      index: headingIdx,
    });
    headingIdx += 1;
  }

  return headings;
}
