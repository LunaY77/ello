const RASTER_DATA_IMAGE_RE = /^data:image\/(?:png|jpeg|gif|webp)(?:;|,)/i;

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

/**
 * 严格白名单消毒 Markdown 中的链接与图片 URL：
 * - 拒绝任何包含 ASCII 控制字符（如 `java\tscript:`）的 URL；
 * - 图片（`src`）只允许 `https:` 与光栅图 `data:image/{png,jpeg,gif,webp}`（拒绝 SVG）；
 * - 链接只允许 `https:`、`http:`、`mailto:`。
 */
export function sanitizeMarkdownUrl(url: string, key: string): string | null {
  const trimmed = url.trim();
  if (!trimmed || hasControlChars(trimmed)) return null;

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return null;
  }

  if (key === 'src') {
    if (parsed.protocol === 'https:') return trimmed;
    if (parsed.protocol === 'data:' && RASTER_DATA_IMAGE_RE.test(trimmed)) {
      return trimmed;
    }
    return null;
  }

  if (
    parsed.protocol === 'https:' ||
    parsed.protocol === 'http:' ||
    parsed.protocol === 'mailto:'
  ) {
    return trimmed;
  }

  return null;
}
