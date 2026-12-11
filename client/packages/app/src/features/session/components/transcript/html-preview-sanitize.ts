const COMPLETE_HTML_START_RE = /^\s*(?:<!doctype\s+html\b|<html\b)/i;

/** 判断围栏代码是否是以 `<!doctype html` 或 `<html` 开头的完整 HTML 文档。 */
export function isCompleteHtmlDocument(
  language: string | undefined,
  codeText: string,
): boolean {
  if (!language || !/^html?$/i.test(language.trim())) return false;
  return COMPLETE_HTML_START_RE.test(codeText);
}

/**
 * 静态 HTML 清洗器（配合 `sandbox=""` 零脚本双保险）：
 * 剥离 `<script>`、`<iframe/object/embed/base/form>`、`on*` 内联事件处理器与 `javascript:` 伪协议。
 */
export function sanitizeStaticHtmlPreview(rawHtml: string): string {
  return rawHtml
    .replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '')
    .replace(
      /<(?:iframe|object|embed|base|form)\b[^>]*>[\s\S]*?<\/(?:iframe|object|embed|base|form)>/gi,
      '',
    )
    .replace(/<(?:iframe|object|embed|base|form)\b[^>]*\/?>/gi, '')
    .replace(/\son[a-z]+\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)/gi, '')
    .replace(
      /\b(?:href|src)\s*=\s*(?:"\s*javascript:[^"]*"|'\s*javascript:[^']*')/gi,
      '',
    );
}
