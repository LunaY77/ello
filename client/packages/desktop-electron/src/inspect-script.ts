import { randomBytes, timingSafeEqual } from 'node:crypto';

import type { ElectronRectangle } from './electron-types.js';

/** 网页内锚定批注浮窗（新增与编辑）的双语文案配置。 */
export interface InspectUiLabels {
  placeholder?: string;
  cancelLabel?: string;
  submitLabel?: string;
  deleteLabel?: string;
  saveLabel?: string;
}

/** 网页元素批注提交完成后回传给渲染器的结构化载荷。 */
export interface BrowserElementCommentPayload {
  id: string;
  browser_tab_id: string;
  url: string;
  pageTitle: string;
  faviconUrl: string;
  tagName: string;
  idAttr: string;
  className: string;
  cssSelector: string;
  textSnippet: string;
  rect: ElectronRectangle;
  comment: string;
  screenshotDataUrl: string;
  createdAt: string;
}

/** 由渲染器同步到主进程及目标页面的已存批注 Pin 数据。 */
export interface BrowserSyncedCommentPin {
  id: string;
  url: string;
  cssSelector: string;
  comment: string;
  rect?: ElectronRectangle;
}

/** 网页内 Pin 浮窗编辑保存后回传给渲染器的更新载荷。 */
export interface BrowserElementCommentUpdatedPayload {
  browser_tab_id: string;
  id: string;
  comment: string;
}

/** 网页内 Pin 浮窗删除批注后回传给渲染器的删除载荷。 */
export interface BrowserElementCommentDeletedPayload {
  browser_tab_id: string;
  id: string;
}

export type ParsedInspectConsoleMessage =
  | { kind: 'cancelled' }
  | { kind: 'picked' }
  | {
      kind: 'comment';
      url: string;
      pageTitle: string;
      faviconUrl: string;
      tagName: string;
      idAttr: string;
      className: string;
      cssSelector: string;
      textSnippet: string;
      rect: ElectronRectangle;
      comment: string;
    };

export type ParsedPinConsoleMessage =
  | { kind: 'update'; id: string; comment: string }
  | { kind: 'delete'; id: string }
  | { kind: 'focus-closed' };

const INSPECT_MSG_PREFIX = '__ELLO_INSPECT_';
const PIN_MSG_PREFIX = '__ELLO_PIN_';
const MSG_SEP = '__:';

/** 生成每次开启元素拾取或 Pin 同步时的一次性 128-bit 防伪造 Nonce。 */
export function generateInspectNonce(): string {
  return randomBytes(16).toString('hex');
}

/** 将目标矩形加边距并安全裁剪至视口范围，确保 `capturePage(rect)` 坐标有效。 */
export function clampCaptureRect(
  rect: ElectronRectangle,
  viewport: { width: number; height: number },
  paddingPx = 0,
): ElectronRectangle | undefined {
  const maxW = Math.max(0, Math.round(viewport.width));
  const maxH = Math.max(0, Math.round(viewport.height));
  if (maxW <= 0 || maxH <= 0) return undefined;

  const rawX = Number.isFinite(rect.x) ? rect.x : 0;
  const rawY = Number.isFinite(rect.y) ? rect.y : 0;
  const rawW = Number.isFinite(rect.width) ? rect.width : 0;
  const rawH = Number.isFinite(rect.height) ? rect.height : 0;
  if (rawW <= 0 || rawH <= 0) return undefined;

  const x1 = Math.max(0, Math.min(maxW - 1, Math.floor(rawX - paddingPx)));
  const y1 = Math.max(0, Math.min(maxH - 1, Math.floor(rawY - paddingPx)));
  const x2 = Math.max(
    x1 + 1,
    Math.min(maxW, Math.ceil(rawX + rawW + paddingPx)),
  );
  const y2 = Math.max(
    y1 + 1,
    Math.min(maxH, Math.ceil(rawY + rawH + paddingPx)),
  );

  return {
    x: x1,
    y: y1,
    width: Math.max(1, x2 - x1),
    height: Math.max(1, y2 - y1),
  };
}

function verifyNonceConstantTime(presented: string, expected: string): boolean {
  const a = Buffer.from(presented, 'utf8');
  const b = Buffer.from(expected, 'utf8');
  if (a.length !== b.length || a.length === 0) return false;
  return timingSafeEqual(a, b);
}

/** 归一化 URL 用于判断两条 URL 是否属于同一页面（忽略尾部斜杠与 hash 差异）。 */
export function normalizeCommentPageKey(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    const trimmedPath = parsed.pathname.replace(/\/+$/, '') || '/';
    return `${parsed.origin}${trimmedPath}${parsed.search}`;
  } catch {
    return rawUrl.trim().replace(/\/+$/, '');
  }
}

function parseNoncePrefixedJson(
  message: string,
  prefix: string,
  expectedNonce: string | null,
): Record<string, unknown> | null {
  if (!expectedNonce) return null;
  if (!message.startsWith(prefix)) return null;
  const sepIndex = message.indexOf(MSG_SEP, prefix.length);
  if (sepIndex < 0) return null;

  const presentedNonce = message.slice(prefix.length, sepIndex);
  if (!verifyNonceConstantTime(presentedNonce, expectedNonce)) {
    return null;
  }

  let raw: unknown;
  try {
    raw = JSON.parse(message.slice(sepIndex + MSG_SEP.length));
  } catch {
    return null;
  }
  if (!raw || typeof raw !== 'object') return null;
  return raw as Record<string, unknown>;
}

/** 严格常量时间校验 Nonce 前缀并解析来自 Closed Shadow DOM 拾取层的结构化消息。 */
export function parseInspectConsoleMessage(
  message: string,
  expectedNonce: string | null,
): ParsedInspectConsoleMessage | null {
  const record = parseNoncePrefixedJson(
    message,
    INSPECT_MSG_PREFIX,
    expectedNonce,
  );
  if (!record) return null;
  if (record.kind === 'cancelled') {
    return { kind: 'cancelled' };
  }
  if (record.kind === 'picked') {
    return { kind: 'picked' };
  }
  if (record.kind !== 'comment') return null;

  const comment =
    typeof record.comment === 'string'
      ? record.comment.trim().slice(0, 4000)
      : '';
  if (!comment) return null;

  const rectRaw = record.rect;
  if (!rectRaw || typeof rectRaw !== 'object') return null;
  const r = rectRaw as Record<string, unknown>;
  const toNum = (v: unknown): number =>
    typeof v === 'number' && Number.isFinite(v)
      ? Math.max(0, Math.round(v))
      : 0;

  return {
    kind: 'comment',
    url: typeof record.url === 'string' ? record.url : '',
    pageTitle: typeof record.pageTitle === 'string' ? record.pageTitle : '',
    faviconUrl:
      typeof record.faviconUrl === 'string'
        ? record.faviconUrl.slice(0, 512)
        : '',
    tagName:
      typeof record.tagName === 'string'
        ? record.tagName.toLowerCase().slice(0, 48)
        : 'element',
    idAttr:
      typeof record.idAttr === 'string'
        ? record.idAttr.slice(0, 80)
        : typeof record.id === 'string'
          ? record.id.slice(0, 80)
          : '',
    className:
      typeof record.className === 'string'
        ? record.className.slice(0, 160)
        : '',
    cssSelector:
      typeof record.cssSelector === 'string'
        ? record.cssSelector.slice(0, 200)
        : '',
    textSnippet:
      typeof record.textSnippet === 'string'
        ? record.textSnippet.replace(/\s+/g, ' ').trim().slice(0, 120)
        : '',
    rect: {
      x: toNum(r.x),
      y: toNum(r.y),
      width: toNum(r.width),
      height: toNum(r.height),
    },
    comment,
  };
}

/** 严格常量时间校验 Nonce 前缀并解析来自右侧边缘批注 Pin 浮窗的编辑/删除消息。 */
export function parsePinConsoleMessage(
  message: string,
  expectedNonce: string | null,
): ParsedPinConsoleMessage | null {
  const record = parseNoncePrefixedJson(message, PIN_MSG_PREFIX, expectedNonce);
  if (!record) return null;
  if (record.kind === 'focus-closed') {
    return { kind: 'focus-closed' };
  }
  const id = typeof record.id === 'string' ? record.id.trim().slice(0, 80) : '';
  if (!id) return null;
  if (record.kind === 'delete') {
    return { kind: 'delete', id };
  }
  if (record.kind === 'update') {
    const comment =
      typeof record.comment === 'string'
        ? record.comment.trim().slice(0, 4000)
        : '';
    if (!comment) return null;
    return { kind: 'update', id, comment };
  }
  return null;
}

/**
 * 生成注入目标网页的自包含 Closed Shadow DOM 拾取与原地锚定批注浮窗脚本
 * （零 `window.elloDesktop` / Node 权限暴露，提交或取消时 100% 清理 DOM 与监听）。
 */
export function buildEnableInspectScript(
  nonce: string,
  labels?: InspectUiLabels,
): string {
  const safeNonce = JSON.stringify(nonce);
  const safeLabels = JSON.stringify({
    placeholder: labels?.placeholder?.trim() || 'Leave a comment',
    cancelLabel: labels?.cancelLabel?.trim() || 'Cancel',
    submitLabel: labels?.submitLabel?.trim() || 'Add Comment',
  });

  return `(function(nonce, labels){
    var key = '__elloInspectCleanup_' + nonce;
    if (typeof window[key] === 'function') { window[key](); }
    var prevKey = window.__elloInspectActiveKey;
    if (prevKey && typeof window[prevKey] === 'function') { window[prevKey](); }

    var host = document.createElement('div');
    host.setAttribute('data-ello-inspect-host', '1');
    host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
    var shadow = host.attachShadow({ mode: 'closed' });

    var styleEl = document.createElement('style');
    styleEl.textContent = [
      ':host{all:initial;}',
      '.box{position:fixed;display:none;box-sizing:border-box;border:2px solid #3b82f6;background:rgba(59,130,246,0.12);border-radius:4px;pointer-events:none;transition:none;}',
      '.tag{position:fixed;display:none;max-width:320px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;padding:2px 7px;border-radius:4px;background:rgba(15,23,42,0.92);color:#f8fafc;font:500 11px/1.35 ui-monospace,SFMono-Regular,Menlo,monospace;pointer-events:none;box-shadow:0 2px 8px rgba(0,0,0,0.28);}',
      '.shield{position:fixed;inset:0;display:none;pointer-events:auto;background:transparent;}',
      '.popover{position:fixed;display:none;width:324px;max-width:calc(100vw - 16px);box-sizing:border-box;border-radius:12px;border:1px solid rgba(255,255,255,0.14);background:#1b1d22;color:#f4f4f5;box-shadow:0 14px 36px rgba(0,0,0,0.48),0 2px 8px rgba(0,0,0,0.28);padding:10px 12px 10px;pointer-events:auto;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;}',
      '.textarea{display:block;width:100%;min-height:48px;max-height:120px;box-sizing:border-box;resize:none;border:1px solid rgba(255,255,255,0.12);border-radius:8px;outline:none;background:rgba(255,255,255,0.06);color:#f4f4f5;font:400 13px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:7px 9px;margin:0;}',
      '.textarea::placeholder{color:rgba(244,244,245,0.46);}',
      '.footer{display:flex;align-items:center;justify-content:flex-end;gap:8px;margin-top:8px;}',
      '.selector{margin-right:auto;max-width:118px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font:500 11px/1.3 ui-monospace,SFMono-Regular,Menlo,monospace;color:rgba(244,244,245,0.52);}',
      '.btn{appearance:none;border-radius:9999px;font:500 12px/1 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:7px 12px;cursor:pointer;border:1px solid transparent;transition:background-color 120ms ease,opacity 120ms ease;}',
      '.btn-cancel{background:transparent;color:rgba(244,244,245,0.78);}',
      '.btn-cancel:hover{background:rgba(255,255,255,0.08);color:#ffffff;}',
      '.btn-submit{background:#2563eb;color:#ffffff;}',
      '.btn-submit:hover:not(:disabled){background:#1d4ed8;}',
      '.btn-submit:disabled{opacity:0.42;cursor:not-allowed;}'
    ].join('');

    var box = document.createElement('div');
    box.className = 'box';
    var label = document.createElement('div');
    label.className = 'tag';
    var shield = document.createElement('div');
    shield.className = 'shield';

    var popover = document.createElement('div');
    popover.className = 'popover';
    popover.setAttribute('role', 'dialog');
    popover.setAttribute('aria-label', labels.placeholder);

    var textarea = document.createElement('textarea');
    textarea.className = 'textarea';
    textarea.rows = 2;
    textarea.placeholder = labels.placeholder;

    var footer = document.createElement('div');
    footer.className = 'footer';

    var selectorEl = document.createElement('span');
    selectorEl.className = 'selector';

    var cancelBtn = document.createElement('button');
    cancelBtn.type = 'button';
    cancelBtn.className = 'btn btn-cancel';
    cancelBtn.textContent = labels.cancelLabel;

    var submitBtn = document.createElement('button');
    submitBtn.type = 'button';
    submitBtn.className = 'btn btn-submit';
    submitBtn.textContent = labels.submitLabel;
    submitBtn.disabled = true;

    footer.appendChild(selectorEl);
    footer.appendChild(cancelBtn);
    footer.appendChild(submitBtn);
    popover.appendChild(textarea);
    popover.appendChild(footer);

    shadow.appendChild(styleEl);
    shadow.appendChild(box);
    shadow.appendChild(label);
    shadow.appendChild(shield);
    shadow.appendChild(popover);
    (document.documentElement || document.body).appendChild(host);

    var prevCursor = document.documentElement ? document.documentElement.style.cursor : '';
    if (document.documentElement) { document.documentElement.style.cursor = 'crosshair'; }
    var locked = false;
    var pickedMeta = null;

    function detectFavicon() {
      try {
        var link = document.querySelector('link[rel="icon"], link[rel="shortcut icon"], link[rel*="icon"]');
        if (link && link.href) return String(link.href);
        if (window.location && window.location.origin && /^https?:/.test(window.location.origin)) {
          return window.location.origin + '/favicon.ico';
        }
      } catch (e) {}
      return '';
    }

    function buildSelector(el) {
      if (!el || el.nodeType !== 1) return '';
      var tag = (el.tagName || 'div').toLowerCase();
      if (el.id) return '#' + el.id;
      var parts = [];
      var cur = el;
      var depth = 0;
      while (cur && cur.nodeType === 1 && depth < 4) {
        var t = (cur.tagName || '').toLowerCase();
        if (!t || t === 'html' || t === 'body') break;
        if (cur.id) {
          parts.unshift('#' + cur.id);
          break;
        }
        var ariaLabel = cur.getAttribute ? cur.getAttribute('aria-label') : '';
        if (ariaLabel && ariaLabel.length <= 40 && depth === 0) {
          parts.unshift(t + '[aria-label="' + ariaLabel.replace(/"/g, '\\\\"') + '"]');
          cur = cur.parentElement;
          depth += 1;
          continue;
        }
        var clsList = typeof cur.className === 'string'
          ? cur.className.trim().split(/\\s+/).filter(Boolean).slice(0, 2)
          : [];
        var seg = t + (clsList.length ? '.' + clsList.join('.') : '');
        var parent = cur.parentElement;
        if (parent) {
          var siblings = Array.prototype.filter.call(parent.children, function(c){ return c.tagName === cur.tagName; });
          if (siblings.length > 1) {
            seg += ':nth-of-type(' + (siblings.indexOf(cur) + 1) + ')';
          }
        }
        parts.unshift(seg);
        cur = parent;
        depth += 1;
      }
      return parts.join(' > ') || tag;
    }

    function shortTag(el) {
      var tag = (el.tagName || 'div').toLowerCase();
      if (el.id) return '<' + tag + '#' + el.id + '>';
      var cls = typeof el.className === 'string'
        ? el.className.trim().split(/\\s+/).filter(Boolean)[0]
        : '';
      return '<' + tag + (cls ? '.' + cls : '') + '>';
    }

    function updateOverlay(el) {
      if (!el || el === host || el.getAttribute && el.getAttribute('data-ello-pins-host') === '1' || el === document.documentElement || el === document.body) {
        box.style.display = 'none';
        label.style.display = 'none';
        return;
      }
      var r = el.getBoundingClientRect();
      if (r.width <= 0 || r.height <= 0) {
        box.style.display = 'none';
        label.style.display = 'none';
        return;
      }
      box.style.display = 'block';
      box.style.left = Math.round(r.left) + 'px';
      box.style.top = Math.round(r.top) + 'px';
      box.style.width = Math.round(r.width) + 'px';
      box.style.height = Math.round(r.height) + 'px';

      label.style.display = 'block';
      label.textContent = shortTag(el) + ' · ' + Math.round(r.width) + '×' + Math.round(r.height);
      var topPos = r.top >= 28 ? r.top - 24 : Math.min(window.innerHeight - 24, r.bottom + 6);
      var leftPos = Math.max(6, Math.min(window.innerWidth - 200, r.left));
      label.style.top = Math.round(Math.max(4, topPos)) + 'px';
      label.style.left = Math.round(leftPos) + 'px';
    }

    function positionPopover(r) {
      popover.style.display = 'block';
      var popRect = popover.getBoundingClientRect();
      var popW = Math.max(240, Math.round(popRect.width || 324));
      var popH = Math.max(106, Math.round(popRect.height || 118));
      var spaceBelow = window.innerHeight - r.bottom;
      var topPos = spaceBelow >= popH + 16
        ? r.bottom + 8
        : Math.max(8, r.top - popH - 8);
      if (topPos + popH > window.innerHeight - 8) {
        topPos = Math.max(8, window.innerHeight - popH - 8);
      }
      var leftPos = Math.max(8, Math.min(window.innerWidth - popW - 8, r.left));
      popover.style.top = Math.round(topPos) + 'px';
      popover.style.left = Math.round(leftPos) + 'px';
    }

    function detachPickListeners() {
      window.removeEventListener('mousemove', onMove, true);
      window.removeEventListener('mousedown', blockPointer, true);
      window.removeEventListener('pointerdown', blockPointer, true);
      window.removeEventListener('mouseup', blockPointer, true);
      window.removeEventListener('click', onClick, true);
    }

    function cleanup(emitCancel) {
      detachPickListeners();
      window.removeEventListener('keydown', onKeyDown, true);
      if (document.documentElement) { document.documentElement.style.cursor = prevCursor; }
      if (host.parentNode) { host.parentNode.removeChild(host); }
      try { delete window[key]; } catch (e) { window[key] = undefined; }
      if (window.__elloInspectActiveKey === key) {
        try { delete window.__elloInspectActiveKey; } catch (e) { window.__elloInspectActiveKey = undefined; }
      }
      if (emitCancel) {
        console.debug('__ELLO_INSPECT_' + nonce + '__:' + JSON.stringify({ kind: 'cancelled' }));
      }
    }

    function submitComment() {
      if (!pickedMeta) return;
      var value = textarea.value.trim();
      if (!value) return;
      var payload = {
        kind: 'comment',
        url: pickedMeta.url,
        pageTitle: pickedMeta.pageTitle,
        faviconUrl: pickedMeta.faviconUrl,
        tagName: pickedMeta.tagName,
        idAttr: pickedMeta.idAttr,
        className: pickedMeta.className,
        cssSelector: pickedMeta.cssSelector,
        textSnippet: pickedMeta.textSnippet,
        rect: pickedMeta.rect,
        comment: value
      };
      cleanup(false);
      console.debug('__ELLO_INSPECT_' + nonce + '__:' + JSON.stringify(payload));
    }

    textarea.addEventListener('input', function() {
      submitBtn.disabled = textarea.value.trim().length === 0;
      textarea.style.height = 'auto';
      textarea.style.height = Math.min(120, Math.max(48, textarea.scrollHeight)) + 'px';
    });

    textarea.addEventListener('keydown', function(ev) {
      if (ev.key === 'Escape') {
        ev.preventDefault();
        ev.stopPropagation();
        cleanup(true);
        return;
      }
      if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) {
        ev.preventDefault();
        ev.stopPropagation();
        submitComment();
      }
    });

    cancelBtn.addEventListener('click', function(ev) {
      ev.preventDefault();
      ev.stopPropagation();
      cleanup(true);
    });

    submitBtn.addEventListener('click', function(ev) {
      ev.preventDefault();
      ev.stopPropagation();
      submitComment();
    });

    shield.addEventListener('mousedown', function(ev) {
      ev.preventDefault();
      ev.stopPropagation();
      textarea.focus();
    });

    function onMove(ev) {
      if (locked) return;
      var target = document.elementFromPoint(ev.clientX, ev.clientY);
      updateOverlay(target);
    }

    function blockPointer(ev) {
      if (locked) return;
      ev.preventDefault();
      ev.stopPropagation();
      ev.stopImmediatePropagation();
    }

    function onClick(ev) {
      if (locked) return;
      ev.preventDefault();
      ev.stopPropagation();
      ev.stopImmediatePropagation();
      var target = document.elementFromPoint(ev.clientX, ev.clientY) || ev.target;
      if (!target || target.nodeType !== 1) return;
      locked = true;
      detachPickListeners();
      if (document.documentElement) { document.documentElement.style.cursor = prevCursor; }
      updateOverlay(target);

      var r = target.getBoundingClientRect();
      var selector = buildSelector(target);
      var text = (target.getAttribute('alt') || target.innerText || target.textContent || target.getAttribute('aria-label') || target.getAttribute('placeholder') || target.getAttribute('value') || '').replace(/\\s+/g, ' ').trim().slice(0, 120);
      pickedMeta = {
        url: String(window.location.href || ''),
        pageTitle: String(document.title || ''),
        faviconUrl: detectFavicon(),
        tagName: String(target.tagName || '').toLowerCase(),
        idAttr: String(target.id || ''),
        className: typeof target.className === 'string' ? target.className.trim().slice(0, 160) : '',
        cssSelector: selector,
        textSnippet: text,
        rect: {
          x: Math.max(0, Math.round(r.left)),
          y: Math.max(0, Math.round(r.top)),
          width: Math.max(1, Math.round(r.width)),
          height: Math.max(1, Math.round(r.height))
        }
      };

      selectorEl.textContent = selector;
      selectorEl.title = selector;
      shield.style.display = 'block';
      positionPopover(r);
      textarea.focus();
      requestAnimationFrame(function() { textarea.focus(); });

      console.debug('__ELLO_INSPECT_' + nonce + '__:' + JSON.stringify({ kind: 'picked' }));
    }

    function onKeyDown(ev) {
      if (ev.key === 'Escape') {
        ev.preventDefault();
        ev.stopPropagation();
        ev.stopImmediatePropagation();
        cleanup(true);
      }
    }

    window.addEventListener('mousemove', onMove, true);
    window.addEventListener('mousedown', blockPointer, true);
    window.addEventListener('pointerdown', blockPointer, true);
    window.addEventListener('mouseup', blockPointer, true);
    window.addEventListener('click', onClick, true);
    window.addEventListener('keydown', onKeyDown, true);
    window[key] = function() { cleanup(false); };
    window.__elloInspectActiveKey = key;
    return true;
  })(${safeNonce}, ${safeLabels});`;
}

/** 生成 100% 清理拾取层 DOM 与监听器的脚本。 */
export function buildDisableInspectScript(nonce: string | null): string {
  const safeNonce = JSON.stringify(nonce ?? '');
  return `(function(nonce){
    var key = nonce ? '__elloInspectCleanup_' + nonce : window.__elloInspectActiveKey;
    if (key && typeof window[key] === 'function') { window[key](); }
    var hosts = document.querySelectorAll('[data-ello-inspect-host="1"]');
    for (var i = 0; i < hosts.length; i += 1) {
      if (hosts[i].parentNode) hosts[i].parentNode.removeChild(hosts[i]);
    }
    return true;
  })(${safeNonce});`;
}

/**
 * 生成注入目标网页的 Closed Shadow DOM 右侧边缘批注 Pin 图标 + 原地编辑浮窗（`Delete / Cancel / Save Comment`）脚本。
 * 随 `scroll`/`resize` 实时跟踪目标元素 Y 轴位置，严格使用 128-bit `pinNonce` 通信，零 `window.elloDesktop` 暴露。
 */
export function buildSyncPinsScript(
  pinNonce: string,
  pins: readonly BrowserSyncedCommentPin[],
  focusCommentId: string | null,
  labels?: InspectUiLabels,
): string {
  const safeNonce = JSON.stringify(pinNonce);
  const safePins = JSON.stringify(
    pins.map((item) => ({
      id: item.id,
      cssSelector: item.cssSelector,
      comment: item.comment,
      rectY: item.rect?.y ?? null,
    })),
  );
  const safeFocusId = JSON.stringify(focusCommentId);
  const safeLabels = JSON.stringify({
    placeholder: labels?.placeholder?.trim() || 'Leave a comment',
    cancelLabel: labels?.cancelLabel?.trim() || 'Cancel',
    deleteLabel: labels?.deleteLabel?.trim() || 'Delete',
    saveLabel: labels?.saveLabel?.trim() || 'Save Comment',
  });

  return `(function(nonce, pins, focusId, labels){
    var prevKey = window.__elloPinsActiveKey;
    if (prevKey && typeof window[prevKey] === 'function') { window[prevKey](); }
    var oldHosts = document.querySelectorAll('[data-ello-pins-host="1"]');
    for (var i = 0; i < oldHosts.length; i += 1) {
      if (oldHosts[i].parentNode) oldHosts[i].parentNode.removeChild(oldHosts[i]);
    }
    if (!pins || pins.length === 0) return true;

    var key = '__elloPinsCleanup_' + nonce;
    var host = document.createElement('div');
    host.setAttribute('data-ello-pins-host', '1');
    host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483646;';
    var shadow = host.attachShadow({ mode: 'closed' });

    var styleEl = document.createElement('style');
    styleEl.textContent = [
      ':host{all:initial;}',
      '.highlight{position:fixed;display:none;box-sizing:border-box;border:2px solid rgba(59,130,246,0.85);background:rgba(59,130,246,0.08);border-radius:6px;pointer-events:none;}',
      '.pin{position:fixed;right:12px;width:26px;height:26px;display:inline-flex;align-items:center;justify-content:center;border-radius:7px;border:1px solid rgba(255,255,255,0.16);background:rgba(30,32,38,0.86);color:rgba(244,244,245,0.78);cursor:pointer;pointer-events:auto;box-shadow:0 2px 8px rgba(0,0,0,0.32);padding:0;transition:background-color 140ms ease,border-color 140ms ease,box-shadow 140ms ease,color 140ms ease;}',
      '.pin:hover{background:rgba(46,50,60,0.96);color:#ffffff;border-color:rgba(255,255,255,0.28);}',
      '.pin.active{background:#2563eb;border-color:#60a5fa;color:#ffffff;box-shadow:0 0 0 3px rgba(37,99,235,0.34),0 4px 14px rgba(37,99,235,0.48);}',
      '.pin svg{width:13px;height:13px;display:block;}',
      '.editor{position:fixed;display:none;right:48px;width:360px;max-width:calc(100vw - 64px);box-sizing:border-box;border-radius:12px;border:1px solid rgba(255,255,255,0.14);background:#1b1d22;color:#f4f4f5;box-shadow:0 16px 40px rgba(0,0,0,0.52),0 2px 10px rgba(0,0,0,0.3);padding:10px 12px;pointer-events:auto;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;}',
      '.textarea{display:block;width:100%;min-height:42px;max-height:132px;box-sizing:border-box;resize:none;border:1px solid rgba(255,255,255,0.12);border-radius:8px;outline:none;background:rgba(255,255,255,0.07);color:#f4f4f5;font:400 13px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:7px 10px;margin:0;}',
      '.textarea:focus{border-color:rgba(96,165,250,0.6);}',
      '.textarea::placeholder{color:rgba(244,244,245,0.45);}',
      '.actions{display:flex;align-items:center;justify-content:space-between;gap:8px;margin-top:9px;}',
      '.right-actions{display:flex;align-items:center;gap:6px;}',
      '.btn{appearance:none;border-radius:9999px;font:500 12px/1 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;padding:7px 12px;cursor:pointer;border:1px solid transparent;transition:background-color 120ms ease,color 120ms ease,opacity 120ms ease;}',
      '.btn-delete{background:transparent;color:rgba(244,244,245,0.68);padding-left:6px;padding-right:8px;}',
      '.btn-delete:hover{background:rgba(239,68,68,0.14);color:#f87171;}',
      '.btn-cancel{background:transparent;color:rgba(244,244,245,0.78);}',
      '.btn-cancel:hover{background:rgba(255,255,255,0.08);color:#ffffff;}',
      '.btn-save{background:#2563eb;color:#ffffff;}',
      '.btn-save:hover:not(:disabled){background:#1d4ed8;}',
      '.btn-save:disabled{opacity:0.42;cursor:not-allowed;}'
    ].join('');

    var highlight = document.createElement('div');
    highlight.className = 'highlight';
    shadow.appendChild(styleEl);
    shadow.appendChild(highlight);

    var editor = document.createElement('div');
    editor.className = 'editor';
    editor.setAttribute('role', 'dialog');
    editor.setAttribute('aria-label', labels.saveLabel);

    var textarea = document.createElement('textarea');
    textarea.className = 'textarea';
    textarea.rows = 1;
    textarea.placeholder = labels.placeholder;

    var actions = document.createElement('div');
    actions.className = 'actions';

    var deleteBtn = document.createElement('button');
    deleteBtn.type = 'button';
    deleteBtn.className = 'btn btn-delete';
    deleteBtn.textContent = labels.deleteLabel;

    var rightActions = document.createElement('div');
    rightActions.className = 'right-actions';

    var cancelBtn = document.createElement('button');
    cancelBtn.type = 'button';
    cancelBtn.className = 'btn btn-cancel';
    cancelBtn.textContent = labels.cancelLabel;

    var saveBtn = document.createElement('button');
    saveBtn.type = 'button';
    saveBtn.className = 'btn btn-save';
    saveBtn.textContent = labels.saveLabel;

    rightActions.appendChild(cancelBtn);
    rightActions.appendChild(saveBtn);
    actions.appendChild(deleteBtn);
    actions.appendChild(rightActions);
    editor.appendChild(textarea);
    editor.appendChild(actions);

    var pinSvg = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>';

    var activeId = null;
    var pinNodes = [];
    var rafId = 0;

    function resolveTarget(selector) {
      if (!selector) return null;
      try { return document.querySelector(selector); } catch (e) { return null; }
    }

    function computeY(pin) {
      var target = resolveTarget(pin.cssSelector);
      if (target) {
        var r = target.getBoundingClientRect();
        if (r.width > 0 || r.height > 0) {
          return Math.round(r.top + Math.min(12, r.height / 2));
        }
      }
      if (typeof pin.rectY === 'number' && Number.isFinite(pin.rectY)) {
        return Math.round(pin.rectY);
      }
      return 84;
    }

    function updatePositions() {
      rafId = 0;
      var maxTop = Math.max(16, window.innerHeight - 38);
      var used = [];
      for (var j = 0; j < pinNodes.length; j += 1) {
        var entry = pinNodes[j];
        var y = Math.max(12, Math.min(maxTop, computeY(entry.pin)));
        for (var u = 0; u < used.length; u += 1) {
          if (Math.abs(used[u] - y) < 30) {
            y = Math.min(maxTop, used[u] + 32);
          }
        }
        used.push(y);
        entry.y = y;
        entry.btn.style.top = y + 'px';
        entry.btn.className = entry.pin.id === activeId ? 'pin active' : 'pin';
      }
      if (activeId) {
        var activeEntry = pinNodes.find(function(item) { return item.pin.id === activeId; });
        if (activeEntry) {
          var targetEl = resolveTarget(activeEntry.pin.cssSelector);
          if (targetEl) {
            var tr = targetEl.getBoundingClientRect();
            if (tr.width > 0 && tr.height > 0) {
              highlight.style.display = 'block';
              highlight.style.left = Math.round(tr.left) + 'px';
              highlight.style.top = Math.round(tr.top) + 'px';
              highlight.style.width = Math.round(tr.width) + 'px';
              highlight.style.height = Math.round(tr.height) + 'px';
            } else {
              highlight.style.display = 'none';
            }
          } else {
            highlight.style.display = 'none';
          }
          var edRect = editor.getBoundingClientRect();
          var edH = Math.max(96, Math.round(edRect.height || 104));
          var edTop = Math.max(10, Math.min(window.innerHeight - edH - 10, activeEntry.y - 4));
          editor.style.top = edTop + 'px';
        }
      } else {
        highlight.style.display = 'none';
      }
    }

    function scheduleLayout() {
      if (!rafId) {
        rafId = requestAnimationFrame(updatePositions);
      }
    }

    function closeEditor(notify) {
      activeId = null;
      editor.style.display = 'none';
      highlight.style.display = 'none';
      updatePositions();
      if (notify) {
        console.debug('__ELLO_PIN_' + nonce + '__:' + JSON.stringify({ kind: 'focus-closed' }));
      }
    }

    function openEditor(id, shouldScroll) {
      var entry = pinNodes.find(function(item) { return item.pin.id === id; });
      if (!entry) return;
      activeId = id;
      if (shouldScroll) {
        var target = resolveTarget(entry.pin.cssSelector);
        if (target && typeof target.scrollIntoView === 'function') {
          var tr = target.getBoundingClientRect();
          if (tr.top < 16 || tr.bottom > window.innerHeight - 16) {
            target.scrollIntoView({ behavior: 'smooth', block: 'center' });
          }
        }
      }
      textarea.value = entry.pin.comment || '';
      saveBtn.disabled = textarea.value.trim().length === 0;
      editor.style.display = 'block';
      textarea.style.height = 'auto';
      textarea.style.height = Math.min(132, Math.max(42, textarea.scrollHeight)) + 'px';
      updatePositions();
      textarea.focus();
      textarea.setSelectionRange(textarea.value.length, textarea.value.length);
      requestAnimationFrame(function() {
        updatePositions();
        textarea.focus();
      });
    }

    function commitUpdate() {
      if (!activeId) return;
      var value = textarea.value.trim();
      if (!value) return;
      var entry = pinNodes.find(function(item) { return item.pin.id === activeId; });
      if (entry) {
        entry.pin.comment = value;
        entry.btn.title = value;
      }
      var updatedId = activeId;
      closeEditor(false);
      console.debug('__ELLO_PIN_' + nonce + '__:' + JSON.stringify({
        kind: 'update',
        id: updatedId,
        comment: value
      }));
    }

    function commitDelete() {
      if (!activeId) return;
      var deletedId = activeId;
      var idx = pinNodes.findIndex(function(item) { return item.pin.id === deletedId; });
      if (idx >= 0) {
        var removed = pinNodes[idx];
        if (removed.btn.parentNode) removed.btn.parentNode.removeChild(removed.btn);
        pinNodes.splice(idx, 1);
      }
      closeEditor(false);
      console.debug('__ELLO_PIN_' + nonce + '__:' + JSON.stringify({
        kind: 'delete',
        id: deletedId
      }));
    }

    for (var k = 0; k < pins.length; k += 1) {
      (function(pin) {
        var btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'pin';
        btn.setAttribute('data-pin-id', pin.id);
        btn.setAttribute('aria-label', pin.comment || 'Comment');
        btn.title = pin.comment || '';
        btn.innerHTML = pinSvg;
        btn.addEventListener('click', function(ev) {
          ev.preventDefault();
          ev.stopPropagation();
          if (activeId === pin.id) {
            closeEditor(true);
          } else {
            openEditor(pin.id, true);
          }
        });
        shadow.appendChild(btn);
        pinNodes.push({ pin: pin, btn: btn, y: 84 });
      })(pins[k]);
    }

    shadow.appendChild(editor);
    (document.documentElement || document.body).appendChild(host);

    textarea.addEventListener('input', function() {
      saveBtn.disabled = textarea.value.trim().length === 0;
      textarea.style.height = 'auto';
      textarea.style.height = Math.min(132, Math.max(42, textarea.scrollHeight)) + 'px';
    });

    textarea.addEventListener('keydown', function(ev) {
      if (ev.key === 'Escape') {
        ev.preventDefault();
        ev.stopPropagation();
        closeEditor(true);
        return;
      }
      if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) {
        ev.preventDefault();
        ev.stopPropagation();
        commitUpdate();
      }
    });

    deleteBtn.addEventListener('click', function(ev) {
      ev.preventDefault();
      ev.stopPropagation();
      commitDelete();
    });

    cancelBtn.addEventListener('click', function(ev) {
      ev.preventDefault();
      ev.stopPropagation();
      closeEditor(true);
    });

    saveBtn.addEventListener('click', function(ev) {
      ev.preventDefault();
      ev.stopPropagation();
      commitUpdate();
    });

    function onGlobalKeyDown(ev) {
      if (ev.key === 'Escape' && activeId) {
        ev.preventDefault();
        ev.stopPropagation();
        closeEditor(true);
      }
    }

    window.addEventListener('scroll', scheduleLayout, { capture: true, passive: true });
    window.addEventListener('resize', scheduleLayout, { passive: true });
    window.addEventListener('keydown', onGlobalKeyDown, true);

    window[key] = function() {
      if (rafId) { cancelAnimationFrame(rafId); rafId = 0; }
      window.removeEventListener('scroll', scheduleLayout, true);
      window.removeEventListener('resize', scheduleLayout);
      window.removeEventListener('keydown', onGlobalKeyDown, true);
      if (host.parentNode) host.parentNode.removeChild(host);
      try { delete window[key]; } catch (e) { window[key] = undefined; }
      if (window.__elloPinsActiveKey === key) {
        try { delete window.__elloPinsActiveKey; } catch (e) { window.__elloPinsActiveKey = undefined; }
      }
    };
    window.__elloPinsActiveKey = key;

    updatePositions();
    if (focusId) {
      openEditor(focusId, true);
    }
    return true;
  })(${safeNonce}, ${safePins}, ${safeFocusId}, ${safeLabels});`;
}

/** 生成 100% 清理右侧边缘批注 Pin 浮层的脚本。 */
export function buildClearPinsScript(pinNonce: string | null): string {
  const safeNonce = JSON.stringify(pinNonce ?? '');
  return `(function(nonce){
    var key = nonce ? '__elloPinsCleanup_' + nonce : window.__elloPinsActiveKey;
    if (key && typeof window[key] === 'function') { window[key](); }
    var hosts = document.querySelectorAll('[data-ello-pins-host="1"]');
    for (var i = 0; i < hosts.length; i += 1) {
      if (hosts[i].parentNode) hosts[i].parentNode.removeChild(hosts[i]);
    }
    return true;
  })(${safeNonce});`;
}
