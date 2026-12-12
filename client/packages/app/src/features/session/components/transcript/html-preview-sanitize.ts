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

/** 为静态零脚本 HTML 预览注入当前宿主亮暗 `color-scheme` 与语义主题变量，避免暗黑模式首帧刺眼白底闪烁。 */
export function wrapStaticHtmlPreviewWithTheme(
  sanitizedHtml: string,
  dark: boolean,
  vars: Record<string, string>,
): string {
  const decls = Object.entries(vars)
    .map(([k, v]) => `  ${k}: ${v};`)
    .join('\n');
  const styleTag = `<style data-ello-static-theme>:root {\n  color-scheme: ${dark ? 'dark' : 'light'};\n${decls}\n}\nhtml, body { background: var(--background, transparent); color: var(--foreground, inherit); font-family: var(--font-sans, system-ui, sans-serif); }</style>`;
  if (/<head[\s>]/i.test(sanitizedHtml)) {
    return sanitizedHtml.replace(/<head([^>]*)>/i, `<head$1>${styleTag}`);
  }
  if (/<html[\s>]/i.test(sanitizedHtml)) {
    return sanitizedHtml.replace(
      /<html([^>]*)>/i,
      `<html$1><head>${styleTag}</head>`,
    );
  }
  return `<!doctype html><html${dark ? ' class="dark"' : ''}><head>${styleTag}</head><body>${sanitizedHtml}</body></html>`;
}
