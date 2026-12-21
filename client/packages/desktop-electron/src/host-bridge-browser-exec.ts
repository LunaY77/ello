import type {
  BrowserScreenshotResult,
  BrowserTabSnapshot,
} from '@ello/desktop-contract';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import type { ElectronWebContents } from './electron-types.js';
import {
  JSONRPC_INVALID_PARAMS,
  JsonRpcMethodError,
} from './host-bridge-client.js';
import {
  DEFAULT_OFFSCREEN_CAPTURE_HEIGHT,
  DEFAULT_OFFSCREEN_CAPTURE_WIDTH,
} from './screenshot-readiness.js';
import type { WindowManager } from './window-manager.js';

/** 最大快照字符数与元素数量上限，防止超大页面撑爆 2 MiB WebSocket 帧上限。 */
const MAX_SNAPSHOT_NODES = 400;
const MAX_SNAPSHOT_CHARS = 48_000;
const MAX_READ_CHARS = 48_000;
const MAX_INLINE_SCREENSHOT_DATA_URL_CHARS = 1_500_000;
const DEFAULT_WAIT_POLL_MS = 100;
const MAX_WAIT_TIMEOUT_MS = 30_000;

/** 与 `server/biz/service/automation/browser/driver.go` 的 `wireDriverOutput` 严格对齐的回执载荷。 */
export interface HostBridgeDriverOutput {
  ok: boolean;
  output: string;
  url: string;
  title: string;
  navigated: boolean;
  snapshot?: string;
  console_errors: string[];
  dialogs: string[];
  downloads: string[];
  new_tab_ids: string[];
  blocked_print: boolean;
  error_code?: string;
  error_message?: string;
}

export interface HostBridgeBrowserExecDeps {
  windowManager: WindowManager;
  /** 当目标 `browser_tab_id` 尚未在桌面 `WindowManager` 物化时，按需向本机控制面回查持久化 URL。 */
  lookupTabUrl?: (browserTabId: string) => Promise<string | null>;
}

interface SnapshotScriptResult {
  snapshot: string;
  url: string;
  title: string;
  refCount: number;
}

interface DomInteractionScriptResult {
  ok: boolean;
  output?: string;
  error_code?: string;
  error_message?: string;
  cursor?: { x: number; y: number; label: string };
}

function asOptionalTrimmedString(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

function isUsableTargetUrl(raw: string | null | undefined): raw is string {
  if (!raw) return false;
  const trimmed = raw.trim();
  return Boolean(trimmed) && trimmed.toLowerCase() !== 'about:blank';
}

function buildErrorOutput(
  tab: BrowserTabSnapshot | null,
  errorCode: string,
  errorMessage: string,
): HostBridgeDriverOutput {
  return {
    ok: false,
    output: '',
    url: tab?.url ?? '',
    title: tab?.title ?? '',
    navigated: false,
    console_errors: [],
    dialogs: [],
    downloads: [],
    new_tab_ids: [],
    blocked_print: false,
    error_code: errorCode,
    error_message: errorMessage,
  };
}

function buildSuccessOutput(
  tab: BrowserTabSnapshot,
  fields: {
    output: string;
    url?: string;
    title?: string;
    navigated?: boolean;
    snapshot?: string;
  },
): HostBridgeDriverOutput {
  return {
    ok: true,
    output: fields.output,
    url: fields.url ?? tab.url,
    title: fields.title ?? tab.title,
    navigated: fields.navigated ?? false,
    ...(fields.snapshot !== undefined ? { snapshot: fields.snapshot } : {}),
    console_errors: [],
    dialogs: [],
    downloads: [],
    new_tab_ids: [],
    blocked_print: false,
  };
}

/**
 * 确保 `browserTabId` 已在 Electron `WindowManager` 中对应一个真实 `WebContentsView`：
 * - 若前端 `BrowserTab` 已创建该视图，直接复用同一实例实现同屏联动；
 * - 若由 CLI / Agent 率先发起（`ello browser open` 后尚未在界面创建），自动物化视图并按需加载持久化 URL，
 *   同时广播 `eventTabUpdated` 给主窗口渲染器保持同屏同步。
 */
async function ensureManagedBrowserTab(
  deps: HostBridgeBrowserExecDeps,
  browserTabId: string,
  profileId: string,
  explicitUrl?: string,
): Promise<{ snapshot: BrowserTabSnapshot; webContents: ElectronWebContents }> {
  const { windowManager, lookupTabUrl } = deps;
  const hasExisting = windowManager.hasTab(browserTabId);
  const existingSnapshot = hasExisting
    ? windowManager.getTabSnapshot(browserTabId)
    : null;

  let initialUrl = isUsableTargetUrl(explicitUrl) ? explicitUrl : undefined;
  if ((!hasExisting || !existingSnapshot?.url) && !initialUrl && lookupTabUrl) {
    try {
      const persistedUrl = await lookupTabUrl(browserTabId);
      if (isUsableTargetUrl(persistedUrl)) {
        initialUrl = persistedUrl;
      }
    } catch {
      // 控制面回查失败时继续创建空白受控标签，不阻断后续 goto 或只读操作。
    }
  }

  let snapshot: BrowserTabSnapshot;
  if (!hasExisting) {
    snapshot = await windowManager.createTab({
      browserTabId,
      profileId,
      url: initialUrl,
    });
    windowManager.sendToRenderer(
      DESKTOP_IPC_CHANNELS.eventTabUpdated,
      snapshot,
    );
  } else {
    const existing = windowManager.getTabSnapshot(browserTabId);
    if (!existing) {
      snapshot = await windowManager.createTab({
        browserTabId,
        profileId,
        url: initialUrl,
      });
      windowManager.sendToRenderer(
        DESKTOP_IPC_CHANNELS.eventTabUpdated,
        snapshot,
      );
    } else if (!existing.url && initialUrl) {
      snapshot = await windowManager.navigate(browserTabId, initialUrl);
      windowManager.sendToRenderer(
        DESKTOP_IPC_CHANNELS.eventTabUpdated,
        snapshot,
      );
    } else {
      snapshot = existing;
    }
  }

  const webContents = windowManager.getTabWebContents(browserTabId);
  if (!webContents || webContents.isDestroyed()) {
    throw new Error(`Browser tab "${browserTabId}" WebContents is unavailable`);
  }
  return { snapshot, webContents };
}

/** 构造在 guest `WebContentsView` 内运行的只读无障碍/交互 DOM 快照脚本（零 DOM 属性污染）。 */
function buildDomSnapshotScript(options: {
  interactiveOnly: boolean;
  compact: boolean;
  selector?: string;
}): string {
  const serializedOpts = JSON.stringify({
    interactiveOnly: options.interactiveOnly,
    compact: options.compact,
    selector: options.selector ?? '',
    maxNodes: MAX_SNAPSHOT_NODES,
    maxChars: MAX_SNAPSHOT_CHARS,
  });

  return `(function(opts) {
    var REG_SYM = Symbol.for('ello.hostBridgeRefs');
    var refMap = new Map();
    window[REG_SYM] = refMap;

    var root = opts.selector ? document.querySelector(opts.selector) : (document.body || document.documentElement);
    if (!root) {
      return {
        snapshot: opts.selector ? ('No element matches selector: ' + opts.selector) : '',
        url: window.location.href || '',
        title: document.title || '',
        refCount: 0
      };
    }

    var INTERACTIVE_TAGS = new Set(['A', 'BUTTON', 'INPUT', 'SELECT', 'TEXTAREA', 'SUMMARY', 'DETAILS']);
    var INTERACTIVE_ROLES = new Set([
      'button', 'link', 'textbox', 'searchbox', 'checkbox', 'radio',
      'switch', 'tab', 'menuitem', 'combobox', 'option', 'slider', 'spinbutton'
    ]);
    var STRUCTURAL_TAGS = new Set(['H1', 'H2', 'H3', 'H4', 'H5', 'H6', 'MAIN', 'NAV', 'HEADER', 'FOOTER', 'FORM', 'LABEL', 'P', 'LI']);

    function isVisible(el) {
      if (!(el instanceof Element)) return false;
      if (el.hasAttribute('hidden') || el.getAttribute('aria-hidden') === 'true') return false;
      var style = window.getComputedStyle(el);
      if (!style || style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') {
        return false;
      }
      var rect = el.getBoundingClientRect();
      return rect.width > 0 || rect.height > 0;
    }

    function isInteractive(el) {
      var tag = el.tagName;
      if (INTERACTIVE_TAGS.has(tag)) {
        if (tag === 'A' && !el.hasAttribute('href') && !el.hasAttribute('role') && !el.hasAttribute('tabindex')) {
          return false;
        }
        return true;
      }
      var role = (el.getAttribute('role') || '').trim().toLowerCase();
      if (INTERACTIVE_ROLES.has(role)) return true;
      if (el.getAttribute('contenteditable') === 'true') return true;
      var tabIndex = el.getAttribute('tabindex');
      return tabIndex !== null && tabIndex !== '-1';
    }

    function compactText(raw, limit) {
      var text = String(raw || '').replace(/\\s+/g, ' ').trim();
      if (text.length > limit) return text.slice(0, limit - 1) + '…';
      return text;
    }

    function roleOf(el) {
      var explicit = (el.getAttribute('role') || '').trim().toLowerCase();
      if (explicit) return explicit;
      var tag = el.tagName;
      if (tag === 'A') return 'link';
      if (tag === 'BUTTON') return 'button';
      if (tag === 'TEXTAREA') return 'textbox';
      if (tag === 'SELECT') return 'combobox';
      if (tag === 'INPUT') {
        var type = (el.getAttribute('type') || 'text').toLowerCase();
        if (type === 'checkbox') return 'checkbox';
        if (type === 'radio') return 'radio';
        if (type === 'submit' || type === 'button' || type === 'reset') return 'button';
        return 'textbox';
      }
      if (/^H[1-6]$/.test(tag)) return 'heading';
      return tag.toLowerCase();
    }

    function accessibleName(el) {
      var ariaLabel = el.getAttribute('aria-label');
      if (ariaLabel && ariaLabel.trim()) return compactText(ariaLabel, 120);
      var title = el.getAttribute('title');
      if (title && title.trim()) return compactText(title, 120);
      var placeholder = el.getAttribute('placeholder');
      if (placeholder && placeholder.trim()) return compactText(placeholder, 120);
      if (el instanceof HTMLInputElement && el.type !== 'password' && el.value) {
        return compactText(el.value, 120);
      }
      return compactText(el.innerText || el.textContent || '', 120);
    }

    var lines = [];
    var pageTitle = document.title || '';
    var pageUrl = window.location.href || '';
    lines.push('page "' + compactText(pageTitle || pageUrl, 160) + '" url=' + pageUrl);

    var refSeq = 0;
    var charCount = lines[0].length;
    var walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
    var cur = root;
    while (cur && lines.length < opts.maxNodes && charCount < opts.maxChars) {
      if (cur instanceof Element && isVisible(cur)) {
        var interactive = isInteractive(cur);
        var include = interactive || (!opts.interactiveOnly && STRUCTURAL_TAGS.has(cur.tagName));
        if (include) {
          var role = roleOf(cur);
          var label = accessibleName(cur);
          if (interactive || label || !opts.compact) {
            var line = '- ' + role;
            if (label) {
              line += ' "' + label.replace(/"/g, '\\\\"') + '"';
            }
            if (interactive) {
              refSeq += 1;
              var ref = '@e' + refSeq;
              refMap.set(ref, cur);
              line += ' [ref=' + ref + ']';
              if (cur instanceof HTMLInputElement || cur instanceof HTMLTextAreaElement || cur instanceof HTMLSelectElement) {
                var isPassword = cur instanceof HTMLInputElement && cur.type === 'password';
                if (!isPassword && cur.value) {
                  line += ' value="' + compactText(cur.value, 80).replace(/"/g, '\\\\"') + '"';
                }
                if (cur instanceof HTMLInputElement && (cur.type === 'checkbox' || cur.type === 'radio')) {
                  line += cur.checked ? ' checked' : ' unchecked';
                }
              }
              if (cur.hasAttribute('disabled') || cur.getAttribute('aria-disabled') === 'true') {
                line += ' disabled';
              }
            }
            lines.push(line);
            charCount += line.length + 1;
          }
        }
      }
      cur = walker.nextNode();
    }

    if (refSeq === 0 && opts.interactiveOnly) {
      var bodyText = compactText(root.innerText || root.textContent || '', 1200);
      if (bodyText) {
        lines.push('- text "' + bodyText.replace(/"/g, '\\\\"') + '"');
      }
    }

    return {
      snapshot: lines.join('\\n'),
      url: pageUrl,
      title: pageTitle,
      refCount: refSeq
    };
  })(${serializedOpts})`;
}

/** 构造在 guest `WebContentsView` 内运行的元素交互脚本（点击、悬停、输入、选择、按键、滚动、读取）。 */
function buildDomActionScript(payload: {
  action: string;
  ref?: string;
  selector?: string;
  value?: string;
  key?: string;
}): string {
  const serialized = JSON.stringify(payload);
  return `(function(args) {
    var REG_SYM = Symbol.for('ello.hostBridgeRefs');
    var refMap = window[REG_SYM] instanceof Map ? window[REG_SYM] : null;

    function resolveTarget() {
      if (args.ref && refMap) {
        var fromRef = refMap.get(args.ref);
        if (fromRef && fromRef.isConnected) return fromRef;
      }
      if (args.selector) {
        try {
          var found = document.querySelector(args.selector);
          if (found) return found;
        } catch (err) {
          return { __selectorError: String(err) };
        }
      }
      return null;
    }

    function cursorInfo(el, fallbackLabel) {
      var rect = el.getBoundingClientRect();
      return {
        x: Math.round(rect.left + rect.width / 2),
        y: Math.round(rect.top + rect.height / 2),
        label: String(fallbackLabel || el.tagName || args.action).slice(0, 64)
      };
    }

    function setNativeValue(el, nextValue) {
      var proto = el instanceof HTMLTextAreaElement
        ? HTMLTextAreaElement.prototype
        : el instanceof HTMLInputElement
          ? HTMLInputElement.prototype
          : null;
      var desc = proto ? Object.getOwnPropertyDescriptor(proto, 'value') : null;
      if (desc && typeof desc.set === 'function') {
        desc.set.call(el, nextValue);
      } else {
        el.value = nextValue;
      }
    }

    if (args.action === 'read') {
      var readTarget = resolveTarget();
      if (readTarget && readTarget.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: readTarget.__selectorError };
      }
      var sourceEl = readTarget || document.body || document.documentElement;
      var rawText = sourceEl ? String(sourceEl.innerText || sourceEl.textContent || '') : '';
      return { ok: true, output: rawText.slice(0, ${String(MAX_READ_CHARS)}) };
    }

    if (args.action === 'scroll') {
      var scrollTarget = resolveTarget();
      if (scrollTarget && scrollTarget.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: scrollTarget.__selectorError };
      }
      if (scrollTarget && typeof scrollTarget.scrollIntoView === 'function') {
        scrollTarget.scrollIntoView({ behavior: 'instant', block: 'center' });
        return { ok: true, output: 'Scrolled element into view' };
      }
      window.scrollBy(0, 400);
      return { ok: true, output: 'Scrolled window down 400px' };
    }

    if (args.action === 'press') {
      var pressTarget = resolveTarget();
      if (pressTarget && pressTarget.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: pressTarget.__selectorError };
      }
      var activeEl = pressTarget || document.activeElement || document.body;
      var keyName = args.key || args.value || 'Enter';
      if (activeEl && typeof activeEl.focus === 'function') activeEl.focus();
      var init = { key: keyName, bubbles: true, cancelable: true };
      activeEl.dispatchEvent(new KeyboardEvent('keydown', init));
      activeEl.dispatchEvent(new KeyboardEvent('keypress', init));
      activeEl.dispatchEvent(new KeyboardEvent('keyup', init));
      if (keyName === 'Enter' && activeEl instanceof HTMLInputElement && activeEl.form) {
        if (typeof activeEl.form.requestSubmit === 'function') {
          activeEl.form.requestSubmit();
        } else {
          activeEl.form.submit();
        }
      }
      return { ok: true, output: 'Pressed ' + keyName };
    }

    var target = resolveTarget();
    if (target && target.__selectorError) {
      return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
    }
    if (!target) {
      var missingHint = args.ref || args.selector || '(none)';
      return {
        ok: false,
        error_code: 'ELEMENT_NOT_FOUND',
        error_message: 'Target element not found: ' + missingHint
      };
    }

    if (typeof target.scrollIntoView === 'function') {
      target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
    }
    var cur = cursorInfo(target, args.ref || args.selector || target.innerText || target.tagName);

    if (args.action === 'hover') {
      target.dispatchEvent(new PointerEvent('pointerover', { bubbles: true }));
      target.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      target.dispatchEvent(new MouseEvent('mouseenter', { bubbles: false }));
      return { ok: true, output: 'Hovered ' + cur.label, cursor: cur };
    }

    if (args.action === 'click') {
      if (typeof target.focus === 'function') target.focus();
      target.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true }));
      target.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }));
      target.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, cancelable: true }));
      target.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, cancelable: true }));
      if (typeof target.click === 'function') {
        target.click();
      } else {
        target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
      }
      return { ok: true, output: 'Clicked ' + cur.label, cursor: cur };
    }

    if (args.action === 'fill' || args.action === 'type') {
      var textValue = typeof args.value === 'string' ? args.value : '';
      if (typeof target.focus === 'function') target.focus();
      if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
        var nextText = args.action === 'type' ? (target.value + textValue) : textValue;
        setNativeValue(target, nextText);
        target.dispatchEvent(new Event('input', { bubbles: true }));
        target.dispatchEvent(new Event('change', { bubbles: true }));
        return {
          ok: true,
          output: (args.action === 'fill' ? 'Filled ' : 'Typed ') + cur.label + ' (' + nextText.length + ' chars)',
          cursor: cur
        };
      }
      if (target.isContentEditable) {
        target.textContent = args.action === 'type' ? ((target.textContent || '') + textValue) : textValue;
        target.dispatchEvent(new Event('input', { bubbles: true }));
        return {
          ok: true,
          output: (args.action === 'fill' ? 'Filled ' : 'Typed ') + cur.label + ' (' + textValue.length + ' chars)',
          cursor: cur
        };
      }
      return {
        ok: false,
        error_code: 'ELEMENT_NOT_EDITABLE',
        error_message: 'Target element is not an input, textarea, or contenteditable element'
      };
    }

    if (args.action === 'select') {
      if (!(target instanceof HTMLSelectElement)) {
        return {
          ok: false,
          error_code: 'ELEMENT_NOT_SELECT',
          error_message: 'Target element is not a <select> element'
        };
      }
      var desired = typeof args.value === 'string' ? args.value : '';
      var matchedOpt = Array.from(target.options).find(
        function(opt) { return opt.value === desired || opt.textContent.trim() === desired; }
      );
      if (!matchedOpt) {
        return {
          ok: false,
          error_code: 'OPTION_NOT_FOUND',
          error_message: 'Option not found: ' + desired
        };
      }
      target.value = matchedOpt.value;
      target.dispatchEvent(new Event('input', { bubbles: true }));
      target.dispatchEvent(new Event('change', { bubbles: true }));
      return { ok: true, output: 'Selected ' + matchedOpt.value, cursor: cur };
    }

    return {
      ok: false,
      error_code: 'UNSUPPORTED_ACTION',
      error_message: 'Unsupported DOM action: ' + args.action
    };
  })(${serialized})`;
}

/**
 * 执行服务端通过 HostBridge 下发的 `browser.snapshot` RPC，
 * 直接在 Electron `WindowManager` 托管的真实 `WebContentsView` 中采集 DOM/无障碍快照。
 */
export async function executeHostBridgeBrowserSnapshot(
  deps: HostBridgeBrowserExecDeps,
  params: Record<string, unknown>,
  browserTabId: string,
): Promise<HostBridgeDriverOutput> {
  const profileId = asOptionalTrimmedString(params.profile_id) ?? 'default';
  const interactiveOnly = params.interactive_only !== false;
  const compact = params.compact !== false;
  const selector = asOptionalTrimmedString(params.selector);

  const { snapshot: tabSnap, webContents } = await ensureManagedBrowserTab(
    deps,
    browserTabId,
    profileId,
  );

  if (!webContents.executeJavaScript) {
    const fallback = `page "${tabSnap.title || tabSnap.url || browserTabId}" url=${tabSnap.url}`;
    return buildSuccessOutput(tabSnap, {
      output: fallback,
      snapshot: fallback,
    });
  }

  const raw = (await webContents.executeJavaScript(
    buildDomSnapshotScript({ interactiveOnly, compact, selector }),
    false,
  )) as Partial<SnapshotScriptResult> | null;

  const snapText =
    typeof raw?.snapshot === 'string'
      ? raw.snapshot
      : `page "${tabSnap.title || tabSnap.url}" url=${tabSnap.url}`;
  const liveUrl =
    typeof raw?.url === 'string' && raw.url !== 'about:blank'
      ? raw.url
      : tabSnap.url;
  const liveTitle = typeof raw?.title === 'string' ? raw.title : tabSnap.title;

  return buildSuccessOutput(tabSnap, {
    output: snapText,
    snapshot: snapText,
    url: liveUrl,
    title: liveTitle,
  });
}

const BRIDGE_JPEG_FALLBACK_QUALITIES = [80, 50, 30] as const;

type BoundedScreenshotResult =
  | { ok: true; captured: BrowserScreenshotResult }
  | { ok: false; code: 'SCREENSHOT_TOO_LARGE'; message: string };

async function captureBoundedScreenshotForBridge(
  windowManager: WindowManager,
  browserTabId: string,
  timeoutMs?: number,
): Promise<BoundedScreenshotResult> {
  const captured = await windowManager.captureTabScreenshotResult(
    browserTabId,
    undefined,
    timeoutMs !== undefined ? { timeoutMs } : undefined,
  );
  if (captured.dataUrl.length <= MAX_INLINE_SCREENSHOT_DATA_URL_CHARS) {
    return { ok: true, captured };
  }
  // 高分屏 PNG 超出 2 MiB WebSocket 帧安全余量时，经受控 CDP 逐级降质为 JPEG(80 -> 50 -> 30)；
  // 若降质后仍超限或 CDP 不可用，绝不把超限原 PNG 发回 WS（避免触发服务端 ReadLimit 断连），而是显式报错。
  const lease = windowManager.getLease(browserTabId);
  if (lease) {
    const snap = windowManager.getTabSnapshot(browserTabId);
    const needsOffscreenMetrics = Boolean(
      snap &&
      (!snap.visible || snap.bounds.width <= 0 || snap.bounds.height <= 0),
    );
    const consumerId = `hb-shot-${String(Date.now())}`;
    let acquired = false;
    let appliedMetricsOverride = false;
    try {
      lease.acquire(consumerId);
      acquired = true;
      if (needsOffscreenMetrics) {
        await lease.sendCommand('Emulation.setDeviceMetricsOverride', {
          width:
            captured.width > 0
              ? captured.width
              : DEFAULT_OFFSCREEN_CAPTURE_WIDTH,
          height:
            captured.height > 0
              ? captured.height
              : DEFAULT_OFFSCREEN_CAPTURE_HEIGHT,
          deviceScaleFactor: 1,
          mobile: false,
        });
        appliedMetricsOverride = true;
      }
      for (const quality of BRIDGE_JPEG_FALLBACK_QUALITIES) {
        const res = (await lease.sendCommand('Page.captureScreenshot', {
          format: 'jpeg',
          quality,
        })) as { data?: unknown } | null;
        if (res && typeof res.data === 'string' && res.data.length > 0) {
          const dataUrl = `data:image/jpeg;base64,${res.data}`;
          if (dataUrl.length <= MAX_INLINE_SCREENSHOT_DATA_URL_CHARS) {
            return {
              ok: true,
              captured: {
                ...captured,
                dataUrl,
              },
            };
          }
        }
      }
    } catch {
      // CDP 降质失败时 fall through 至下方结构化 SCREENSHOT_TOO_LARGE，严禁回传超限原图。
    } finally {
      if (appliedMetricsOverride) {
        await lease
          .sendCommand('Emulation.clearDeviceMetricsOverride')
          .catch(() => undefined);
      }
      if (acquired) {
        lease.release(consumerId);
      }
    }
  }
  return {
    ok: false,
    code: 'SCREENSHOT_TOO_LARGE',
    message: `Captured screenshot exceeds HostBridge 2 MiB frame safety budget (${String(captured.dataUrl.length)} chars > ${String(MAX_INLINE_SCREENSHOT_DATA_URL_CHARS)} chars even after JPEG compression).`,
  };
}

/**
 * 执行服务端通过 HostBridge 下发的 `browser.action` RPC（支持 `goto` / `snapshot` / `screenshot` /
 * `read` / `click` / `hover` / `fill` / `type` / `select` / `press` / `scroll` / `wait` / `eval`）。
 */
export async function executeHostBridgeBrowserAction(
  deps: HostBridgeBrowserExecDeps,
  params: Record<string, unknown>,
  browserTabId: string,
): Promise<HostBridgeDriverOutput> {
  const action = asOptionalTrimmedString(params.action);
  if (!action) {
    throw new JsonRpcMethodError(
      JSONRPC_INVALID_PARAMS,
      'Parameter "action" must be a non-empty string',
    );
  }

  const profileId = asOptionalTrimmedString(params.profile_id) ?? 'default';
  const targetUrl = asOptionalTrimmedString(params.url);
  const selector = asOptionalTrimmedString(params.selector);
  const ref = asOptionalTrimmedString(params.ref);
  const key = asOptionalTrimmedString(params.key);
  const value = typeof params.value === 'string' ? params.value : undefined;
  const initiatedByBotId = asOptionalTrimmedString(params.initiated_by_bot_id);
  const initiatedByBotName = asOptionalTrimmedString(
    params.initiated_by_bot_name,
  );
  const actionTimeoutMs =
    typeof params.timeout_ms === 'number' &&
    Number.isFinite(params.timeout_ms) &&
    params.timeout_ms > 0
      ? Math.min(Math.floor(params.timeout_ms), MAX_WAIT_TIMEOUT_MS)
      : undefined;

  if (action === 'snapshot') {
    return await executeHostBridgeBrowserSnapshot(deps, params, browserTabId);
  }

  if (action === 'goto') {
    if (!targetUrl) {
      throw new JsonRpcMethodError(
        JSONRPC_INVALID_PARAMS,
        'Action "goto" requires a non-empty "url" parameter',
      );
    }
    const existed = deps.windowManager.hasTab(browserTabId);
    if (existed) {
      deps.windowManager.recordTabAgentAction(browserTabId, {
        action: 'goto',
        botId: initiatedByBotId,
        botName: initiatedByBotName,
      });
    }
    const tabSnap = existed
      ? await deps.windowManager.navigate(browserTabId, targetUrl)
      : await deps.windowManager.createTab({
          browserTabId,
          profileId,
          url: targetUrl,
        });
    deps.windowManager.recordTabAgentAction(browserTabId, {
      action: 'goto',
      botId: initiatedByBotId,
      botName: initiatedByBotName,
    });
    deps.windowManager.sendToRenderer(
      DESKTOP_IPC_CHANNELS.eventTabUpdated,
      tabSnap,
    );
    if (tabSnap.load_error) {
      return buildErrorOutput(
        tabSnap,
        tabSnap.load_error.code,
        tabSnap.load_error.message,
      );
    }
    return buildSuccessOutput(tabSnap, {
      output: `Navigated to ${tabSnap.url || targetUrl}`,
      navigated: true,
    });
  }

  const { snapshot: tabSnap, webContents } = await ensureManagedBrowserTab(
    deps,
    browserTabId,
    profileId,
    targetUrl,
  );

  if (action === 'screenshot') {
    const shotResult = await captureBoundedScreenshotForBridge(
      deps.windowManager,
      browserTabId,
      actionTimeoutMs,
    );
    if (!shotResult.ok) {
      return buildErrorOutput(tabSnap, shotResult.code, shotResult.message);
    }
    const { captured } = shotResult;
    return buildSuccessOutput(tabSnap, {
      output: captured.dataUrl,
      url: captured.url || tabSnap.url,
      title: captured.title || tabSnap.title,
      navigated: false,
    });
  }

  if (action === 'wait') {
    const numericMs = value ? Number.parseInt(value, 10) : Number.NaN;
    if (!selector && !ref && Number.isFinite(numericMs) && numericMs > 0) {
      const clamped = Math.min(numericMs, MAX_WAIT_TIMEOUT_MS);
      await new Promise((resolve) => setTimeout(resolve, clamped));
      const latest = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
      return buildSuccessOutput(latest, {
        output: `Waited ${String(clamped)}ms`,
      });
    }
    if ((selector || ref) && webContents.executeJavaScript) {
      const deadline = Date.now() + 5_000;
      while (Date.now() < deadline) {
        const probe = (await webContents.executeJavaScript(
          `(function(args){
            var REG_SYM = Symbol.for('ello.hostBridgeRefs');
            var refMap = window[REG_SYM] instanceof Map ? window[REG_SYM] : null;
            if (args.ref && refMap) {
              var el = refMap.get(args.ref);
              if (el && el.isConnected) return true;
            }
            if (args.selector) {
              try { return Boolean(document.querySelector(args.selector)); } catch { return false; }
            }
            return false;
          })(${JSON.stringify({ ref, selector })})`,
          false,
        )) as boolean;
        if (probe) {
          const latest =
            deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
          return buildSuccessOutput(latest, {
            output: `Element ready: ${ref ?? selector ?? ''}`,
          });
        }
        await new Promise((resolve) =>
          setTimeout(resolve, DEFAULT_WAIT_POLL_MS),
        );
      }
      return buildErrorOutput(
        tabSnap,
        'WAIT_TIMEOUT',
        `Timed out waiting for ${ref ?? selector ?? 'target'}`,
      );
    }
    return buildSuccessOutput(tabSnap, { output: 'Wait completed' });
  }

  if (action === 'eval') {
    if (!value) {
      return buildErrorOutput(
        tabSnap,
        'INVALID_PARAMS',
        'Action "eval" requires a non-empty "value" expression',
      );
    }
    if (!webContents.executeJavaScript) {
      return buildErrorOutput(
        tabSnap,
        'EXEC_UNAVAILABLE',
        'executeJavaScript is unavailable on this WebContents',
      );
    }
    const evaluated = await webContents.executeJavaScript(value, true);
    const rendered =
      typeof evaluated === 'string'
        ? evaluated
        : evaluated === undefined
          ? 'undefined'
          : JSON.stringify(evaluated);
    const latest = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
    return buildSuccessOutput(latest, {
      output: rendered.slice(0, MAX_READ_CHARS),
    });
  }

  if (action === 'upload' || action === 'dialog') {
    return buildErrorOutput(
      tabSnap,
      'MANUAL_HANDOFF_REQUIRED',
      `Action "${action}" requires human interaction in the desktop browser`,
    );
  }

  if (!webContents.executeJavaScript) {
    return buildErrorOutput(
      tabSnap,
      'EXEC_UNAVAILABLE',
      'executeJavaScript is unavailable on this WebContents',
    );
  }

  const prevUrl = tabSnap.url;
  deps.windowManager.recordTabAgentAction(browserTabId, {
    action,
    selector: selector ?? ref,
    botId: initiatedByBotId,
    botName: initiatedByBotName,
  });
  const domResult = (await webContents.executeJavaScript(
    buildDomActionScript({ action, ref, selector, value, key }),
    true,
  )) as DomInteractionScriptResult | null;

  if (domResult?.cursor) {
    deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
      browser_tab_id: browserTabId,
      x: domResult.cursor.x,
      y: domResult.cursor.y,
      action,
      label: domResult.cursor.label,
    });
  }

  const latestSnap = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
  if (!domResult?.ok) {
    return buildErrorOutput(
      latestSnap,
      domResult?.error_code ?? 'ACTION_FAILED',
      domResult?.error_message ?? `Browser action "${action}" failed`,
    );
  }

  const navigated = Boolean(latestSnap.url && latestSnap.url !== prevUrl);
  if (navigated) {
    deps.windowManager.sendToRenderer(
      DESKTOP_IPC_CHANNELS.eventTabUpdated,
      latestSnap,
    );
  }
  return buildSuccessOutput(latestSnap, {
    output: domResult.output ?? `Completed ${action}`,
    navigated,
  });
}
