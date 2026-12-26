import type { BrowserTabSnapshot } from '@ello/desktop-contract';

import {
  extractCdpExceptionMessage,
  formatCdpConsoleArgs,
} from './cdp-key-map.js';
import type { ElectronDebuggerLease } from './cdp-proxy.js';
import type { ElectronWebContents } from './electron-types.js';
import {
  DEFAULT_OFFSCREEN_CAPTURE_HEIGHT,
  DEFAULT_OFFSCREEN_CAPTURE_WIDTH,
} from './screenshot-readiness.js';
import type {
  TabDownloadNotification,
  WindowManager,
} from './window-manager.js';

const MAX_COLLECTED_CONSOLE_ERRORS = 50;
const CLEAR_METRICS_TIMEOUT_MS = 500;

export const DEFAULT_ACTION_TIMEOUT_MS = 15_000;
export const DEFAULT_WAIT_POLL_MS = 100;
export const DEFAULT_ELEMENT_WAIT_TIMEOUT_MS = 5_000;
export const MAX_ACTION_TIMEOUT_MS = 120_000;
export const MAX_WAIT_SLEEP_MS = 30_000;

/** 与 `server/biz/service/automation/browser/models.go` 中 `DownloadEffect` 对齐的下载归属载荷。 */
export interface HostBridgeDownloadEffect {
  filename: string;
  url?: string;
  mime_type?: string;
  size_bytes?: number;
  initiated_by_bot_id?: string;
  initiated_by_bot_name?: string;
}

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
  downloads: HostBridgeDownloadEffect[];
  new_tab_ids: string[];
  blocked_print: boolean;
  signals?: Record<string, unknown>;
  error_code?: string;
  error_message?: string;
}

export interface ActionEffects {
  console_errors: string[];
  dialogs: string[];
  downloads: HostBridgeDownloadEffect[];
  new_tab_ids: string[];
  blocked_print: boolean;
  signals?: Record<string, unknown>;
}

interface CdpEvalRawResult {
  result?: {
    type?: string;
    subtype?: string;
    value?: unknown;
    objectId?: string;
    description?: string;
  };
  exceptionDetails?: unknown;
}

interface TabDialogHoldState {
  lease: ElectronDebuggerLease;
  consumerId: string;
  type: string;
  message: string;
  defaultPrompt: string;
  cleanup: () => void;
}

/** 进程内单调递增消费者序号，确保同一 `ElectronDebuggerLease` 上的并发或嵌套租约互不覆盖。 */
let cdpConsumerSeq = 0;

/**
 * 按 `WindowManager` 实例隔离的单标签串行队列：
 * 保证同一 `browser_tab_id` 不会出现并发 `browser.action` / `browser.snapshot` 交错修改焦点、输入事件或设备视口覆写。
 */
const tabSerialQueues = new WeakMap<
  WindowManager,
  Map<string, Promise<void>>
>();

/**
 * 按 `WindowManager` 实例隔离的弹窗租约保持表：
 * 当某次交互触发 `Page.javascriptDialogOpening` 时，通过独立租约消费者 `hb-dialog-hold-*` 保持 debugger 附加态，
 * 避免动作返回释放最后一个租约导致 Chromium 自动关闭模态弹窗，确保后续 `action: "dialog"` 可真实调用
 * `Page.handleJavaScriptDialog`；弹窗关闭、debugger 分离或标签销毁时自动清理，杜绝僵尸监听。
 */
const tabDialogHolds = new WeakMap<
  WindowManager,
  Map<string, TabDialogHoldState>
>();
const boundTabCloseCleanups = new WeakSet<WindowManager>();

/** 结构化 CDP 动作执行错误，携带可直接回传给服务端的标准错误码。 */
export class CdpActionError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.code = code;
  }
}

export function nextCdpConsumerId(prefix: string): string {
  cdpConsumerSeq += 1;
  return `${prefix}-${String(cdpConsumerSeq)}`;
}

export function asOptionalTrimmedString(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

export function asRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return null;
  }
  return value as Record<string, unknown>;
}

export function stripLeadingAt(value: string | undefined): string | undefined {
  if (!value) return undefined;
  const cleaned = value.replace(/^@+/, '').trim();
  return cleaned.length > 0 ? cleaned : undefined;
}

export function resolveActionTimeoutMs(rawTimeout: unknown): number {
  if (
    typeof rawTimeout === 'number' &&
    Number.isFinite(rawTimeout) &&
    rawTimeout > 0
  ) {
    return Math.min(
      Math.max(Math.floor(rawTimeout), 100),
      MAX_ACTION_TIMEOUT_MS,
    );
  }
  return DEFAULT_ACTION_TIMEOUT_MS;
}

export function createEmptyEffects(): ActionEffects {
  return {
    console_errors: [],
    dialogs: [],
    downloads: [],
    new_tab_ids: [],
    blocked_print: false,
  };
}

function isDebuggerDetachError(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : String(err);
  return /debugger lease is not active|not attached|detached|session closed|target closed|cannot attach debugger/i.test(
    msg,
  );
}

function inferFilenameFromUrl(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    const segments = parsed.pathname.split('/').filter(Boolean);
    const last = segments.at(-1);
    return last ? decodeURIComponent(last) : 'download';
  } catch {
    return 'download';
  }
}

function getOrCreateTabQueueMap(
  windowManager: WindowManager,
): Map<string, Promise<void>> {
  let map = tabSerialQueues.get(windowManager);
  if (!map) {
    map = new Map<string, Promise<void>>();
    tabSerialQueues.set(windowManager, map);
  }
  return map;
}

/** 将同一标签页上的并发 CDP 动作严格串行化，空闲后立即回收队列条目。 */
export async function serializeTabAction<T>(
  windowManager: WindowManager,
  browserTabId: string,
  task: () => Promise<T>,
): Promise<T> {
  const queueMap = getOrCreateTabQueueMap(windowManager);
  const previous = queueMap.get(browserTabId) ?? Promise.resolve();
  let releaseTurn!: () => void;
  const currentTurn = new Promise<void>((resolve) => {
    releaseTurn = resolve;
  });
  const chained = previous.then(() => currentTurn);
  queueMap.set(browserTabId, chained);

  await previous;
  try {
    return await task();
  } finally {
    releaseTurn();
    if (queueMap.get(browserTabId) === chained) {
      queueMap.delete(browserTabId);
    }
  }
}

function getOrCreateDialogHoldMap(
  windowManager: WindowManager,
): Map<string, TabDialogHoldState> {
  let map = tabDialogHolds.get(windowManager);
  if (!map) {
    map = new Map<string, TabDialogHoldState>();
    tabDialogHolds.set(windowManager, map);
  }
  if (!boundTabCloseCleanups.has(windowManager)) {
    boundTabCloseCleanups.add(windowManager);
    windowManager.onTabClosed((closedTabId) => {
      releaseTabDialogHold(windowManager, closedTabId);
    });
  }
  return map;
}

/** 释放指定标签页持有的 JS 模态弹窗 debugger 租约并清理对应事件监听。 */
export function releaseTabDialogHold(
  windowManager: WindowManager,
  browserTabId: string,
): void {
  const map = tabDialogHolds.get(windowManager);
  const existing = map?.get(browserTabId);
  if (!existing || !map) return;
  map.delete(browserTabId);
  existing.cleanup();
  existing.lease.release(existing.consumerId);
}

/** 获取指定标签页的 JS 模态弹窗 debugger 保持租约，防止动作结束后自动分离导致弹窗被关闭。 */
export function acquireTabDialogHold(
  windowManager: WindowManager,
  browserTabId: string,
  lease: ElectronDebuggerLease,
  info: { type: string; message: string; defaultPrompt: string },
): void {
  const map = getOrCreateDialogHoldMap(windowManager);
  const existing = map.get(browserTabId);
  if (existing) {
    existing.type = info.type;
    existing.message = info.message;
    existing.defaultPrompt = info.defaultPrompt;
    return;
  }
  const consumerId = nextCdpConsumerId('hb-dialog-hold');
  try {
    lease.acquire(consumerId);
  } catch {
    return;
  }
  const unsubEvent = lease.onEvent((method) => {
    if (method === 'Page.javascriptDialogClosed') {
      releaseTabDialogHold(windowManager, browserTabId);
    }
  });
  const unsubDetach = lease.onDetach(() => {
    const current = map.get(browserTabId);
    if (current?.consumerId === consumerId) {
      map.delete(browserTabId);
      current.cleanup();
    }
  });
  map.set(browserTabId, {
    lease,
    consumerId,
    type: info.type,
    message: info.message,
    defaultPrompt: info.defaultPrompt,
    cleanup: () => {
      unsubEvent();
      unsubDetach();
    },
  });
}

export function buildErrorOutput(
  tab: BrowserTabSnapshot | null,
  errorCode: string,
  errorMessage: string,
  effects?: ActionEffects,
): HostBridgeDriverOutput {
  const eff = effects ?? createEmptyEffects();
  return {
    ok: false,
    output: '',
    url: tab?.url ?? '',
    title: tab?.title ?? '',
    navigated: false,
    console_errors: eff.console_errors,
    dialogs: eff.dialogs,
    downloads: eff.downloads,
    new_tab_ids: eff.new_tab_ids,
    blocked_print: eff.blocked_print,
    ...(eff.signals && Object.keys(eff.signals).length > 0
      ? { signals: eff.signals }
      : {}),
    error_code: errorCode,
    error_message: errorMessage,
  };
}

export function buildSuccessOutput(
  tab: BrowserTabSnapshot,
  fields: {
    output: string;
    url?: string;
    title?: string;
    navigated?: boolean;
    snapshot?: string;
    effects?: ActionEffects;
  },
): HostBridgeDriverOutput {
  const eff = fields.effects ?? createEmptyEffects();
  return {
    ok: true,
    output: fields.output,
    url: fields.url ?? tab.url,
    title: fields.title ?? tab.title,
    navigated: fields.navigated ?? false,
    ...(fields.snapshot !== undefined ? { snapshot: fields.snapshot } : {}),
    console_errors: eff.console_errors,
    dialogs: eff.dialogs,
    downloads: eff.downloads,
    new_tab_ids: eff.new_tab_ids,
    blocked_print: eff.blocked_print,
    ...(eff.signals && Object.keys(eff.signals).length > 0
      ? { signals: eff.signals }
      : {}),
  };
}

export function buildDialogShortCircuitOutput(
  tabSnap: BrowserTabSnapshot,
  dialogSummary: string,
  effects: ActionEffects,
): HostBridgeDriverOutput {
  return buildSuccessOutput(tabSnap, {
    output: `JavaScript dialog opened: ${dialogSummary}`,
    url: tabSnap.url,
    title: tabSnap.title,
    navigated: false,
    effects,
  });
}

/** 采集单次动作期间产生的实时浏览器副作用（console_errors、dialogs、downloads、new_tab_ids、blocked_print）。 */
export class ActionEffectsCollector {
  private readonly consoleSeen = new Set<string>();
  private readonly downloadSeen = new Set<string>();
  private readonly newTabSeen = new Set<string>();
  private readonly effects: ActionEffects = createEmptyEffects();
  private readonly botId?: string;
  private readonly botName?: string;
  private readonly unsubscribers: (() => void)[] = [];

  constructor(options: {
    windowManager: WindowManager;
    browserTabId: string;
    botId?: string;
    botName?: string;
  }) {
    this.botId = options.botId;
    this.botName = stripLeadingAt(options.botName);

    this.unsubscribers.push(
      options.windowManager.onTabDownload(
        options.browserTabId,
        (notice: TabDownloadNotification) => {
          this.recordDownload({
            filename: notice.filename,
            url: notice.url,
            ...(notice.sizeBytes !== undefined
              ? { size_bytes: notice.sizeBytes }
              : {}),
            ...(notice.initiatedByBotId
              ? { initiated_by_bot_id: notice.initiatedByBotId }
              : {}),
            ...(notice.initiatedByBotName
              ? {
                  initiated_by_bot_name: stripLeadingAt(
                    notice.initiatedByBotName,
                  ),
                }
              : {}),
          });
        },
      ),
    );

    this.unsubscribers.push(
      options.windowManager.onTabWindowOpen(options.browserTabId, (notice) => {
        this.recordNewTab(notice.url);
      }),
    );
  }

  recordConsoleError(raw: string): void {
    const cleaned = raw.trim();
    if (!cleaned || this.consoleSeen.has(cleaned)) return;
    if (this.effects.console_errors.length >= MAX_COLLECTED_CONSOLE_ERRORS) {
      return;
    }
    this.consoleSeen.add(cleaned);
    this.effects.console_errors.push(cleaned);
  }

  recordDialog(type: string, message: string): string {
    const cleanType = type.trim() || 'alert';
    const cleanMsg = message.trim();
    const summary = cleanMsg ? `${cleanType}: ${cleanMsg}` : cleanType;
    if (!this.effects.dialogs.includes(summary)) {
      this.effects.dialogs.push(summary);
    }
    return summary;
  }

  recordDownload(item: HostBridgeDownloadEffect): void {
    const url = item.url?.trim() ?? '';
    const filename =
      item.filename.trim() || (url ? inferFilenameFromUrl(url) : '');
    if (!filename && !url) return;
    const dedupKey = `${url.toLowerCase()}|${filename.toLowerCase()}`;
    if (this.downloadSeen.has(dedupKey)) return;
    this.downloadSeen.add(dedupKey);
    const botId = item.initiated_by_bot_id?.trim() || this.botId;
    const botName = stripLeadingAt(item.initiated_by_bot_name) || this.botName;
    this.effects.downloads.push({
      filename,
      ...(url ? { url } : {}),
      ...(item.mime_type ? { mime_type: item.mime_type } : {}),
      ...(item.size_bytes !== undefined && item.size_bytes > 0
        ? { size_bytes: item.size_bytes }
        : {}),
      ...(botId ? { initiated_by_bot_id: botId } : {}),
      ...(botName ? { initiated_by_bot_name: botName } : {}),
    });
  }

  recordNewTab(identifier: string): void {
    const cleaned = identifier.trim();
    if (!cleaned || this.newTabSeen.has(cleaned)) return;
    this.newTabSeen.add(cleaned);
    this.effects.new_tab_ids.push(cleaned);
  }

  markBlockedPrint(): void {
    this.effects.blocked_print = true;
    this.addSignal('blocked_print', true);
    this.addSignal('handoff_category', 'native_dialog_print');
  }

  addSignal(key: string, value: unknown): void {
    this.effects.signals ??= {};
    this.effects.signals[key] = value;
  }

  snapshot(): ActionEffects {
    return {
      console_errors: [...this.effects.console_errors],
      dialogs: [...this.effects.dialogs],
      downloads: this.effects.downloads.map((dl) => ({ ...dl })),
      new_tab_ids: [...this.effects.new_tab_ids],
      blocked_print: this.effects.blocked_print,
      ...(this.effects.signals && Object.keys(this.effects.signals).length > 0
        ? { signals: { ...this.effects.signals } }
        : {}),
    };
  }

  dispose(): void {
    while (this.unsubscribers.length > 0) {
      const fn = this.unsubscribers.pop();
      fn?.();
    }
  }
}

export interface CdpSessionContext {
  readonly lease: ElectronDebuggerLease;
  readonly effects: ActionEffectsCollector;
  readonly timeoutMs: number;
  readonly signal: AbortSignal;
  readonly isClosed: () => boolean;
  readonly dialogOpenedPromise: Promise<string>;
  readonly getOpenedDialogSummary: () => string | null;
  send(method: string, params?: Record<string, unknown>): Promise<unknown>;
  evaluate(
    expression: string,
    options?: { awaitPromise?: boolean; userGesture?: boolean },
  ): Promise<{ value: unknown; exceptionMessage?: string }>;
  evaluateForObject(
    expression: string,
    options?: { userGesture?: boolean },
  ): Promise<{ objectId?: string; exceptionMessage?: string }>;
  enableDomDomain(): Promise<void>;
  onEvent(
    listener: (method: string, params: Record<string, unknown>) => void,
  ): () => void;
  remainingMs(): number;
}

/** 以严格截止时间约束异步 Promise，并在结算或超时时精准清理定时器、吸收背景拒绝防止未捕获异常。 */
export function runWithDeadline<T>(
  promise: Promise<T>,
  timeoutMs: number,
  code: string,
  message: string,
): Promise<T> {
  if (timeoutMs <= 0) {
    void promise.catch(() => undefined);
    return Promise.reject(new CdpActionError(code, message));
  }
  return new Promise<T>((resolve, reject) => {
    let settled = false;
    const timer = setTimeout(() => {
      if (settled) return;
      settled = true;
      reject(new CdpActionError(code, message));
    }, timeoutMs);
    promise.then(
      (value) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        resolve(value);
      },
      (err: unknown) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        reject(err instanceof Error ? err : new Error(String(err)));
      },
    );
  });
}

/** 可被 `AbortSignal` 立即中断的等待辅助函数，避免会话超时后残留悬空定时器。 */
export function sleepAbortable(ms: number, signal: AbortSignal): Promise<void> {
  if (ms <= 0 || signal.aborted) {
    return Promise.resolve();
  }
  return new Promise<void>((resolve) => {
    const onAbort = () => {
      clearTimeout(timer);
      resolve();
    };
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal.addEventListener('abort', onAbort, { once: true });
  });
}

/** 将阻塞型 CDP 命令与 `Page.javascriptDialogOpening` 竞态，弹窗弹出时立刻短路返回并吸收残余拒绝。 */
export async function raceWithDialog<T>(
  session: CdpSessionContext,
  promise: Promise<T>,
): Promise<
  { dialogOpened: true; summary: string } | { dialogOpened: false; value: T }
> {
  const existing = session.getOpenedDialogSummary();
  if (existing !== null) {
    void promise.catch(() => undefined);
    return { dialogOpened: true, summary: existing };
  }
  const result = await Promise.race([
    promise.then((value) => ({ dialogOpened: false as const, value })),
    session.dialogOpenedPromise.then((summary) => ({
      dialogOpened: true as const,
      summary,
    })),
  ]);
  if (result.dialogOpened) {
    void promise.catch(() => undefined);
  }
  return result;
}

/**
 * 封装 `ElectronDebuggerLease` 的标准受控执行会话：
 * - 自动启用 `Page` / `Runtime` / `Log` 并实时采集 `effects.*`；
 * - 离屏或 `0x0` 视图自动注入 `1280×800` 设备视口覆写（仅成功后记位，退出时若非弹窗挂起/超时态才在 500ms 短超时内恢复，杜绝死锁）；
 * - 引入 `closed` / `AbortController` 生命周期守卫：一旦进入 `finally`，任何残余异步分支均被 fail-closed 拦截，绝不再调用 `lease.acquire` 或派发幽灵 CDP 命令；
 * - 遇到外部 DevTools detach 且会话仍存活时自动重连并恢复域启用状态（若视图未销毁）；
 * - 强制超时边界并在 `finally` 中释放租约与全部事件监听（零僵尸监听）。
 */
export async function withCdpSession<T>(
  options: {
    windowManager: WindowManager;
    browserTabId: string;
    tabSnap: BrowserTabSnapshot;
    webContents: ElectronWebContents;
    timeoutMs: number;
    botId?: string;
    botName?: string;
    enableDomains?: boolean;
    applyOffscreenMetrics?: boolean;
  },
  fn: (session: CdpSessionContext) => Promise<T>,
): Promise<{ result: T; effects: ActionEffects }> {
  const {
    windowManager,
    browserTabId,
    tabSnap,
    webContents,
    timeoutMs,
    botId,
    botName,
  } = options;
  const lease = windowManager.getLease(browserTabId);
  if (!lease) {
    throw new CdpActionError(
      'DEBUGGER_UNAVAILABLE',
      `Debugger lease is unavailable for tab "${browserTabId}"`,
    );
  }

  const enableDomains = options.enableDomains !== false;
  const needsOffscreenMetrics =
    options.applyOffscreenMetrics !== false &&
    (!tabSnap.visible ||
      tabSnap.bounds.width <= 0 ||
      tabSnap.bounds.height <= 0);

  const consumerId = nextCdpConsumerId('hb-cdp');
  const effects = new ActionEffectsCollector({
    windowManager,
    browserTabId,
    botId,
    botName,
  });

  const startedAt = Date.now();
  const remainingMs = () => Math.max(1, timeoutMs - (Date.now() - startedAt));

  const abortController = new AbortController();
  const sessionState: {
    closed: boolean;
    timedOut: boolean;
    detachedExternally: boolean;
    domDomainEnabled: boolean;
    appliedMetricsOverride: boolean;
    openedDialogSummary: string | null;
  } = {
    closed: false,
    timedOut: false,
    detachedExternally: false,
    domDomainEnabled: false,
    appliedMetricsOverride: false,
    openedDialogSummary: null,
  };
  let resolveDialogOpened!: (summary: string) => void;
  const dialogOpenedPromise = new Promise<string>((resolve) => {
    resolveDialogOpened = resolve;
  });

  const extraListeners = new Set<
    (method: string, params: Record<string, unknown>) => void
  >();

  const assertSessionOpen = (): void => {
    if (sessionState.closed) {
      throw new CdpActionError(
        'SESSION_CLOSED',
        'CDP session has already closed',
      );
    }
  };

  const attachAndEnable = async (): Promise<void> => {
    assertSessionOpen();
    if (webContents.isDestroyed()) {
      throw new CdpActionError(
        'TAB_CLOSED',
        `Browser tab "${browserTabId}" WebContents has been destroyed`,
      );
    }
    lease.acquire(consumerId);
    sessionState.detachedExternally = false;

    if (enableDomains) {
      assertSessionOpen();
      await lease.sendCommand('Page.enable').catch(() => undefined);
      assertSessionOpen();
      await lease.sendCommand('Runtime.enable').catch(() => undefined);
      assertSessionOpen();
      await lease.sendCommand('Log.enable').catch(() => undefined);
      if (sessionState.domDomainEnabled) {
        assertSessionOpen();
        await lease.sendCommand('DOM.enable').catch(() => undefined);
      }
    }
    if (needsOffscreenMetrics) {
      assertSessionOpen();
      const metricsApplied = await lease
        .sendCommand('Emulation.setDeviceMetricsOverride', {
          width: DEFAULT_OFFSCREEN_CAPTURE_WIDTH,
          height: DEFAULT_OFFSCREEN_CAPTURE_HEIGHT,
          deviceScaleFactor: 1,
          mobile: false,
        })
        .then(
          () => true,
          () => false,
        );
      if (metricsApplied && !sessionState.closed) {
        sessionState.appliedMetricsOverride = true;
      }
    }
  };

  const unsubEvent = lease.onEvent((method, params) => {
    if (sessionState.closed) return;
    if (method === 'Runtime.consoleAPICalled') {
      const level = typeof params.type === 'string' ? params.type : '';
      if (level === 'error' || level === 'assert') {
        const text = formatCdpConsoleArgs(params.args);
        if (text) effects.recordConsoleError(text);
      }
    } else if (method === 'Runtime.exceptionThrown') {
      effects.recordConsoleError(
        extractCdpExceptionMessage(params.exceptionDetails),
      );
    } else if (method === 'Log.entryAdded') {
      const entry = asRecord(params.entry);
      if (entry && entry.level === 'error' && typeof entry.text === 'string') {
        effects.recordConsoleError(entry.text);
      }
    } else if (method === 'Page.javascriptDialogOpening') {
      const dlgType =
        typeof params.type === 'string' && params.type.trim()
          ? params.type.trim()
          : 'alert';
      const dlgMessage =
        typeof params.message === 'string' ? params.message : '';
      const defaultPrompt =
        typeof params.defaultPrompt === 'string' ? params.defaultPrompt : '';
      const summary = effects.recordDialog(dlgType, dlgMessage);
      acquireTabDialogHold(windowManager, browserTabId, lease, {
        type: dlgType,
        message: dlgMessage,
        defaultPrompt,
      });
      if (sessionState.openedDialogSummary === null) {
        sessionState.openedDialogSummary = summary;
        resolveDialogOpened(summary);
      }
    } else if (
      method === 'Browser.downloadWillBegin' ||
      method === 'Page.downloadWillBegin'
    ) {
      const url = typeof params.url === 'string' ? params.url : '';
      const filename =
        typeof params.suggestedFilename === 'string'
          ? params.suggestedFilename
          : '';
      effects.recordDownload({ filename, url });
    } else if (method === 'Page.windowOpen') {
      const url = typeof params.url === 'string' ? params.url : '';
      if (url) effects.recordNewTab(url);
    } else if (method === 'Target.targetCreated') {
      const info = asRecord(params.targetInfo);
      if (info && info.type === 'page') {
        const id =
          typeof info.targetId === 'string'
            ? info.targetId
            : typeof info.url === 'string'
              ? info.url
              : '';
        if (id) effects.recordNewTab(id);
      }
    }

    for (const listener of [...extraListeners]) {
      try {
        listener(method, params);
      } catch {
        // 忽略单个监听异常，确保其余观察者收到事件。
      }
    }
  });

  const unsubDetach = lease.onDetach(() => {
    sessionState.detachedExternally = true;
    sessionState.appliedMetricsOverride = false;
  });

  const sendWithRecovery = async (
    method: string,
    params?: Record<string, unknown>,
  ): Promise<unknown> => {
    assertSessionOpen();
    const attemptSend = async (): Promise<unknown> => {
      assertSessionOpen();
      if (sessionState.detachedExternally || !lease.isAttached) {
        await attachAndEnable();
      }
      assertSessionOpen();
      return await lease.sendCommand(method, params);
    };
    try {
      return await attemptSend();
    } catch (err) {
      assertSessionOpen();
      if (!webContents.isDestroyed() && isDebuggerDetachError(err)) {
        sessionState.detachedExternally = true;
        try {
          await attachAndEnable();
          assertSessionOpen();
          return await lease.sendCommand(method, params);
        } catch (retryErr) {
          if (retryErr instanceof CdpActionError) {
            throw retryErr;
          }
          throw new CdpActionError(
            'DEBUGGER_DETACHED',
            retryErr instanceof Error ? retryErr.message : String(retryErr),
          );
        }
      }
      throw err;
    }
  };

  const session: CdpSessionContext = {
    lease,
    effects,
    timeoutMs,
    signal: abortController.signal,
    isClosed: () => sessionState.closed,
    dialogOpenedPromise,
    getOpenedDialogSummary: () => sessionState.openedDialogSummary,
    send: sendWithRecovery,
    async evaluate(
      expression: string,
      evalOpts?: { awaitPromise?: boolean; userGesture?: boolean },
    ): Promise<{ value: unknown; exceptionMessage?: string }> {
      assertSessionOpen();
      const raw = (await sendWithRecovery('Runtime.evaluate', {
        expression,
        returnByValue: true,
        awaitPromise: evalOpts?.awaitPromise ?? false,
        userGesture: evalOpts?.userGesture ?? false,
      })) as CdpEvalRawResult | null;
      if (raw?.exceptionDetails) {
        return {
          value: undefined,
          exceptionMessage: extractCdpExceptionMessage(raw.exceptionDetails),
        };
      }
      return { value: raw?.result?.value };
    },
    async evaluateForObject(
      expression: string,
      evalOpts?: { userGesture?: boolean },
    ): Promise<{ objectId?: string; exceptionMessage?: string }> {
      assertSessionOpen();
      const raw = (await sendWithRecovery('Runtime.evaluate', {
        expression,
        returnByValue: false,
        awaitPromise: false,
        userGesture: evalOpts?.userGesture ?? false,
      })) as CdpEvalRawResult | null;
      if (raw?.exceptionDetails) {
        return {
          exceptionMessage: extractCdpExceptionMessage(raw.exceptionDetails),
        };
      }
      return {
        objectId:
          typeof raw?.result?.objectId === 'string'
            ? raw.result.objectId
            : undefined,
      };
    },
    async enableDomDomain(): Promise<void> {
      assertSessionOpen();
      sessionState.domDomainEnabled = true;
      await sendWithRecovery('DOM.enable');
    },
    onEvent(listener) {
      extraListeners.add(listener);
      return () => {
        extraListeners.delete(listener);
      };
    },
    remainingMs,
  };

  try {
    await runWithDeadline(
      attachAndEnable(),
      remainingMs(),
      'ACTION_TIMEOUT',
      `Timed out attaching CDP session after ${String(timeoutMs)}ms`,
    );
    const result = await runWithDeadline(
      fn(session),
      remainingMs(),
      'ACTION_TIMEOUT',
      `Browser action timed out after ${String(timeoutMs)}ms`,
    );
    return { result, effects: effects.snapshot() };
  } catch (err) {
    if (err instanceof CdpActionError && err.code === 'ACTION_TIMEOUT') {
      sessionState.timedOut = true;
    }
    throw err;
  } finally {
    // 立即封口会话并广播取消信号，阻断超时或弹窗短路后仍在途的后台步骤继续重连租约或派发幽灵命令。
    sessionState.closed = true;
    abortController.abort();
    extraListeners.clear();
    unsubEvent();
    unsubDetach();

    // 若模态弹窗挂起或本轮动作已超时，跳过 clearDeviceMetricsOverride（渲染主线程可能被弹窗或死循环阻塞）；
    // 其余正常路径亦必须受 500ms 短超时保护，确保 lease.release 与串行队列永不死锁。
    const canSafelyClearMetrics =
      sessionState.appliedMetricsOverride &&
      sessionState.openedDialogSummary === null &&
      !sessionState.timedOut &&
      lease.isAttached &&
      !webContents.isDestroyed();
    if (canSafelyClearMetrics) {
      await runWithDeadline(
        lease.sendCommand('Emulation.clearDeviceMetricsOverride'),
        CLEAR_METRICS_TIMEOUT_MS,
        'CLEANUP_TIMEOUT',
        'Timed out clearing offscreen device metrics override',
      ).catch(() => undefined);
    }

    lease.release(consumerId);
    effects.dispose();
  }
}
