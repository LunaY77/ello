import type {
  BrowserScreenshotResult,
  BrowserTabSnapshot,
} from '@ello/desktop-contract';

import {
  extractCdpExceptionMessage,
  formatCdpConsoleArgs,
  parseCdpKeyChord,
  parseScrollParams,
  parseUploadFilePaths,
} from './cdp-key-map.js';
import type { ElectronDebuggerLease } from './cdp-proxy.js';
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
import type {
  TabDownloadNotification,
  WindowManager,
} from './window-manager.js';

/** 最大快照字符数与元素数量上限，防止超大页面超出 2 MiB WebSocket 帧上限。 */
const MAX_SNAPSHOT_NODES = 400;
const MAX_SNAPSHOT_CHARS = 48_000;
const MAX_READ_CHARS = 48_000;
const MAX_INLINE_SCREENSHOT_DATA_URL_CHARS = 1_500_000;
const MAX_COLLECTED_CONSOLE_ERRORS = 50;
const DEFAULT_ACTION_TIMEOUT_MS = 15_000;
const DEFAULT_WAIT_POLL_MS = 100;
const DEFAULT_ELEMENT_WAIT_TIMEOUT_MS = 5_000;
const MAX_ACTION_TIMEOUT_MS = 120_000;
const MAX_WAIT_SLEEP_MS = 30_000;

const BRIDGE_JPEG_FALLBACK_QUALITIES = [80, 50, 30] as const;
const REGION_PNG_FALLBACK_SCALES = [1, 0.75, 0.5] as const;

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

export interface HostBridgeBrowserExecDeps {
  windowManager: WindowManager;
  /** 当目标 `browser_tab_id` 尚未在桌面 `WindowManager` 物化时，按需向本机控制面回查持久化 URL。 */
  lookupTabUrl?: (browserTabId: string) => Promise<string | null>;
}

interface ActionEffects {
  console_errors: string[];
  dialogs: string[];
  downloads: HostBridgeDownloadEffect[];
  new_tab_ids: string[];
  blocked_print: boolean;
  signals?: Record<string, unknown>;
}

interface SnapshotScriptResult {
  snapshot: string;
  url: string;
  title: string;
  refCount: number;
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

/**
 * 进程内单调递增消费者序号，确保同一 `ElectronDebuggerLease` 上的并发或嵌套租约互不覆盖。
 */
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

class CdpActionError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.code = code;
  }
}

function nextCdpConsumerId(prefix: string): string {
  cdpConsumerSeq += 1;
  return `${prefix}-${String(cdpConsumerSeq)}`;
}

function asOptionalTrimmedString(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return null;
  }
  return value as Record<string, unknown>;
}

function stripLeadingAt(value: string | undefined): string | undefined {
  if (!value) return undefined;
  const cleaned = value.replace(/^@+/, '').trim();
  return cleaned.length > 0 ? cleaned : undefined;
}

function isUsableTargetUrl(raw: string | null | undefined): raw is string {
  if (!raw) return false;
  const trimmed = raw.trim();
  return Boolean(trimmed) && trimmed.toLowerCase() !== 'about:blank';
}

function resolveActionTimeoutMs(rawTimeout: unknown): number {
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

function createEmptyEffects(): ActionEffects {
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
async function serializeTabAction<T>(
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

function releaseTabDialogHold(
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

function acquireTabDialogHold(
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

function buildErrorOutput(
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

function buildSuccessOutput(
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

/** 采集单次动作期间产生的实时浏览器副作用（console_errors、dialogs、downloads、new_tab_ids、blocked_print）。 */
class ActionEffectsCollector {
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

interface CdpSessionContext {
  readonly lease: ElectronDebuggerLease;
  readonly effects: ActionEffectsCollector;
  readonly timeoutMs: number;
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

function runWithDeadline<T>(
  promise: Promise<T>,
  timeoutMs: number,
  code: string,
  message: string,
): Promise<T> {
  if (timeoutMs <= 0) {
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

/**
 * 封装 `ElectronDebuggerLease` 的标准受控执行会话：
 * - 自动启用 `Page` / `Runtime` / `Log` 并实时采集 `effects.*`；
 * - 离屏或 `0x0` 视图自动注入 `1280×800` 设备视口覆写，退出时精准恢复；
 * - 遇到外部 DevTools detach 时自动重连并恢复域启用状态（若视图未销毁）；
 * - 强制超时边界并在 `finally` 中释放租约与全部事件监听（零僵尸监听）。
 */
async function withCdpSession<T>(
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

  const sessionState = {
    detachedExternally: false,
    domDomainEnabled: false,
    appliedMetricsOverride: false,
  };
  let openedDialogSummary: string | null = null;
  let resolveDialogOpened!: (summary: string) => void;
  const dialogOpenedPromise = new Promise<string>((resolve) => {
    resolveDialogOpened = resolve;
  });

  const extraListeners = new Set<
    (method: string, params: Record<string, unknown>) => void
  >();

  const attachAndEnable = async (): Promise<void> => {
    if (webContents.isDestroyed()) {
      throw new CdpActionError(
        'TAB_CLOSED',
        `Browser tab "${browserTabId}" WebContents has been destroyed`,
      );
    }
    lease.acquire(consumerId);
    sessionState.detachedExternally = false;

    if (enableDomains) {
      await lease.sendCommand('Page.enable').catch(() => undefined);
      await lease.sendCommand('Runtime.enable').catch(() => undefined);
      await lease.sendCommand('Log.enable').catch(() => undefined);
      if (sessionState.domDomainEnabled) {
        await lease.sendCommand('DOM.enable').catch(() => undefined);
      }
    }
    if (needsOffscreenMetrics) {
      await lease
        .sendCommand('Emulation.setDeviceMetricsOverride', {
          width: DEFAULT_OFFSCREEN_CAPTURE_WIDTH,
          height: DEFAULT_OFFSCREEN_CAPTURE_HEIGHT,
          deviceScaleFactor: 1,
          mobile: false,
        })
        .catch(() => undefined);
      sessionState.appliedMetricsOverride = true;
    }
  };

  const unsubEvent = lease.onEvent((method, params) => {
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
      if (openedDialogSummary === null) {
        openedDialogSummary = summary;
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
    const attemptSend = async (): Promise<unknown> => {
      if (sessionState.detachedExternally || !lease.isAttached) {
        await attachAndEnable();
      }
      return await lease.sendCommand(method, params);
    };
    try {
      return await attemptSend();
    } catch (err) {
      if (!webContents.isDestroyed() && isDebuggerDetachError(err)) {
        sessionState.detachedExternally = true;
        try {
          await attachAndEnable();
          return await lease.sendCommand(method, params);
        } catch (retryErr) {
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
    dialogOpenedPromise,
    getOpenedDialogSummary: () => openedDialogSummary,
    send: sendWithRecovery,
    async evaluate(
      expression: string,
      evalOpts?: { awaitPromise?: boolean; userGesture?: boolean },
    ): Promise<{ value: unknown; exceptionMessage?: string }> {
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
  } finally {
    extraListeners.clear();
    unsubEvent();
    unsubDetach();
    if (
      sessionState.appliedMetricsOverride &&
      lease.isAttached &&
      !webContents.isDestroyed()
    ) {
      await lease
        .sendCommand('Emulation.clearDeviceMetricsOverride')
        .catch(() => undefined);
    }
    lease.release(consumerId);
    effects.dispose();
  }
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

/** 构造幂等的页面 `window.print()` 拦截器片段（不写任何 DOM 属性，仅递增 Symbol 计数）。 */
const INSTALL_PRINT_GUARD_SNIPPET = `
  var PRINT_SYM = Symbol.for('ello.cdpPrintGuard');
  if (!window[PRINT_SYM]) {
    var printState = { count: 0 };
    window[PRINT_SYM] = printState;
    try {
      window.print = function() { printState.count += 1; };
    } catch (_) {}
  }
  var printCountBefore = window[PRINT_SYM].count || 0;
`;

/** 构造在 guest 页面内查找 ref/selector 元素的公共片段。 */
const RESOLVE_TARGET_HELPER_SNIPPET = `
  var REG_SYM = Symbol.for('ello.hostBridgeRefs');
  var refMap = window[REG_SYM] instanceof Map ? window[REG_SYM] : null;
  function resolveTarget(ref, selector) {
    if (ref && refMap) {
      var fromRef = refMap.get(ref);
      if (fromRef && fromRef.isConnected) return fromRef;
    }
    if (selector) {
      try {
        var found = document.querySelector(selector);
        if (found) return found;
      } catch (err) {
        return { __selectorError: String(err) };
      }
    }
    return null;
  }
  function isElementDisabled(el) {
    return Boolean(el.disabled) || el.getAttribute('aria-disabled') === 'true';
  }
  function isElementVisible(el) {
    if (!(el instanceof Element)) return false;
    if (el.hasAttribute('hidden')) return false;
    var style = window.getComputedStyle(el);
    if (!style || style.display === 'none' || style.visibility === 'hidden') return false;
    var rect = el.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0;
  }
  function labelFor(el, fallback) {
    return String(fallback || el.getAttribute('aria-label') || el.innerText || el.tagName || '').replace(/\\s+/g, ' ').trim().slice(0, 64);
  }
`;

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

async function readPostActionPageState(
  session: CdpSessionContext,
  printCountBefore: number,
): Promise<{ url?: string; title?: string; blockedPrint: boolean }> {
  if (session.getOpenedDialogSummary() !== null) {
    return { blockedPrint: false };
  }
  try {
    const res = await session.evaluate(`(function(){
      var PRINT_SYM = Symbol.for('ello.cdpPrintGuard');
      var st = window[PRINT_SYM];
      return {
        url: window.location.href || '',
        title: document.title || '',
        printCount: st && typeof st.count === 'number' ? st.count : 0
      };
    })()`);
    const val = res.value as
      { url?: string; title?: string; printCount?: number } | undefined;
    const printCountAfter =
      typeof val?.printCount === 'number' ? val.printCount : printCountBefore;
    const blockedPrint = printCountAfter > printCountBefore;
    if (blockedPrint) {
      session.effects.markBlockedPrint();
    }
    return {
      url:
        typeof val?.url === 'string' && val.url && val.url !== 'about:blank'
          ? val.url
          : undefined,
      title: typeof val?.title === 'string' ? val.title : undefined,
      blockedPrint,
    };
  } catch {
    return { blockedPrint: false };
  }
}

async function raceWithDialog<T>(
  session: CdpSessionContext,
  promise: Promise<T>,
): Promise<
  { dialogOpened: true; summary: string } | { dialogOpened: false; value: T }
> {
  const existing = session.getOpenedDialogSummary();
  if (existing !== null) {
    return { dialogOpened: true, summary: existing };
  }
  return await Promise.race([
    promise.then((value) => ({ dialogOpened: false as const, value })),
    session.dialogOpenedPromise.then((summary) => ({
      dialogOpened: true as const,
      summary,
    })),
  ]);
}

function buildDialogShortCircuitOutput(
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
    const consumerId = nextCdpConsumerId('hb-shot');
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
 * 执行服务端通过 HostBridge 下发的 `browser.snapshot` RPC，
 * 通过 `ElectronDebuggerLease`（CDP）在真实 `WebContentsView` 中采集 DOM/无障碍快照。
 */
export async function executeHostBridgeBrowserSnapshot(
  deps: HostBridgeBrowserExecDeps,
  params: Record<string, unknown>,
  browserTabId: string,
): Promise<HostBridgeDriverOutput> {
  return await serializeTabAction(
    deps.windowManager,
    browserTabId,
    async () => {
      const profileId = asOptionalTrimmedString(params.profile_id) ?? 'default';
      const interactiveOnly = params.interactive_only !== false;
      const compact = params.compact !== false;
      const selector = asOptionalTrimmedString(params.selector);
      const timeoutMs = resolveActionTimeoutMs(params.timeout_ms);
      const botId = asOptionalTrimmedString(params.initiated_by_bot_id);
      const botName = asOptionalTrimmedString(params.initiated_by_bot_name);

      const { snapshot: tabSnap, webContents } = await ensureManagedBrowserTab(
        deps,
        browserTabId,
        profileId,
      );

      try {
        const { result, effects } = await withCdpSession(
          {
            windowManager: deps.windowManager,
            browserTabId,
            tabSnap,
            webContents,
            timeoutMs,
            botId,
            botName,
          },
          async (session) => {
            return await session.evaluate(
              buildDomSnapshotScript({ interactiveOnly, compact, selector }),
              { awaitPromise: false, userGesture: false },
            );
          },
        );

        if (result.exceptionMessage) {
          return buildErrorOutput(
            tabSnap,
            'SNAPSHOT_FAILED',
            result.exceptionMessage,
            effects,
          );
        }

        const raw = result.value as Partial<SnapshotScriptResult> | undefined;
        const snapText =
          typeof raw?.snapshot === 'string'
            ? raw.snapshot
            : `page "${tabSnap.title || tabSnap.url || browserTabId}" url=${tabSnap.url}`;
        const liveUrl =
          typeof raw?.url === 'string' && raw.url && raw.url !== 'about:blank'
            ? raw.url
            : tabSnap.url;
        const liveTitle =
          typeof raw?.title === 'string' ? raw.title : tabSnap.title;

        return buildSuccessOutput(tabSnap, {
          output: snapText,
          snapshot: snapText,
          url: liveUrl,
          title: liveTitle,
          effects,
        });
      } catch (err) {
        if (err instanceof CdpActionError) {
          return buildErrorOutput(tabSnap, err.code, err.message);
        }
        return buildErrorOutput(
          tabSnap,
          'SNAPSHOT_FAILED',
          err instanceof Error ? err.message : String(err),
        );
      }
    },
  );
}

async function runCdpRegionScreenshot(
  session: CdpSessionContext,
  tabSnap: BrowserTabSnapshot,
  ref: string | undefined,
  selector: string | undefined,
): Promise<HostBridgeDriverOutput> {
  const probe = await session.evaluate(
    `(function(args) {
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      var target = resolveTarget(args.ref, args.selector);
      if (target && target.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
      }
      if (!target) {
        return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector || '(none)') };
      }
      if (typeof target.scrollIntoView === 'function') {
        target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
      }
      var rect = target.getBoundingClientRect();
      if (!rect || rect.width <= 0 || rect.height <= 0) {
        return { ok: false, error_code: 'EMPTY_ELEMENT_RECT', error_message: 'Target element has zero width or height' };
      }
      return {
        ok: true,
        rect: {
          x: Math.max(0, rect.left + (window.scrollX || 0)),
          y: Math.max(0, rect.top + (window.scrollY || 0)),
          width: rect.width,
          height: rect.height
        },
        url: window.location.href || '',
        title: document.title || ''
      };
    })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
  );

  if (probe.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'SCREENSHOT_FAILED',
      probe.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const info = probe.value as
    | {
        ok: boolean;
        error_code?: string;
        error_message?: string;
        rect?: { x: number; y: number; width: number; height: number };
        url?: string;
        title?: string;
      }
    | undefined;
  if (!info?.ok || !info.rect) {
    return buildErrorOutput(
      tabSnap,
      info?.error_code ?? 'ELEMENT_NOT_FOUND',
      info?.error_message ?? 'Target element not found for screenshot',
      session.effects.snapshot(),
    );
  }

  const clipBase = {
    x: info.rect.x,
    y: info.rect.y,
    width: info.rect.width,
    height: info.rect.height,
  };

  for (const scale of REGION_PNG_FALLBACK_SCALES) {
    const res = (await session.send('Page.captureScreenshot', {
      format: 'png',
      clip: { ...clipBase, scale },
    })) as { data?: unknown } | null;
    if (res && typeof res.data === 'string' && res.data.length > 0) {
      const dataUrl = `data:image/png;base64,${res.data}`;
      if (dataUrl.length <= MAX_INLINE_SCREENSHOT_DATA_URL_CHARS) {
        return buildSuccessOutput(tabSnap, {
          output: dataUrl,
          url: info.url && info.url !== 'about:blank' ? info.url : tabSnap.url,
          title: info.title || tabSnap.title,
          navigated: false,
          effects: session.effects.snapshot(),
        });
      }
    }
  }

  for (const quality of BRIDGE_JPEG_FALLBACK_QUALITIES) {
    const res = (await session.send('Page.captureScreenshot', {
      format: 'jpeg',
      quality,
      clip: { ...clipBase, scale: 1 },
    })) as { data?: unknown } | null;
    if (res && typeof res.data === 'string' && res.data.length > 0) {
      const dataUrl = `data:image/jpeg;base64,${res.data}`;
      if (dataUrl.length <= MAX_INLINE_SCREENSHOT_DATA_URL_CHARS) {
        return buildSuccessOutput(tabSnap, {
          output: dataUrl,
          url: info.url && info.url !== 'about:blank' ? info.url : tabSnap.url,
          title: info.title || tabSnap.title,
          navigated: false,
          effects: session.effects.snapshot(),
        });
      }
    }
  }

  return buildErrorOutput(
    tabSnap,
    'SCREENSHOT_TOO_LARGE',
    'Captured region screenshot exceeds HostBridge 2 MiB frame safety budget',
    session.effects.snapshot(),
  );
}

async function runCdpScrollAction(
  session: CdpSessionContext,
  tabSnap: BrowserTabSnapshot,
  params: Record<string, unknown>,
  ref: string | undefined,
  selector: string | undefined,
): Promise<HostBridgeDriverOutput> {
  const parsed = parseScrollParams(params);
  if (!parsed.ok) {
    return buildErrorOutput(
      tabSnap,
      parsed.errorCode,
      parsed.errorMessage,
      session.effects.snapshot(),
    );
  }
  const { direction, amount, deltaX, deltaY } = parsed;

  const prep = await session.evaluate(
    `(function(args) {
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      var vw = window.innerWidth || 1280;
      var vh = window.innerHeight || 800;
      if (args.ref || args.selector) {
        var target = resolveTarget(args.ref, args.selector);
        if (target && target.__selectorError) {
          return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
        }
        if (!target) {
          return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
        }
        if (typeof target.scrollIntoView === 'function') {
          target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
        }
        var rect = target.getBoundingClientRect();
        var cx = rect.width > 0 ? Math.max(1, Math.min(vw - 1, Math.round(rect.left + rect.width / 2))) : Math.round(vw / 2);
        var cy = rect.height > 0 ? Math.max(1, Math.min(vh - 1, Math.round(rect.top + rect.height / 2))) : Math.round(vh / 2);
        return {
          ok: true,
          x: cx,
          y: cy,
          label: args.ref || args.selector || target.tagName,
          hasTarget: true,
          beforeX: typeof target.scrollLeft === 'number' ? target.scrollLeft : (window.scrollX || 0),
          beforeY: typeof target.scrollTop === 'number' ? target.scrollTop : (window.scrollY || 0)
        };
      }
      return {
        ok: true,
        x: Math.round(vw / 2),
        y: Math.round(vh / 2),
        hasTarget: false,
        beforeX: window.scrollX || 0,
        beforeY: window.scrollY || 0
      };
    })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
  );

  if (prep.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'SCROLL_FAILED',
      prep.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const prepVal = prep.value as
    | {
        ok: boolean;
        error_code?: string;
        error_message?: string;
        x?: number;
        y?: number;
        label?: string;
        hasTarget?: boolean;
        beforeX?: number;
        beforeY?: number;
      }
    | undefined;
  if (prepVal && !prepVal.ok) {
    return buildErrorOutput(
      tabSnap,
      prepVal.error_code ?? 'SCROLL_FAILED',
      prepVal.error_message ?? 'Scroll target resolution failed',
      session.effects.snapshot(),
    );
  }

  const wheelX = prepVal?.x ?? Math.round(DEFAULT_OFFSCREEN_CAPTURE_WIDTH / 2);
  const wheelY = prepVal?.y ?? Math.round(DEFAULT_OFFSCREEN_CAPTURE_HEIGHT / 2);

  await session.send('Input.dispatchMouseEvent', {
    type: 'mouseWheel',
    x: wheelX,
    y: wheelY,
    deltaX,
    deltaY,
  });

  // 离屏或非平滑滚轮未立即位移时，按同一 deltaX/deltaY 对目标容器或窗口补齐滚动偏移。
  const post = await session.evaluate(
    `(function(args) {
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      if (args.hasTarget) {
        var target = resolveTarget(args.ref, args.selector);
        if (target && !target.__selectorError) {
          var canScrollSelf = (target.scrollHeight > target.clientHeight) || (target.scrollWidth > target.clientWidth);
          if (canScrollSelf && target.scrollLeft === args.beforeX && target.scrollTop === args.beforeY && typeof target.scrollBy === 'function') {
            target.scrollBy(args.deltaX, args.deltaY);
          } else if (!canScrollSelf && (window.scrollX || 0) === args.beforeX && (window.scrollY || 0) === args.beforeY) {
            window.scrollBy(args.deltaX, args.deltaY);
          }
        }
      } else if ((window.scrollX || 0) === args.beforeX && (window.scrollY || 0) === args.beforeY) {
        window.scrollBy(args.deltaX, args.deltaY);
      }
      return { url: window.location.href || '', title: document.title || '' };
    })(${JSON.stringify({
      ref: ref ?? '',
      selector: selector ?? '',
      hasTarget: Boolean(prepVal?.hasTarget),
      beforeX: prepVal?.beforeX ?? 0,
      beforeY: prepVal?.beforeY ?? 0,
      deltaX,
      deltaY,
    })})`,
  );
  const postVal = post.value as { url?: string; title?: string } | undefined;

  const output =
    prepVal?.hasTarget && prepVal.label
      ? `Scrolled ${prepVal.label} ${direction} ${String(amount)}px`
      : `Scrolled ${direction} ${String(amount)}px`;

  return buildSuccessOutput(tabSnap, {
    output,
    url:
      postVal?.url && postVal.url !== 'about:blank' ? postVal.url : tabSnap.url,
    title: postVal?.title || tabSnap.title,
    navigated: false,
    effects: session.effects.snapshot(),
  });
}

async function runCdpHoverAction(
  deps: HostBridgeBrowserExecDeps,
  session: CdpSessionContext,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  ref: string | undefined,
  selector: string | undefined,
): Promise<HostBridgeDriverOutput> {
  if (!ref && !selector) {
    return buildErrorOutput(
      tabSnap,
      'ELEMENT_NOT_FOUND',
      'Action "hover" requires a target ref or selector',
      session.effects.snapshot(),
    );
  }

  const prep = await session.evaluate(
    `(function(args) {
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      var target = resolveTarget(args.ref, args.selector);
      if (target && target.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
      }
      if (!target) {
        return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
      }
      if (typeof target.scrollIntoView === 'function') {
        target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
      }
      if (!isElementVisible(target)) {
        return { ok: false, error_code: 'ELEMENT_NOT_VISIBLE', error_message: 'Target element is not visible: ' + (args.ref || args.selector) };
      }
      var rect = target.getBoundingClientRect();
      return {
        ok: true,
        x: Math.round(rect.left + rect.width / 2),
        y: Math.round(rect.top + rect.height / 2),
        label: labelFor(target, args.ref || args.selector)
      };
    })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
  );

  if (prep.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'HOVER_FAILED',
      prep.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const target = prep.value as
    | {
        ok: boolean;
        error_code?: string;
        error_message?: string;
        x?: number;
        y?: number;
        label?: string;
      }
    | undefined;
  if (
    !target?.ok ||
    typeof target.x !== 'number' ||
    typeof target.y !== 'number'
  ) {
    return buildErrorOutput(
      tabSnap,
      target?.error_code ?? 'ELEMENT_NOT_FOUND',
      target?.error_message ?? 'Target element not found for hover',
      session.effects.snapshot(),
    );
  }

  const label = target.label || ref || selector || 'element';
  deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
    browser_tab_id: browserTabId,
    x: target.x,
    y: target.y,
    action: 'hover',
    label,
  });

  await session.send('Input.dispatchMouseEvent', {
    type: 'mouseMoved',
    x: target.x,
    y: target.y,
    pointerType: 'mouse',
  });

  return buildSuccessOutput(tabSnap, {
    output: `Hovered ${label}`,
    effects: session.effects.snapshot(),
  });
}

async function runCdpClickAction(
  deps: HostBridgeBrowserExecDeps,
  session: CdpSessionContext,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  ref: string | undefined,
  selector: string | undefined,
): Promise<HostBridgeDriverOutput> {
  if (!ref && !selector) {
    return buildErrorOutput(
      tabSnap,
      'ELEMENT_NOT_FOUND',
      'Action "click" requires a target ref or selector',
      session.effects.snapshot(),
    );
  }

  const prep = await session.evaluate(
    `(function(args) {
      ${INSTALL_PRINT_GUARD_SNIPPET}
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      var target = resolveTarget(args.ref, args.selector);
      if (target && target.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
      }
      if (!target) {
        return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
      }
      if (isElementDisabled(target)) {
        return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Target element is disabled: ' + (args.ref || args.selector) };
      }
      if (typeof target.scrollIntoView === 'function') {
        target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
      }
      if (!isElementVisible(target)) {
        return { ok: false, error_code: 'ELEMENT_NOT_VISIBLE', error_message: 'Target element is not visible: ' + (args.ref || args.selector) };
      }
      var rect = target.getBoundingClientRect();
      return {
        ok: true,
        x: Math.round(rect.left + rect.width / 2),
        y: Math.round(rect.top + rect.height / 2),
        label: labelFor(target, args.ref || args.selector),
        printCountBefore: printCountBefore
      };
    })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
    { userGesture: true },
  );

  if (prep.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'CLICK_FAILED',
      prep.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const target = prep.value as
    | {
        ok: boolean;
        error_code?: string;
        error_message?: string;
        x?: number;
        y?: number;
        label?: string;
        printCountBefore?: number;
      }
    | undefined;
  if (
    !target?.ok ||
    typeof target.x !== 'number' ||
    typeof target.y !== 'number'
  ) {
    return buildErrorOutput(
      tabSnap,
      target?.error_code ?? 'ELEMENT_NOT_FOUND',
      target?.error_message ?? 'Target element not found for click',
      session.effects.snapshot(),
    );
  }

  const label = target.label || ref || selector || 'element';
  const prevUrl = tabSnap.url;
  deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
    browser_tab_id: browserTabId,
    x: target.x,
    y: target.y,
    action: 'click',
    label,
  });

  const dispatchClick = async (): Promise<void> => {
    await session.send('Input.dispatchMouseEvent', {
      type: 'mouseMoved',
      x: target.x,
      y: target.y,
      button: 'none',
      buttons: 0,
      pointerType: 'mouse',
    });
    await session.send('Input.dispatchMouseEvent', {
      type: 'mousePressed',
      x: target.x,
      y: target.y,
      button: 'left',
      buttons: 1,
      clickCount: 1,
      pointerType: 'mouse',
    });
    await session.send('Input.dispatchMouseEvent', {
      type: 'mouseReleased',
      x: target.x,
      y: target.y,
      button: 'left',
      buttons: 0,
      clickCount: 1,
      pointerType: 'mouse',
    });
  };

  const raced = await raceWithDialog(session, dispatchClick());
  if (raced.dialogOpened) {
    return buildDialogShortCircuitOutput(
      tabSnap,
      raced.summary,
      session.effects.snapshot(),
    );
  }

  const postState = await readPostActionPageState(
    session,
    target.printCountBefore ?? 0,
  );
  const latestSnap = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
  const effectiveUrl = postState.url ?? latestSnap.url;
  const effectiveTitle = postState.title ?? latestSnap.title;
  const navigated = Boolean(effectiveUrl && effectiveUrl !== prevUrl);
  if (navigated) {
    deps.windowManager.sendToRenderer(
      DESKTOP_IPC_CHANNELS.eventTabUpdated,
      latestSnap,
    );
  }
  return buildSuccessOutput(latestSnap, {
    output: `Clicked ${label}`,
    url: effectiveUrl,
    title: effectiveTitle,
    navigated,
    effects: session.effects.snapshot(),
  });
}

async function runCdpPressAction(
  deps: HostBridgeBrowserExecDeps,
  session: CdpSessionContext,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  ref: string | undefined,
  selector: string | undefined,
  rawKey: string | undefined,
): Promise<HostBridgeDriverOutput> {
  if (!rawKey) {
    return buildErrorOutput(
      tabSnap,
      'INVALID_PARAMS',
      'Action "press" requires a non-empty "key" or "value" parameter',
      session.effects.snapshot(),
    );
  }

  let chord;
  try {
    chord = parseCdpKeyChord(rawKey);
  } catch (err) {
    return buildErrorOutput(
      tabSnap,
      'INVALID_PARAMS',
      err instanceof Error ? err.message : String(err),
      session.effects.snapshot(),
    );
  }

  // Fail-closed 校验目标与焦点：目标未命中、禁用、不可聚焦或当前无聚焦元素（仅 body/documentElement）时一律报错，
  // 绝不静默回退到 document.body 并伪造 ok: true。
  const focusProbe = await session.evaluate(
    `(function(args) {
      ${INSTALL_PRINT_GUARD_SNIPPET}
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      if (args.ref || args.selector) {
        var target = resolveTarget(args.ref, args.selector);
        if (target && target.__selectorError) {
          return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
        }
        if (!target) {
          return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
        }
        if (isElementDisabled(target)) {
          return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Target element is disabled: ' + (args.ref || args.selector) };
        }
        if (!isElementVisible(target)) {
          return { ok: false, error_code: 'ELEMENT_NOT_FOCUSABLE', error_message: 'Target element is hidden and cannot receive focus: ' + (args.ref || args.selector) };
        }
        if (typeof target.scrollIntoView === 'function') {
          target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
        }
        if (typeof target.focus !== 'function') {
          return { ok: false, error_code: 'ELEMENT_NOT_FOCUSABLE', error_message: 'Target element does not support focus()' };
        }
        target.focus({ preventScroll: false });
        var activeAfter = document.activeElement;
        if (!activeAfter || (activeAfter !== target && !target.contains(activeAfter))) {
          return { ok: false, error_code: 'ELEMENT_NOT_FOCUSABLE', error_message: 'Target element refused keyboard focus: ' + (args.ref || args.selector) };
        }
        var rect = target.getBoundingClientRect();
        return {
          ok: true,
          x: Math.round(rect.left + rect.width / 2),
          y: Math.round(rect.top + rect.height / 2),
          label: labelFor(target, args.ref || args.selector),
          printCountBefore: printCountBefore
        };
      }
      var active = document.activeElement;
      if (!active || active === document.body || active === document.documentElement) {
        return {
          ok: false,
          error_code: 'FOCUS_TARGET_MISSING',
          error_message: 'No focused element for press action; specify ref/selector or focus an element first'
        };
      }
      if (isElementDisabled(active)) {
        return {
          ok: false,
          error_code: 'ELEMENT_DISABLED',
          error_message: 'Currently focused element is disabled'
        };
      }
      return {
        ok: true,
        label: labelFor(active, active.tagName),
        printCountBefore: printCountBefore
      };
    })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
    { userGesture: true },
  );

  if (focusProbe.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'PRESS_FAILED',
      focusProbe.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const focused = focusProbe.value as
    | {
        ok: boolean;
        error_code?: string;
        error_message?: string;
        x?: number;
        y?: number;
        label?: string;
        printCountBefore?: number;
      }
    | undefined;
  if (!focused?.ok) {
    return buildErrorOutput(
      tabSnap,
      focused?.error_code ?? 'FOCUS_TARGET_MISSING',
      focused?.error_message ?? 'Target element cannot receive key press',
      session.effects.snapshot(),
    );
  }

  if (typeof focused.x === 'number' && typeof focused.y === 'number') {
    deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
      browser_tab_id: browserTabId,
      x: focused.x,
      y: focused.y,
      action: 'press',
      label: focused.label || chord.raw,
    });
  }

  const prevUrl = tabSnap.url;
  const dispatchKeySequence = async (): Promise<void> => {
    let activeModifiers = 0;
    for (const mod of chord.modifierKeys) {
      activeModifiers |= mod.bit;
      await session.send('Input.dispatchKeyEvent', {
        type: 'rawKeyDown',
        modifiers: activeModifiers,
        key: mod.key,
        code: mod.code,
        windowsVirtualKeyCode: mod.windowsVirtualKeyCode,
        nativeVirtualKeyCode: mod.windowsVirtualKeyCode,
      });
    }

    const downPayload: Record<string, unknown> = {
      type: chord.text ? 'keyDown' : 'rawKeyDown',
      modifiers: chord.modifiers,
      key: chord.key,
      code: chord.code,
      windowsVirtualKeyCode: chord.windowsVirtualKeyCode,
      nativeVirtualKeyCode: chord.nativeVirtualKeyCode,
      ...(chord.text
        ? { text: chord.text, unmodifiedText: chord.unmodifiedText }
        : {}),
      ...(chord.commands ? { commands: chord.commands } : {}),
    };
    await session.send('Input.dispatchKeyEvent', downPayload);

    await session.send('Input.dispatchKeyEvent', {
      type: 'keyUp',
      modifiers: chord.modifiers,
      key: chord.key,
      code: chord.code,
      windowsVirtualKeyCode: chord.windowsVirtualKeyCode,
      nativeVirtualKeyCode: chord.nativeVirtualKeyCode,
    });

    for (let i = chord.modifierKeys.length - 1; i >= 0; i -= 1) {
      const mod = chord.modifierKeys[i];
      if (!mod) continue;
      activeModifiers &= ~mod.bit;
      await session.send('Input.dispatchKeyEvent', {
        type: 'keyUp',
        modifiers: activeModifiers,
        key: mod.key,
        code: mod.code,
        windowsVirtualKeyCode: mod.windowsVirtualKeyCode,
        nativeVirtualKeyCode: mod.windowsVirtualKeyCode,
      });
    }
  };

  const raced = await raceWithDialog(session, dispatchKeySequence());
  if (raced.dialogOpened) {
    return buildDialogShortCircuitOutput(
      tabSnap,
      raced.summary,
      session.effects.snapshot(),
    );
  }

  const postState = await readPostActionPageState(
    session,
    focused.printCountBefore ?? 0,
  );
  const latestSnap = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
  const effectiveUrl = postState.url ?? latestSnap.url;
  const effectiveTitle = postState.title ?? latestSnap.title;
  const navigated = Boolean(effectiveUrl && effectiveUrl !== prevUrl);
  if (navigated) {
    deps.windowManager.sendToRenderer(
      DESKTOP_IPC_CHANNELS.eventTabUpdated,
      latestSnap,
    );
  }
  return buildSuccessOutput(latestSnap, {
    output: `Pressed ${chord.raw}`,
    url: effectiveUrl,
    title: effectiveTitle,
    navigated,
    effects: session.effects.snapshot(),
  });
}

async function runCdpSelectAction(
  deps: HostBridgeBrowserExecDeps,
  session: CdpSessionContext,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  ref: string | undefined,
  selector: string | undefined,
  value: string | undefined,
): Promise<HostBridgeDriverOutput> {
  if (!ref && !selector) {
    return buildErrorOutput(
      tabSnap,
      'ELEMENT_NOT_FOUND',
      'Action "select" requires a target ref or selector',
      session.effects.snapshot(),
    );
  }

  const evalPromise = session.evaluate(
    `(function(args) {
      ${INSTALL_PRINT_GUARD_SNIPPET}
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      var target = resolveTarget(args.ref, args.selector);
      if (target && target.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
      }
      if (!target) {
        return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
      }
      if (!(target instanceof HTMLSelectElement)) {
        return { ok: false, error_code: 'ELEMENT_NOT_SELECT', error_message: 'Target element is not a <select> element' };
      }
      if (isElementDisabled(target)) {
        return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Target <select> element is disabled' };
      }
      var desired = typeof args.value === 'string' ? args.value : '';
      var matched = Array.from(target.options).find(function(opt) {
        return opt.value === desired || String(opt.textContent || '').trim() === desired;
      });
      if (!matched) {
        return { ok: false, error_code: 'OPTION_NOT_FOUND', error_message: 'Option not found: ' + desired };
      }
      if (matched.disabled) {
        return { ok: false, error_code: 'OPTION_DISABLED', error_message: 'Option is disabled: ' + desired };
      }
      if (typeof target.scrollIntoView === 'function') {
        target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
      }
      if (typeof target.focus === 'function') target.focus();
      var prevValue = target.value;
      var tracker = target._valueTracker;
      var desc = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value');
      if (desc && typeof desc.set === 'function') {
        desc.set.call(target, matched.value);
      } else {
        target.value = matched.value;
      }
      matched.selected = true;
      if (tracker && typeof tracker.setValue === 'function') {
        tracker.setValue(prevValue);
      }
      target.dispatchEvent(new Event('input', { bubbles: true }));
      target.dispatchEvent(new Event('change', { bubbles: true }));
      var rect = target.getBoundingClientRect();
      return {
        ok: true,
        output: 'Selected ' + matched.value,
        cursor: {
          x: Math.round(rect.left + rect.width / 2),
          y: Math.round(rect.top + rect.height / 2),
          label: labelFor(target, args.ref || args.selector)
        },
        printCountBefore: printCountBefore
      };
    })(${JSON.stringify({
      ref: ref ?? '',
      selector: selector ?? '',
      value: value ?? '',
    })})`,
    { userGesture: true },
  );

  const raced = await raceWithDialog(session, evalPromise);
  if (raced.dialogOpened) {
    return buildDialogShortCircuitOutput(
      tabSnap,
      raced.summary,
      session.effects.snapshot(),
    );
  }
  if (raced.value.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'SELECT_FAILED',
      raced.value.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const res = raced.value.value as
    | {
        ok: boolean;
        output?: string;
        error_code?: string;
        error_message?: string;
        cursor?: { x: number; y: number; label: string };
        printCountBefore?: number;
      }
    | undefined;
  if (!res?.ok) {
    return buildErrorOutput(
      tabSnap,
      res?.error_code ?? 'SELECT_FAILED',
      res?.error_message ?? 'Select action failed',
      session.effects.snapshot(),
    );
  }

  if (res.cursor) {
    deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
      browser_tab_id: browserTabId,
      x: res.cursor.x,
      y: res.cursor.y,
      action: 'select',
      label: res.cursor.label,
    });
  }
  const postState = await readPostActionPageState(
    session,
    res.printCountBefore ?? 0,
  );
  return buildSuccessOutput(tabSnap, {
    output: res.output ?? `Selected ${value ?? ''}`,
    url: postState.url ?? tabSnap.url,
    title: postState.title ?? tabSnap.title,
    effects: session.effects.snapshot(),
  });
}

async function runCdpFillOrTypeAction(
  deps: HostBridgeBrowserExecDeps,
  session: CdpSessionContext,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  action: 'fill' | 'type',
  ref: string | undefined,
  selector: string | undefined,
  value: string | undefined,
): Promise<HostBridgeDriverOutput> {
  if (!ref && !selector) {
    return buildErrorOutput(
      tabSnap,
      'ELEMENT_NOT_FOUND',
      `Action "${action}" requires a target ref or selector`,
      session.effects.snapshot(),
    );
  }
  const textValue = typeof value === 'string' ? value : '';

  if (action === 'fill') {
    const evalPromise = session.evaluate(
      `(function(args) {
        ${INSTALL_PRINT_GUARD_SNIPPET}
        ${RESOLVE_TARGET_HELPER_SNIPPET}
        var target = resolveTarget(args.ref, args.selector);
        if (target && target.__selectorError) {
          return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
        }
        if (!target) {
          return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
        }
        if (isElementDisabled(target)) {
          return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Target element is disabled' };
        }
        if (typeof target.scrollIntoView === 'function') {
          target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
        }
        if (typeof target.focus === 'function') target.focus();
        var rect = target.getBoundingClientRect();
        var cursor = {
          x: Math.round(rect.left + rect.width / 2),
          y: Math.round(rect.top + rect.height / 2),
          label: labelFor(target, args.ref || args.selector)
        };
        if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
          var prevVal = target.value;
          var tracker = target._valueTracker;
          var proto = target instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
          var desc = Object.getOwnPropertyDescriptor(proto, 'value');
          if (desc && typeof desc.set === 'function') desc.set.call(target, args.value);
          else target.value = args.value;
          if (tracker && typeof tracker.setValue === 'function') tracker.setValue(prevVal);
          target.dispatchEvent(new Event('input', { bubbles: true }));
          target.dispatchEvent(new Event('change', { bubbles: true }));
          return { ok: true, output: 'Filled ' + cursor.label + ' (' + args.value.length + ' chars)', cursor: cursor, printCountBefore: printCountBefore };
        }
        if (target.isContentEditable) {
          target.textContent = args.value;
          target.dispatchEvent(new Event('input', { bubbles: true }));
          return { ok: true, output: 'Filled ' + cursor.label + ' (' + args.value.length + ' chars)', cursor: cursor, printCountBefore: printCountBefore };
        }
        return { ok: false, error_code: 'ELEMENT_NOT_EDITABLE', error_message: 'Target element is not an input, textarea, or contenteditable element' };
      })(${JSON.stringify({
        ref: ref ?? '',
        selector: selector ?? '',
        value: textValue,
      })})`,
      { userGesture: true },
    );

    const raced = await raceWithDialog(session, evalPromise);
    if (raced.dialogOpened) {
      return buildDialogShortCircuitOutput(
        tabSnap,
        raced.summary,
        session.effects.snapshot(),
      );
    }
    if (raced.value.exceptionMessage) {
      return buildErrorOutput(
        tabSnap,
        'FILL_FAILED',
        raced.value.exceptionMessage,
        session.effects.snapshot(),
      );
    }
    const res = raced.value.value as
      | {
          ok: boolean;
          output?: string;
          error_code?: string;
          error_message?: string;
          cursor?: { x: number; y: number; label: string };
          printCountBefore?: number;
        }
      | undefined;
    if (!res?.ok) {
      return buildErrorOutput(
        tabSnap,
        res?.error_code ?? 'FILL_FAILED',
        res?.error_message ?? 'Fill action failed',
        session.effects.snapshot(),
      );
    }
    if (res.cursor) {
      deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
        browser_tab_id: browserTabId,
        x: res.cursor.x,
        y: res.cursor.y,
        action: 'fill',
        label: res.cursor.label,
      });
    }
    const postState = await readPostActionPageState(
      session,
      res.printCountBefore ?? 0,
    );
    return buildSuccessOutput(tabSnap, {
      output: res.output ?? `Filled ${ref ?? selector ?? 'element'}`,
      url: postState.url ?? tabSnap.url,
      title: postState.title ?? tabSnap.title,
      effects: session.effects.snapshot(),
    });
  }

  // `type`：先聚焦目标并将光标置于末尾，再经 CDP `Input.insertText` 注入真实文本。
  const prep = await session.evaluate(
    `(function(args) {
      ${INSTALL_PRINT_GUARD_SNIPPET}
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      var target = resolveTarget(args.ref, args.selector);
      if (target && target.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
      }
      if (!target) {
        return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
      }
      if (isElementDisabled(target)) {
        return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Target element is disabled' };
      }
      var isEditable = target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement || Boolean(target.isContentEditable);
      if (!isEditable) {
        return { ok: false, error_code: 'ELEMENT_NOT_EDITABLE', error_message: 'Target element is not an input, textarea, or contenteditable element' };
      }
      if (typeof target.scrollIntoView === 'function') {
        target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
      }
      if (typeof target.focus === 'function') target.focus();
      if ((target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) && typeof target.setSelectionRange === 'function') {
        try {
          var end = target.value.length;
          target.setSelectionRange(end, end);
        } catch (_) {}
      }
      var rect = target.getBoundingClientRect();
      return {
        ok: true,
        cursor: {
          x: Math.round(rect.left + rect.width / 2),
          y: Math.round(rect.top + rect.height / 2),
          label: labelFor(target, args.ref || args.selector)
        },
        printCountBefore: printCountBefore
      };
    })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
    { userGesture: true },
  );

  if (prep.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'TYPE_FAILED',
      prep.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const focused = prep.value as
    | {
        ok: boolean;
        error_code?: string;
        error_message?: string;
        cursor?: { x: number; y: number; label: string };
        printCountBefore?: number;
      }
    | undefined;
  if (!focused?.ok) {
    return buildErrorOutput(
      tabSnap,
      focused?.error_code ?? 'ELEMENT_NOT_FOUND',
      focused?.error_message ?? 'Target element not found for type',
      session.effects.snapshot(),
    );
  }
  if (focused.cursor) {
    deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
      browser_tab_id: browserTabId,
      x: focused.cursor.x,
      y: focused.cursor.y,
      action: 'type',
      label: focused.cursor.label,
    });
  }

  if (textValue.length > 0) {
    const raced = await raceWithDialog(
      session,
      session.send('Input.insertText', { text: textValue }),
    );
    if (raced.dialogOpened) {
      return buildDialogShortCircuitOutput(
        tabSnap,
        raced.summary,
        session.effects.snapshot(),
      );
    }
  }
  const postState = await readPostActionPageState(
    session,
    focused.printCountBefore ?? 0,
  );
  return buildSuccessOutput(tabSnap, {
    output: `Typed ${focused.cursor?.label ?? ref ?? selector ?? 'element'} (${String(textValue.length)} chars)`,
    url: postState.url ?? tabSnap.url,
    title: postState.title ?? tabSnap.title,
    effects: session.effects.snapshot(),
  });
}

async function runCdpDialogAction(
  deps: HostBridgeBrowserExecDeps,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  webContents: ElectronWebContents,
  params: Record<string, unknown>,
  timeoutMs: number,
  botId: string | undefined,
  botName: string | undefined,
): Promise<HostBridgeDriverOutput> {
  const rawAction = (
    asOptionalTrimmedString(params.value) ??
    asOptionalTrimmedString(params.key) ??
    ''
  ).toLowerCase();
  if (rawAction !== 'accept' && rawAction !== 'dismiss') {
    return buildErrorOutput(
      tabSnap,
      'INVALID_PARAMS',
      'Action "dialog" requires value "accept" or "dismiss"',
    );
  }
  const extra = asRecord(params.extra_args);
  const promptText =
    typeof extra?.prompt_text === 'string' ? extra.prompt_text : undefined;

  // 注意：模态弹窗打开期间页面主线程处于挂起状态，绝不执行 `Runtime.evaluate` 或启用阻塞域，
  // 直接经 `ElectronDebuggerLease` 发送 `Page.handleJavaScriptDialog`。
  const { result, effects } = await withCdpSession(
    {
      windowManager: deps.windowManager,
      browserTabId,
      tabSnap,
      webContents,
      timeoutMs,
      botId,
      botName,
      enableDomains: false,
      applyOffscreenMetrics: false,
    },
    async (session) => {
      const cdpParams: Record<string, unknown> = {
        accept: rawAction === 'accept',
        ...(rawAction === 'accept' && promptText !== undefined
          ? { promptText }
          : {}),
      };
      try {
        await session.send('Page.handleJavaScriptDialog', cdpParams);
        releaseTabDialogHold(deps.windowManager, browserTabId);
        return { ok: true as const };
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        if (/no dialog is showing|no active dialog|not showing/i.test(msg)) {
          releaseTabDialogHold(deps.windowManager, browserTabId);
          return {
            ok: false as const,
            error_code: 'NO_ACTIVE_DIALOG',
            error_message: msg,
          };
        }
        return {
          ok: false as const,
          error_code: 'DIALOG_FAILED',
          error_message: msg,
        };
      }
    },
  );

  if (!result.ok) {
    return buildErrorOutput(
      tabSnap,
      result.error_code,
      result.error_message,
      effects,
    );
  }
  const latestSnap = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
  return buildSuccessOutput(latestSnap, {
    output: rawAction === 'accept' ? 'Accepted dialog' : 'Dismissed dialog',
    effects,
  });
}

async function runCdpUploadAction(
  deps: HostBridgeBrowserExecDeps,
  session: CdpSessionContext,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  ref: string | undefined,
  selector: string | undefined,
  value: string | undefined,
): Promise<HostBridgeDriverOutput> {
  if (!ref && !selector) {
    return buildErrorOutput(
      tabSnap,
      'ELEMENT_NOT_FOUND',
      'Action "upload" requires a target ref or selector',
      session.effects.snapshot(),
    );
  }

  let rawPaths: string[];
  try {
    rawPaths = parseUploadFilePaths(value);
  } catch (err) {
    return buildErrorOutput(
      tabSnap,
      'INVALID_PARAMS',
      err instanceof Error ? err.message : String(err),
      session.effects.snapshot(),
    );
  }

  if (rawPaths.length === 0) {
    session.effects.addSignal('file_chooser_opened', true);
    session.effects.addSignal('handoff_category', 'file_picker');
    return buildErrorOutput(
      tabSnap,
      'FILE_CHOOSER_HANDOFF_REQUIRED',
      'browser_file_chooser_opened: Upload requires local file path(s) or manual selection in the file picker',
      session.effects.snapshot(),
    );
  }

  // 安全边界：全部待上传路径在触达任何 CDP 文件注入命令前必须通过 `WindowManager.validateUploadFilePath`
  // 的 `realpathSync.native` 校验与敏感路径黑名单拦截（.ssh / .aws / Keychain / ello.db* / api.token / connector.key / run/ 等）。
  const resolvedPaths: string[] = [];
  for (const candidate of rawPaths) {
    try {
      resolvedPaths.push(deps.windowManager.validateUploadFilePath(candidate));
    } catch (err) {
      return buildErrorOutput(
        tabSnap,
        'PATH_ACCESS_DENIED',
        err instanceof Error ? err.message : String(err),
        session.effects.snapshot(),
      );
    }
  }

  await session.enableDomDomain();

  const probe = await session.evaluate(
    `(function(args) {
      ${RESOLVE_TARGET_HELPER_SNIPPET}
      var target = resolveTarget(args.ref, args.selector);
      if (target && target.__selectorError) {
        return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
      }
      if (!target) {
        return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
      }
      if (isElementDisabled(target)) {
        return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Target upload element is disabled' };
      }
      var isFileInput = target instanceof HTMLInputElement && String(target.type || '').toLowerCase() === 'file';
      if (isFileInput) {
        return {
          ok: true,
          kind: 'file_input',
          multiple: Boolean(target.multiple),
          label: labelFor(target, args.ref || args.selector)
        };
      }
      if (typeof target.scrollIntoView === 'function') {
        target.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
      }
      if (!isElementVisible(target)) {
        return { ok: false, error_code: 'ELEMENT_NOT_VISIBLE', error_message: 'Upload trigger element is not visible' };
      }
      var rect = target.getBoundingClientRect();
      return {
        ok: true,
        kind: 'trigger',
        x: Math.round(rect.left + rect.width / 2),
        y: Math.round(rect.top + rect.height / 2),
        label: labelFor(target, args.ref || args.selector)
      };
    })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
  );

  if (probe.exceptionMessage) {
    return buildErrorOutput(
      tabSnap,
      'UPLOAD_FAILED',
      probe.exceptionMessage,
      session.effects.snapshot(),
    );
  }
  const info = probe.value as
    | {
        ok: boolean;
        error_code?: string;
        error_message?: string;
        kind?: 'file_input' | 'trigger';
        multiple?: boolean;
        x?: number;
        y?: number;
        label?: string;
      }
    | undefined;
  if (!info?.ok || !info.kind) {
    return buildErrorOutput(
      tabSnap,
      info?.error_code ?? 'ELEMENT_NOT_FOUND',
      info?.error_message ?? 'Upload target not found',
      session.effects.snapshot(),
    );
  }

  // 路径 A：直接命中 `<input type="file">`，经 `DOM.describeNode` + `DOM.setFileInputFiles` 注入真实文件。
  if (info.kind === 'file_input') {
    if (resolvedPaths.length > 1 && !info.multiple) {
      return buildErrorOutput(
        tabSnap,
        'INVALID_PARAMS',
        'Single-file <input type="file"> does not accept multiple files',
        session.effects.snapshot(),
      );
    }

    const remote = await session.evaluateForObject(
      `(function(args) {
        ${RESOLVE_TARGET_HELPER_SNIPPET}
        var target = resolveTarget(args.ref, args.selector);
        return target && !target.__selectorError ? target : null;
      })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
    );
    if (remote.exceptionMessage || !remote.objectId) {
      return buildErrorOutput(
        tabSnap,
        'ELEMENT_NOT_FOUND',
        remote.exceptionMessage ??
          'Failed to bind <input type="file"> RemoteObject',
        session.effects.snapshot(),
      );
    }

    try {
      const described = (await session.send('DOM.describeNode', {
        objectId: remote.objectId,
      })) as { node?: { backendNodeId?: unknown } } | null;
      const backendNodeId = described?.node?.backendNodeId;
      if (typeof backendNodeId !== 'number' || backendNodeId <= 0) {
        return buildErrorOutput(
          tabSnap,
          'UPLOAD_FAILED',
          'CDP DOM.describeNode did not return a valid backendNodeId',
          session.effects.snapshot(),
        );
      }
      await session.send('DOM.setFileInputFiles', {
        files: resolvedPaths,
        backendNodeId,
      });
    } finally {
      await session
        .send('Runtime.releaseObject', { objectId: remote.objectId })
        .catch(() => undefined);
    }

    return buildSuccessOutput(tabSnap, {
      output: `Uploaded ${String(resolvedPaths.length)} file(s) to ${info.label || ref || selector || 'file input'}`,
      effects: session.effects.snapshot(),
    });
  }

  // 路径 B：自定义上传触发按钮，拦截 `Page.fileChooserOpened` 并向触发关联的 `backendNodeId` 注入文件。
  let interceptEnabled = false;
  let unsubChooser: (() => void) | null = null;
  try {
    await session.send('Page.setInterceptFileChooserDialog', { enabled: true });
    interceptEnabled = true;

    let resolveChooser!: (params: Record<string, unknown>) => void;
    const chooserPromise = new Promise<Record<string, unknown>>((resolve) => {
      resolveChooser = resolve;
    });
    unsubChooser = session.onEvent((method, eventParams) => {
      if (method === 'Page.fileChooserOpened') {
        resolveChooser(eventParams);
      }
    });

    const clickX = info.x ?? 0;
    const clickY = info.y ?? 0;
    deps.windowManager.sendToRenderer(DESKTOP_IPC_CHANNELS.eventAgentCursor, {
      browser_tab_id: browserTabId,
      x: clickX,
      y: clickY,
      action: 'upload',
      label: info.label || ref || selector || 'upload',
    });

    await session.send('Input.dispatchMouseEvent', {
      type: 'mouseMoved',
      x: clickX,
      y: clickY,
      button: 'none',
      buttons: 0,
      pointerType: 'mouse',
    });
    await session.send('Input.dispatchMouseEvent', {
      type: 'mousePressed',
      x: clickX,
      y: clickY,
      button: 'left',
      buttons: 1,
      clickCount: 1,
      pointerType: 'mouse',
    });
    await session.send('Input.dispatchMouseEvent', {
      type: 'mouseReleased',
      x: clickX,
      y: clickY,
      button: 'left',
      buttons: 0,
      clickCount: 1,
      pointerType: 'mouse',
    });

    const chooserEvent = await runWithDeadline(
      chooserPromise,
      Math.min(session.remainingMs(), 5_000),
      'FILE_CHOOSER_NOT_OPENED',
      'Clicking upload trigger did not open a file chooser dialog',
    );
    const backendNodeId = chooserEvent.backendNodeId;
    const mode =
      typeof chooserEvent.mode === 'string'
        ? chooserEvent.mode
        : 'selectSingle';
    if (mode === 'selectSingle' && resolvedPaths.length > 1) {
      return buildErrorOutput(
        tabSnap,
        'INVALID_PARAMS',
        'File chooser only accepts a single file',
        session.effects.snapshot(),
      );
    }
    if (typeof backendNodeId !== 'number' || backendNodeId <= 0) {
      session.effects.addSignal('file_chooser_opened', true);
      session.effects.addSignal('handoff_category', 'file_picker');
      return buildErrorOutput(
        tabSnap,
        'FILE_CHOOSER_HANDOFF_REQUIRED',
        'browser_file_chooser_opened: File chooser opened without a bindable DOM node',
        session.effects.snapshot(),
      );
    }
    await session.send('DOM.setFileInputFiles', {
      files: resolvedPaths,
      backendNodeId,
    });
    return buildSuccessOutput(tabSnap, {
      output: `Uploaded ${String(resolvedPaths.length)} file(s) via file chooser`,
      effects: session.effects.snapshot(),
    });
  } catch (err) {
    if (err instanceof CdpActionError) {
      return buildErrorOutput(
        tabSnap,
        err.code,
        err.message,
        session.effects.snapshot(),
      );
    }
    return buildErrorOutput(
      tabSnap,
      'UPLOAD_FAILED',
      err instanceof Error ? err.message : String(err),
      session.effects.snapshot(),
    );
  } finally {
    unsubChooser?.();
    if (interceptEnabled) {
      await session
        .send('Page.setInterceptFileChooserDialog', { enabled: false })
        .catch(() => undefined);
    }
  }
}

async function runCdpWaitAction(
  deps: HostBridgeBrowserExecDeps,
  session: CdpSessionContext,
  browserTabId: string,
  tabSnap: BrowserTabSnapshot,
  params: Record<string, unknown>,
  ref: string | undefined,
  selector: string | undefined,
  value: string | undefined,
): Promise<HostBridgeDriverOutput> {
  const extra = asRecord(params.extra_args);
  const extraMs =
    typeof extra?.ms === 'number' && Number.isFinite(extra.ms) && extra.ms > 0
      ? Math.floor(extra.ms)
      : Number.NaN;
  const numericVal = value ? Number.parseInt(value, 10) : Number.NaN;

  if (!selector && !ref) {
    const requestedMs = Number.isFinite(extraMs)
      ? extraMs
      : Number.isFinite(numericVal) && numericVal > 0
        ? numericVal
        : 0;
    if (requestedMs > 0) {
      const clamped = Math.min(
        requestedMs,
        MAX_WAIT_SLEEP_MS,
        session.remainingMs(),
      );
      await new Promise<void>((resolve) => setTimeout(resolve, clamped));
      const latest = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
      return buildSuccessOutput(latest, {
        output: `Waited ${String(clamped)}ms`,
        effects: session.effects.snapshot(),
      });
    }
    return buildSuccessOutput(tabSnap, {
      output: 'Wait completed',
      effects: session.effects.snapshot(),
    });
  }

  const waitLimit = Math.min(
    typeof params.timeout_ms === 'number' && params.timeout_ms > 0
      ? session.remainingMs()
      : DEFAULT_ELEMENT_WAIT_TIMEOUT_MS,
    session.remainingMs(),
  );
  const deadline = Date.now() + waitLimit;
  while (Date.now() < deadline) {
    const probe = await session.evaluate(
      `(function(args){
        ${RESOLVE_TARGET_HELPER_SNIPPET}
        var target = resolveTarget(args.ref, args.selector);
        if (target && target.__selectorError) return { ready: false, invalid: target.__selectorError };
        return { ready: Boolean(target) };
      })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
    );
    const probeVal = probe.value as
      { ready: boolean; invalid?: string } | undefined;
    if (probeVal?.invalid) {
      return buildErrorOutput(
        tabSnap,
        'INVALID_SELECTOR',
        probeVal.invalid,
        session.effects.snapshot(),
      );
    }
    if (probeVal?.ready) {
      const latest = deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
      return buildSuccessOutput(latest, {
        output: `Element ready: ${ref ?? selector ?? ''}`,
        effects: session.effects.snapshot(),
      });
    }
    const sleepMs = Math.min(
      DEFAULT_WAIT_POLL_MS,
      Math.max(0, deadline - Date.now()),
    );
    if (sleepMs > 0) {
      await new Promise<void>((resolve) => setTimeout(resolve, sleepMs));
    }
  }
  return buildErrorOutput(
    tabSnap,
    'WAIT_TIMEOUT',
    `Timed out waiting for ${ref ?? selector ?? 'target'}`,
    session.effects.snapshot(),
  );
}

/**
 * 执行服务端通过 HostBridge 下发的 `browser.action` RPC。
 * 全部桌面受管动作均基于 `ElectronDebuggerLease`（CDP）执行，严格保证单标签串行、
 * 离屏非零视口度量、DevTools detach 恢复、精确超时控制、副作用真实采集与零僵尸监听。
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

  if (action === 'snapshot') {
    return await executeHostBridgeBrowserSnapshot(deps, params, browserTabId);
  }

  return await serializeTabAction(
    deps.windowManager,
    browserTabId,
    async () => {
      const profileId = asOptionalTrimmedString(params.profile_id) ?? 'default';
      const targetUrl = asOptionalTrimmedString(params.url);
      const selector = asOptionalTrimmedString(params.selector);
      const ref = asOptionalTrimmedString(params.ref);
      const key = asOptionalTrimmedString(params.key);
      const value = typeof params.value === 'string' ? params.value : undefined;
      const initiatedByBotId = asOptionalTrimmedString(
        params.initiated_by_bot_id,
      );
      const initiatedByBotName = stripLeadingAt(
        asOptionalTrimmedString(params.initiated_by_bot_name),
      );
      const explicitTimeoutMs =
        typeof params.timeout_ms === 'number' &&
        Number.isFinite(params.timeout_ms) &&
        params.timeout_ms > 0
          ? Math.min(Math.floor(params.timeout_ms), MAX_ACTION_TIMEOUT_MS)
          : undefined;
      const actionTimeoutMs = explicitTimeoutMs ?? DEFAULT_ACTION_TIMEOUT_MS;

      if (action === 'goto') {
        if (!targetUrl) {
          throw new JsonRpcMethodError(
            JSONRPC_INVALID_PARAMS,
            'Action "goto" requires a non-empty "url" parameter',
          );
        }
        const gotoEffects = new ActionEffectsCollector({
          windowManager: deps.windowManager,
          browserTabId,
          botId: initiatedByBotId,
          botName: initiatedByBotName,
        });
        try {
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
          const eff = gotoEffects.snapshot();
          if (tabSnap.load_error) {
            return buildErrorOutput(
              tabSnap,
              tabSnap.load_error.code,
              tabSnap.load_error.message,
              eff,
            );
          }
          return buildSuccessOutput(tabSnap, {
            output: `Navigated to ${tabSnap.url || targetUrl}`,
            navigated: true,
            effects: eff,
          });
        } finally {
          gotoEffects.dispose();
        }
      }

      const { snapshot: tabSnap, webContents } = await ensureManagedBrowserTab(
        deps,
        browserTabId,
        profileId,
        targetUrl,
      );

      // 整页截图沿用 WindowManager 就绪等待与快速 CDP 路径；带 selector/ref 时走受控 CDP clip 区域截图。
      if (action === 'screenshot' && !selector && !ref) {
        const shotResult = await captureBoundedScreenshotForBridge(
          deps.windowManager,
          browserTabId,
          explicitTimeoutMs,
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

      if (action === 'dialog') {
        try {
          return await runCdpDialogAction(
            deps,
            browserTabId,
            tabSnap,
            webContents,
            params,
            actionTimeoutMs,
            initiatedByBotId,
            initiatedByBotName,
          );
        } catch (err) {
          if (err instanceof CdpActionError) {
            return buildErrorOutput(tabSnap, err.code, err.message);
          }
          return buildErrorOutput(
            tabSnap,
            'DIALOG_FAILED',
            err instanceof Error ? err.message : String(err),
          );
        }
      }

      deps.windowManager.recordTabAgentAction(browserTabId, {
        action,
        selector: selector ?? ref,
        botId: initiatedByBotId,
        botName: initiatedByBotName,
      });

      try {
        const { result } = await withCdpSession(
          {
            windowManager: deps.windowManager,
            browserTabId,
            tabSnap,
            webContents,
            timeoutMs: actionTimeoutMs,
            botId: initiatedByBotId,
            botName: initiatedByBotName,
          },
          async (session): Promise<HostBridgeDriverOutput> => {
            if (action === 'screenshot') {
              return await runCdpRegionScreenshot(
                session,
                tabSnap,
                ref,
                selector,
              );
            }

            if (action === 'scroll') {
              return await runCdpScrollAction(
                session,
                tabSnap,
                params,
                ref,
                selector,
              );
            }

            if (action === 'hover') {
              return await runCdpHoverAction(
                deps,
                session,
                browserTabId,
                tabSnap,
                ref,
                selector,
              );
            }

            if (action === 'click') {
              return await runCdpClickAction(
                deps,
                session,
                browserTabId,
                tabSnap,
                ref,
                selector,
              );
            }

            if (action === 'press') {
              return await runCdpPressAction(
                deps,
                session,
                browserTabId,
                tabSnap,
                ref,
                selector,
                key ?? value,
              );
            }

            if (action === 'select') {
              return await runCdpSelectAction(
                deps,
                session,
                browserTabId,
                tabSnap,
                ref,
                selector,
                value,
              );
            }

            if (action === 'fill' || action === 'type') {
              return await runCdpFillOrTypeAction(
                deps,
                session,
                browserTabId,
                tabSnap,
                action,
                ref,
                selector,
                value,
              );
            }

            if (action === 'upload') {
              return await runCdpUploadAction(
                deps,
                session,
                browserTabId,
                tabSnap,
                ref,
                selector,
                value,
              );
            }

            if (action === 'wait') {
              return await runCdpWaitAction(
                deps,
                session,
                browserTabId,
                tabSnap,
                params,
                ref,
                selector,
                value,
              );
            }

            if (action === 'read') {
              const readRes = await session.evaluate(
                `(function(args) {
                ${RESOLVE_TARGET_HELPER_SNIPPET}
                var target = null;
                if (args.ref || args.selector) {
                  target = resolveTarget(args.ref, args.selector);
                  if (target && target.__selectorError) {
                    return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__selectorError };
                  }
                  if (!target) {
                    return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
                  }
                }
                var source = target || document.body || document.documentElement;
                var rawText = source ? String(source.innerText || source.textContent || '') : '';
                return {
                  ok: true,
                  output: rawText.slice(0, ${String(MAX_READ_CHARS)}),
                  url: window.location.href || '',
                  title: document.title || ''
                };
              })(${JSON.stringify({ ref: ref ?? '', selector: selector ?? '' })})`,
              );
              if (readRes.exceptionMessage) {
                return buildErrorOutput(
                  tabSnap,
                  'READ_FAILED',
                  readRes.exceptionMessage,
                  session.effects.snapshot(),
                );
              }
              const data = readRes.value as
                | {
                    ok: boolean;
                    output?: string;
                    error_code?: string;
                    error_message?: string;
                    url?: string;
                    title?: string;
                  }
                | undefined;
              if (!data?.ok) {
                return buildErrorOutput(
                  tabSnap,
                  data?.error_code ?? 'READ_FAILED',
                  data?.error_message ?? 'Read action failed',
                  session.effects.snapshot(),
                );
              }
              return buildSuccessOutput(tabSnap, {
                output: data.output ?? '',
                url:
                  data.url && data.url !== 'about:blank'
                    ? data.url
                    : tabSnap.url,
                title: data.title || tabSnap.title,
                effects: session.effects.snapshot(),
              });
            }

            if (action === 'eval') {
              if (!value) {
                return buildErrorOutput(
                  tabSnap,
                  'INVALID_PARAMS',
                  'Action "eval" requires a non-empty "value" expression',
                  session.effects.snapshot(),
                );
              }
              const printInit = await session.evaluate(
                `(function(){ ${INSTALL_PRINT_GUARD_SNIPPET} return printCountBefore; })()`,
              );
              const printCountBefore =
                typeof printInit.value === 'number' ? printInit.value : 0;

              const evalPromise = session.evaluate(value, {
                awaitPromise: true,
                userGesture: true,
              });
              const raced = await raceWithDialog(session, evalPromise);
              if (raced.dialogOpened) {
                return buildDialogShortCircuitOutput(
                  tabSnap,
                  raced.summary,
                  session.effects.snapshot(),
                );
              }
              if (raced.value.exceptionMessage) {
                await readPostActionPageState(session, printCountBefore);
                return buildErrorOutput(
                  tabSnap,
                  'EVAL_EXCEPTION',
                  raced.value.exceptionMessage,
                  session.effects.snapshot(),
                );
              }
              const evaluated = raced.value.value;
              const rendered =
                typeof evaluated === 'string'
                  ? evaluated
                  : evaluated === undefined
                    ? 'undefined'
                    : JSON.stringify(evaluated);
              const postState = await readPostActionPageState(
                session,
                printCountBefore,
              );
              const latest =
                deps.windowManager.getTabSnapshot(browserTabId) ?? tabSnap;
              return buildSuccessOutput(latest, {
                output: rendered.slice(0, MAX_READ_CHARS),
                url: postState.url ?? latest.url,
                title: postState.title ?? latest.title,
                effects: session.effects.snapshot(),
              });
            }

            return buildErrorOutput(
              tabSnap,
              'UNSUPPORTED_ACTION',
              `Unsupported browser action: ${action}`,
              session.effects.snapshot(),
            );
          },
        );
        return result;
      } catch (err) {
        if (err instanceof CdpActionError) {
          return buildErrorOutput(tabSnap, err.code, err.message);
        }
        return buildErrorOutput(
          tabSnap,
          'ACTION_FAILED',
          err instanceof Error ? err.message : String(err),
        );
      }
    },
  );
}
