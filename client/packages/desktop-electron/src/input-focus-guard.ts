import { randomBytes, timingSafeEqual } from 'node:crypto';

/**
 * 浏览器标签页中文 IME 组词与活跃键盘输入避让窗口（毫秒）。
 * 当用户正在组词或最近 1500ms 内发生过键盘输入时，自动礼貌返回 `USER_TYPING_BUSY`。
 */
export const DEFAULT_USER_TYPING_COOLDOWN_MS = 1_500;

/** 注入页面用于回传 IME 组词状态的内部控制台前缀（须配合 128-bit 随机 Nonce 鉴权）。 */
export const IME_GUARD_CONSOLE_PREFIX = '__ELLO_IME_GUARD__:';

export type UserTypingBusyReason = 'ime_composing' | 'recent_user_typing';

export interface UserTypingBusyState {
  busy: boolean;
  reason: UserTypingBusyReason | null;
  retryAfterMs: number;
  composing: boolean;
}

interface TabInputState {
  composing: boolean;
  lastInputAtMs: number;
}

export interface ParsedImeGuardEvent {
  type: 'compositionstart' | 'compositionend' | 'keydown' | 'input';
}

/** 生成 128-bit 不可预测的 IME 守卫 Nonce，防止页面脚本伪造输入状态消息。 */
export function generateImeGuardNonce(): string {
  return randomBytes(16).toString('hex');
}

function timingSafeNonceEqual(presented: string, expected: string): boolean {
  const a = Buffer.from(presented, 'utf8');
  const b = Buffer.from(expected, 'utf8');
  if (a.length !== b.length) return false;
  return timingSafeEqual(a, b);
}

/**
 * 解析并校验来自内嵌页面 `console-message` 的 IME 组词/键盘活动信号。
 * 非法格式或 Nonce 不匹配一律静默忽略。
 */
export function parseImeGuardConsoleMessage(
  rawMessage: string,
  expectedNonce: string | null,
): ParsedImeGuardEvent | null {
  if (!expectedNonce || !rawMessage.startsWith(IME_GUARD_CONSOLE_PREFIX)) {
    return null;
  }
  const rest = rawMessage.slice(IME_GUARD_CONSOLE_PREFIX.length);
  const sepIdx = rest.indexOf(':');
  if (sepIdx <= 0) return null;
  const nonce = rest.slice(0, sepIdx);
  const eventType = rest.slice(sepIdx + 1).trim();
  if (!timingSafeNonceEqual(nonce, expectedNonce)) {
    return null;
  }
  if (
    eventType === 'compositionstart' ||
    eventType === 'compositionend' ||
    eventType === 'keydown' ||
    eventType === 'input'
  ) {
    return { type: eventType };
  }
  return null;
}

/**
 * 构造幂等注入到 `WebContentsView` 的轻量中文 IME 与键入状态监听器脚本。
 * 仅在捕获阶段被动监听 `compositionstart` / `compositionend` / `keydown`，零 DOM 侵入与零焦点干扰。
 */
export function buildImeGuardInjectScript(nonce: string): string {
  const safePrefix = JSON.stringify(`${IME_GUARD_CONSOLE_PREFIX}${nonce}:`);
  return `(function(){
  if (window.__elloImeGuardInstalled) return true;
  window.__elloImeGuardInstalled = true;
  var prefix = ${safePrefix};
  var lastKeyEmit = 0;
  function emit(kind) {
    try { console.debug(prefix + kind); } catch (_) {}
  }
  window.addEventListener('compositionstart', function() { emit('compositionstart'); }, true);
  window.addEventListener('compositionend', function() { emit('compositionend'); }, true);
  window.addEventListener('keydown', function(ev) {
    if (!ev || ev.isTrusted === false) return;
    var now = Date.now();
    if (now - lastKeyEmit >= 250) {
      lastKeyEmit = now;
      emit('keydown');
    }
  }, true);
  return true;
})();`;
}

/** 判断一条 CDP 方法是否会干扰用户输入焦点或打断中文 IME 组词。 */
export function isCdpMethodInputSensitive(
  method: string,
  params?: Record<string, unknown>,
): boolean {
  const normalized = method.trim();
  if (
    normalized === 'Input.dispatchKeyEvent' ||
    normalized === 'Input.insertText' ||
    normalized === 'Input.imeSetComposition' ||
    normalized === 'Input.dispatchMouseEvent' ||
    normalized === 'Input.emulateTouchFromMouseEvent' ||
    normalized === 'DOM.focus' ||
    normalized === 'Page.bringToFront'
  ) {
    return true;
  }
  if (
    normalized === 'Runtime.evaluate' &&
    params &&
    params.userGesture === true
  ) {
    return true;
  }
  return false;
}

/**
 * 浏览器用户输入焦点与中文 IME 组词避让守卫（`AgentInputFocusGuard`）。
 *
 * 按 `browserTabId` 独立追踪：
 * 1. 用户是否正在进行中文/日文/韩文 IME 组词（`compositionstart` -> `compositionend`）；
 * 2. 最近冷却窗口（默认 1500ms）内是否发生过真实用户键盘输入。
 *
 * 处于活跃态时，Electron `CdpWsProxy` 与 `HostBridgeClient` 礼貌返回结构化
 * `USER_TYPING_BUSY` 并附退避建议，绝不抢占焦点或打断组词。
 */
export class AgentInputFocusGuard {
  private readonly cooldownMs: number;
  private readonly nowFn: () => number;
  private readonly tabs = new Map<string, TabInputState>();

  constructor(options?: { cooldownMs?: number; now?: () => number }) {
    this.cooldownMs = Math.max(
      100,
      Math.floor(options?.cooldownMs ?? DEFAULT_USER_TYPING_COOLDOWN_MS),
    );
    this.nowFn = options?.now ?? (() => Date.now());
  }

  /** 记录一次真实用户键盘活动（如 `before-input-event` 或页面可信 `keydown`）。 */
  recordKeyboardInput(browserTabId: string, nowMs?: number): void {
    const id = browserTabId.trim();
    if (!id) return;
    const timestamp = nowMs ?? this.nowFn();
    const existing = this.tabs.get(id);
    if (existing) {
      existing.lastInputAtMs = Math.max(existing.lastInputAtMs, timestamp);
    } else {
      this.tabs.set(id, { composing: false, lastInputAtMs: timestamp });
    }
  }

  /** 更新中文/CJK IME 组词状态；组词结束时同步刷新短暂冷却时间戳避免瞬间抢焦。 */
  setComposing(browserTabId: string, composing: boolean, nowMs?: number): void {
    const id = browserTabId.trim();
    if (!id) return;
    const timestamp = nowMs ?? this.nowFn();
    const existing = this.tabs.get(id);
    if (existing) {
      existing.composing = composing;
      existing.lastInputAtMs = Math.max(existing.lastInputAtMs, timestamp);
    } else {
      this.tabs.set(id, { composing, lastInputAtMs: timestamp });
    }
  }

  /** 查询指定标签页当前是否应礼貌避让用户输入。 */
  getBusyState(browserTabId: string, nowMs?: number): UserTypingBusyState {
    const state = this.tabs.get(browserTabId.trim());
    if (!state) {
      return {
        busy: false,
        reason: null,
        retryAfterMs: 0,
        composing: false,
      };
    }
    const current = nowMs ?? this.nowFn();
    if (state.composing) {
      return {
        busy: true,
        reason: 'ime_composing',
        retryAfterMs: this.cooldownMs,
        composing: true,
      };
    }
    const elapsed = current - state.lastInputAtMs;
    if (elapsed >= 0 && elapsed < this.cooldownMs) {
      return {
        busy: true,
        reason: 'recent_user_typing',
        retryAfterMs: Math.max(100, this.cooldownMs - elapsed),
        composing: false,
      };
    }
    return {
      busy: false,
      reason: null,
      retryAfterMs: 0,
      composing: false,
    };
  }

  /** 标签页销毁或导航切页时清理该标签页的输入状态。 */
  clearTab(browserTabId: string): void {
    this.tabs.delete(browserTabId.trim());
  }

  /** 重置所有标签页状态。 */
  clearAll(): void {
    this.tabs.clear();
  }
}
