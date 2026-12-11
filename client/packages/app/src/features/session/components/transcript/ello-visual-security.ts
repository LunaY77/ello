/**
 * `::ello-visual` 聊天气泡内嵌动态 HTML 视觉卡安全边界与主题/高度治理核心模块：
 * - 双模式互斥 CSP（无本地图片：6 个白名单静态 CDN + `connect-src 'none'`；含本地图片：`script-src 'nonce-...'` 彻底禁外部 CDN 与作者脚本）
 * - 文件名正则与 Windows 保留名校验
 * - 流式未闭合尾行暂扣（防半截指令闪屏）
 * - 25+ 语义 CSS 变量首帧注入 + 暗黑模式 0ms `postMessage` 热同步
 * - `80px ~ 4000px` 高度合批治理与等步长死循环熔断器
 */

export const ELLO_VISUAL_ALLOWED_CDNS = [
  'https://cdn.jsdelivr.net',
  'https://unpkg.com',
  'https://cdnjs.cloudflare.com',
  'https://esm.sh',
  'https://fonts.googleapis.com',
  'https://fonts.gstatic.com',
] as const;

export const ELLO_VISUAL_MAX_BYTES = 512 * 1024;
export const ELLO_VISUAL_MAX_CARDS_PER_MESSAGE = 8;
export const ELLO_VISUAL_MIN_HEIGHT = 80;
export const ELLO_VISUAL_MAX_HEIGHT = 4000;
export const ELLO_VISUAL_PING_INTERVAL_MS = 5_000;

const VISUAL_FILENAME_RE = /^[\p{L}\p{N}][\p{L}\p{M}\p{N}._-]*\.html$/u;
const WINDOWS_RESERVED_RE = /^(con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\.|$)/i;

/** 严格校验 `::ello-visual` 裸文件名（拒绝 `..`、路径分隔符与 Windows 保留名）。 */
export function validateElloVisualFilename(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > 180) return false;
  if (
    trimmed.includes('..') ||
    trimmed.includes('/') ||
    trimmed.includes('\\')
  ) {
    return false;
  }
  if (WINDOWS_RESERVED_RE.test(trimmed)) return false;
  return VISUAL_FILENAME_RE.test(trimmed);
}

/** 生成指定字节数的加密安全十六进制随机数（16 字节 = 32 位十六进制），不可用时 fail-closed 抛错。 */
export function generateRandomHex(byteLength = 16): string {
  if (
    typeof crypto === 'undefined' ||
    typeof crypto.getRandomValues !== 'function'
  ) {
    throw new Error(
      'Cryptographically secure random generator (crypto.getRandomValues) is unavailable.',
    );
  }
  const bytes = new Uint8Array(byteLength);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
}

/**
 * 流式渲染防闪烁：当 `streaming === true` 且最后一行以 `::ello-visual{` 开头但尚未闭合 `}` 时，
 * 暂扣该未闭合尾行不进入 Markdown 渲染器。
 */
export function holdIncompleteVisualDirective(
  text: string,
  streaming: boolean,
): string {
  if (!streaming || !text) return text;
  const lastNewline = text.lastIndexOf('\n');
  const tail = lastNewline >= 0 ? text.slice(lastNewline + 1) : text;
  const trimmedTail = tail.trimStart();
  if (trimmedTail.startsWith('::ello-visual{') && !trimmedTail.includes('}')) {
    return lastNewline >= 0 ? text.slice(0, lastNewline) : '';
  }
  return text;
}

/**
 * 构建双模式严格互斥 CSP：
 * - 模式 1（`hasLocalImages === false`）：仅放行 6 个白名单静态 CDN，彻底禁止 `connect-src`/`form-action`/`frame-src`/`base-uri`/`object-src`；
 * - 模式 2（`hasLocalImages === true`）：立即切 `script-src 'nonce-<bootstrapNonce>'`，彻底禁止外部 CDN 与作者自定义脚本，杜绝本地图片外泄。
 */
export function buildElloVisualCsp(options: {
  hasLocalImages: boolean;
  bootstrapNonce: string;
}): string {
  if (options.hasLocalImages) {
    return [
      "default-src 'none'",
      `script-src 'nonce-${options.bootstrapNonce}'`,
      "style-src 'unsafe-inline'",
      'img-src data: blob:',
      'font-src data:',
      "connect-src 'none'",
      "frame-src 'none'",
      "form-action 'none'",
      "base-uri 'none'",
      "object-src 'none'",
    ].join('; ');
  }

  const cdnList = ELLO_VISUAL_ALLOWED_CDNS.join(' ');
  return [
    "default-src 'none'",
    `script-src 'unsafe-inline' ${cdnList}`,
    `style-src 'unsafe-inline' ${cdnList}`,
    `img-src data: blob: ${cdnList}`,
    `font-src data: ${cdnList}`,
    "connect-src 'none'",
    "frame-src 'none'",
    "form-action 'none'",
    "base-uri 'none'",
    "object-src 'none'",
  ].join('; ');
}

/** 从静态 HTML 中提取原有 `<a href="http(s)://...">` 白名单，供本地图片模式外链校验。 */
export function extractStaticHrefWhitelist(html: string): string[] {
  const urls = new Set<string>();
  const re =
    /<a\b[^>]*\bhref\s*=\s*(?:"(https?:\/\/[^"]+)"|'(https?:\/\/[^']+)')/gi;
  let match: RegExpExecArray | null;
  while ((match = re.exec(html)) !== null) {
    const candidate = match[1] ?? match[2];
    if (candidate) urls.add(candidate);
  }
  return Array.from(urls);
}

/** 待提取并同步至 `::ello-visual` iframe 的 25+ 语义主题 Token 列表。 */
export const ELLO_VISUAL_THEME_TOKENS = [
  '--background',
  '--foreground',
  '--card',
  '--card-foreground',
  '--popover',
  '--popover-foreground',
  '--primary',
  '--primary-foreground',
  '--secondary',
  '--secondary-foreground',
  '--muted',
  '--muted-foreground',
  '--accent',
  '--accent-foreground',
  '--border',
  '--input',
  '--ring',
  '--link',
  '--destructive',
  '--destructive-foreground',
  '--success',
  '--warning',
  '--warning-dot',
  '--running',
  '--radius',
  '--font-sans',
  '--font-mono',
] as const;

const CHART_VARS_LIGHT: Record<string, string> = {
  '--chart-1': '#1f55a6',
  '--chart-2': '#146c35',
  '--chart-3': '#934700',
  '--chart-4': '#6a3fd1',
  '--chart-5': '#0f7385',
};

const CHART_VARS_DARK: Record<string, string> = {
  '--chart-1': '#82b6f6',
  '--chart-2': '#4ade80',
  '--chart-3': '#f2b450',
  '--chart-4': '#b7a6ff',
  '--chart-5': '#8ad8e6',
};

/** 从当前 `document.documentElement` 计算样式提取 25+ 语义变量与图表色阶。 */
export function extractElloThemeVars(): {
  dark: boolean;
  vars: Record<string, string>;
} {
  if (
    typeof document === 'undefined' ||
    typeof getComputedStyle !== 'function'
  ) {
    return { dark: true, vars: { ...CHART_VARS_DARK } };
  }
  const root = document.documentElement;
  const dark = root.classList.contains('dark');
  const computed = getComputedStyle(root);
  const vars: Record<string, string> = {
    ...(dark ? CHART_VARS_DARK : CHART_VARS_LIGHT),
  };
  for (const token of ELLO_VISUAL_THEME_TOKENS) {
    const val = computed.getPropertyValue(token).trim();
    if (val) vars[token] = val;
  }
  return { dark, vars };
}

function buildThemeStyleCss(
  dark: boolean,
  vars: Record<string, string>,
): string {
  const decls = Object.entries(vars)
    .map(([k, v]) => `  ${k}: ${v};`)
    .join('\n');
  return `:root {\n  color-scheme: ${dark ? 'dark' : 'light'};\n${decls}\n}\nhtml, body { margin: 0; padding: 0; background: var(--card, transparent); color: var(--foreground, inherit); font-family: var(--font-sans, system-ui, sans-serif); }`;
}

function escapeHtmlAttr(value: string): string {
  return value.replaceAll('&', '&amp;').replaceAll('"', '&quot;');
}

/** 构造注入 CSP、首帧主题变量、高度上报器与 ping/pong 熔断脚本的完整 `srcDoc`。 */
export function buildElloVisualDocument(options: {
  html: string;
  channel: string;
  hasLocalImages: boolean;
  dark: boolean;
  themeVars: Record<string, string>;
  bootstrapNonce: string;
}): string {
  const csp = buildElloVisualCsp({
    hasLocalImages: options.hasLocalImages,
    bootstrapNonce: options.bootstrapNonce,
  });
  const themeCss = buildThemeStyleCss(options.dark, options.themeVars);
  const allowedHrefs = options.hasLocalImages
    ? JSON.stringify(extractStaticHrefWhitelist(options.html))
    : 'null';

  const bootstrapScript = `(function(){
  var CHANNEL = ${JSON.stringify(options.channel)};
  var ALLOWED_HREFS = ${allowedHrefs};
  var rafId = 0;
  function measureContentHeight() {
    var body = document.body;
    if (!body) return 0;
    var scrollY = window.scrollY || 0;
    var maxBottom = 0;
    var children = body.children;
    for (var i = 0; i < children.length; i++) {
      var el = children[i];
      if (el.tagName === 'SCRIPT' || el.tagName === 'STYLE') continue;
      var rect = el.getBoundingClientRect();
      var style = typeof getComputedStyle === 'function' ? getComputedStyle(el) : null;
      var marginBottom = style ? parseFloat(style.marginBottom) || 0 : 0;
      var bottom = rect.bottom + scrollY + marginBottom;
      if (bottom > maxBottom) maxBottom = bottom;
    }
    var bodyStyle = typeof getComputedStyle === 'function' ? getComputedStyle(body) : null;
    var paddingBottom = bodyStyle ? parseFloat(bodyStyle.paddingBottom) || 0 : 0;
    if (maxBottom > 0) {
      return Math.ceil(maxBottom + paddingBottom);
    }
    return Math.ceil(body.getBoundingClientRect().height || body.offsetHeight || 0);
  }
  function reportHeight() {
    rafId = 0;
    var h = measureContentHeight();
    if (window.parent && h > 0) {
      window.parent.postMessage({ type: 'ello-visual:height', channel: CHANNEL, height: h }, '*');
    }
  }
  function scheduleHeight() {
    if (!rafId) rafId = requestAnimationFrame(reportHeight);
  }
  if (${JSON.stringify(options.dark)} && document.documentElement) {
    document.documentElement.classList.add('dark');
  }
  window.addEventListener('message', function(ev) {
    var d = ev && ev.data;
    if (!d || d.channel !== CHANNEL) return;
    if (d.type === 'ello-visual:theme' && d.vars) {
      var styleEl = document.getElementById('ello-visual-theme');
      if (styleEl) {
        var lines = ['  color-scheme: ' + (d.dark ? 'dark' : 'light') + ';'];
        Object.keys(d.vars).forEach(function(k) {
          lines.push('  ' + k + ': ' + d.vars[k] + ';');
        });
        styleEl.textContent = ':root {\\n' + lines.join('\\n') + '\\n}\\nhtml, body { margin: 0; padding: 0; background: var(--card, transparent); color: var(--foreground, inherit); font-family: var(--font-sans, system-ui, sans-serif); }';
      }
      if (document.documentElement) {
        document.documentElement.classList.toggle('dark', !!d.dark);
      }
      scheduleHeight();
    } else if (d.type === 'ello-visual:ping') {
      if (window.parent) {
        window.parent.postMessage({ type: 'ello-visual:pong', channel: CHANNEL, seq: d.seq }, '*');
      }
    }
  });
  if (window.parent) {
    window.parent.postMessage({ type: 'ello-visual:ready', channel: CHANNEL }, '*');
  }
  if (ALLOWED_HREFS) {
    document.addEventListener('click', function(ev) {
      var a = ev.target && ev.target.closest ? ev.target.closest('a[href]') : null;
      if (!a) return;
      var href = a.getAttribute('href') || '';
      if (ALLOWED_HREFS.indexOf(href) === -1) {
        ev.preventDefault();
        ev.stopPropagation();
      }
    }, true);
  }
  if (typeof ResizeObserver === 'function') {
    var ro = new ResizeObserver(scheduleHeight);
    if (document.body) ro.observe(document.body);
    if (document.documentElement) ro.observe(document.documentElement);
  }
  if (typeof MutationObserver === 'function' && document.documentElement) {
    var mo = new MutationObserver(scheduleHeight);
    mo.observe(document.documentElement, { childList: true, subtree: true, attributes: true });
  }
  window.addEventListener('load', scheduleHeight);
  scheduleHeight();
})();`;

  const headInjection = `<meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${escapeHtmlAttr(csp)}"><style id="ello-visual-theme">${themeCss}</style>`;
  const bodyInjection = `<script nonce="${options.bootstrapNonce}">${bootstrapScript}</script>`;

  let doc = options.html;
  if (/<head[\s>]/i.test(doc)) {
    doc = doc.replace(/<head([^>]*)>/i, `<head$1>${headInjection}`);
  } else if (/<html[\s>]/i.test(doc)) {
    doc = doc.replace(
      /<html([^>]*)>/i,
      `<html$1><head>${headInjection}</head>`,
    );
  } else {
    doc = `<!doctype html><html${options.dark ? ' class="dark"' : ''}><head>${headInjection}</head><body>${doc}</body></html>`;
  }

  if (/<\/body>/i.test(doc)) {
    doc = doc.replace(/<\/body>/i, `${bodyInjection}</body>`);
  } else {
    doc = `${doc}${bodyInjection}`;
  }
  return doc;
}

/**
 * 高度治理器与等步长死循环熔断（防 `100vh` 增长反馈环）：
 * - 钳制在 `[80px, 4000px]`；
 * - 若连续 10 次在 `< 500ms` 间隔内出现相等正步长增长，立即熔断锁死高度。
 */
export class VisualHeightGovernor {
  private lastHeight: number;
  private lastTimestamp: number | null = null;
  private lastStep: number | null = null;
  private streak = 0;
  private tripped = false;

  constructor(initialHeight = 240) {
    this.lastHeight = VisualHeightGovernor.clamp(initialHeight);
  }

  static clamp(rawHeight: number): number {
    if (!Number.isFinite(rawHeight)) return ELLO_VISUAL_MIN_HEIGHT;
    return Math.min(
      ELLO_VISUAL_MAX_HEIGHT,
      Math.max(ELLO_VISUAL_MIN_HEIGHT, Math.round(rawHeight)),
    );
  }

  get isTripped(): boolean {
    return this.tripped;
  }

  get currentHeight(): number {
    return this.lastHeight;
  }

  update(
    rawHeight: number,
    nowMs: number = Date.now(),
  ): { height: number; tripped: boolean } {
    if (this.tripped) {
      return { height: this.lastHeight, tripped: true };
    }
    const next = VisualHeightGovernor.clamp(rawHeight);
    const delta = next - this.lastHeight;

    if (
      this.lastTimestamp !== null &&
      nowMs - this.lastTimestamp < 500 &&
      delta > 0
    ) {
      if (this.lastStep !== null && Math.abs(delta - this.lastStep) <= 2) {
        this.streak += 1;
      } else {
        this.lastStep = delta;
        this.streak = 1;
      }
      if (this.streak >= 10) {
        this.tripped = true;
        return { height: this.lastHeight, tripped: true };
      }
    } else if (
      delta <= 0 ||
      (this.lastTimestamp !== null && nowMs - this.lastTimestamp >= 500)
    ) {
      this.streak = 0;
      this.lastStep = null;
    }

    this.lastHeight = next;
    this.lastTimestamp = nowMs;
    return { height: this.lastHeight, tripped: false };
  }
}

/** 按 `revision` 缓存已稳定高度的有界 LRU，避免列表滚动跳动。 */
const revisionHeightCache = new Map<string, number>();
const MAX_REVISION_CACHE = 128;

export function getCachedVisualHeight(
  revision: string | undefined,
): number | null {
  if (!revision) return null;
  return revisionHeightCache.get(revision) ?? null;
}

export function setCachedVisualHeight(
  revision: string | undefined,
  height: number,
): void {
  if (!revision) return;
  if (revisionHeightCache.has(revision)) {
    revisionHeightCache.delete(revision);
  } else if (revisionHeightCache.size >= MAX_REVISION_CACHE) {
    const oldest = revisionHeightCache.keys().next().value;
    if (oldest) revisionHeightCache.delete(oldest);
  }
  revisionHeightCache.set(revision, VisualHeightGovernor.clamp(height));
}
