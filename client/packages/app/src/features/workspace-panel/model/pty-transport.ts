export type PtyConnectionMode = 'connecting' | 'ws' | 'mock' | 'error';

/** 终端渲染器写入背压高水位线（字节）：在途未确认写入达到该阈值后暂停直写，转入有界队列缓冲。 */
export const PTY_WRITE_HIGH_WATER_BYTES = 128 * 1024;

/** 终端渲染器写入背压低水位线（字节）：`xterm.write` 回调扣减至该阈值以下后恢复排空缓冲队列。 */
export const PTY_WRITE_LOW_WATER_BYTES = 32 * 1024;

/** 终端写入背压溢出队列硬上限（字节）：大日志持续洪峰时丢弃最旧未渲染数据，防止主线程堆内存无限增长。 */
export const PTY_WRITE_MAX_BUFFERED_BYTES = 2 * 1024 * 1024;

/** 背压解除恢复排空时的单次合并写入切片上限（字节）。 */
export const PTY_WRITE_DRAIN_SLICE_BYTES = 32 * 1024;

/** 无障碍 `[role="log"]` 文本镜像有界滚动窗口上限（字符数），防止大日志输出无限累积 DOM 文本。 */
export const PTY_LOG_MIRROR_MAX_CHARS = 16 * 1024;

/** 无障碍 `[role="log"]` 文本镜像节流刷盘间隔（毫秒），在保证屏幕阅读器/E2E 实时可读的同时避免每帧重排 DOM。 */
export const PTY_LOG_MIRROR_THROTTLE_MS = 64;

// 匹配常见终端转义序列：OSC（标题/工作目录/shell 集成）、CSI（颜色/光标/清行）及双字节 ESC 控制序列。
const ANSI_ESCAPE_RE =
  // eslint-disable-next-line no-control-regex
  /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b\[[0-?]*[ -/]*[@-~]|\x1b[()#][0-9A-Za-z]|\x1b[@-Z\\-_]/g;

// 剥离除 \n、\t 外的不可见 C0/DEL 控制字符（避免把退格/响铃等控制字节塞进无障碍日志文本）。
// eslint-disable-next-line no-control-regex
const NON_PRINTABLE_CTRL_RE = /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/g;

/**
 * 剥离 PTY 输出中的 ANSI/VT 转义与不可见控制字符，生成可供屏幕阅读器与 `[role="log"]` 镜像直接呈现的纯文本。
 */
export function stripAnsiForLogMirror(raw: string): string {
  if (!raw) return '';
  return raw
    .replace(ANSI_ESCAPE_RE, '')
    .replace(/\r\n/g, '\n')
    .replace(/\r/g, '\n')
    .replace(NON_PRINTABLE_CTRL_RE, '');
}

export interface TerminalLogMirrorOptions {
  /** 保留的纯文本最大字符窗口，超出时自动裁剪最旧前缀。 */
  maxChars?: number;
  /** 连续输出期间的最小 DOM 刷盘间隔（毫秒）。 */
  throttleMs?: number;
  /** 将最新纯文本命令式写入 `[role="log"]` 镜像 DOM 节点的回调（严禁触发 React setState）。 */
  onFlush: (text: string) => void;
}

export interface TerminalLogMirror {
  /** 追加原始终端输出分片（自动剥离 ANSI、维护有界窗口并节流触发命令式刷盘）。 */
  append: (rawChunk: string) => void;
  /** 读取当前窗口内的最新纯文本（用于宿主节点首次挂载或切回附着时立即同步）。 */
  getText: () => string;
  /** 立即冲刷尚未写入 DOM 的脏文本（若存在）。 */
  flushNow: () => void;
  /** 清空文本窗口、取消在途定时器并立即通知清空。 */
  clear: () => void;
  /** 取消在途调度句柄（不清空文本内容，便于常驻池 detach 后切回继续恢复）。 */
  cancelPending: () => void;
}

/**
 * 面向 xterm/WebGL 挂载态的零 React 重渲染 `[role="log"]` 纯文本镜像控制器：
 * - 在 JS 侧维护 O(1) 有界纯文本滚动窗口（默认 16 KiB），剥离 ANSI 转义序列；
 * - 首个分片在下一帧 `requestAnimationFrame` 内即时落 DOM，持续洪峰期按 `throttleMs` 合并刷盘，
 *   直接命令式更新目标节点 `textContent`，实现 **0 次 React `setLogs` 重渲染** 且保持无障碍/E2E 实时可读。
 */
export function createTerminalLogMirror(
  options: TerminalLogMirrorOptions,
): TerminalLogMirror {
  const maxChars = Math.max(256, options.maxChars ?? PTY_LOG_MIRROR_MAX_CHARS);
  const throttleMs = Math.max(
    0,
    options.throttleMs ?? PTY_LOG_MIRROR_THROTTLE_MS,
  );

  let buffer = '';
  let dirty = false;
  let lastFlushedAt = -Infinity;
  let rafId: number | null = null;
  let timerId: ReturnType<typeof setTimeout> | null = null;

  const cancelPending = () => {
    if (rafId !== null) {
      const id = rafId;
      rafId = null;
      if (typeof globalThis.cancelAnimationFrame === 'function') {
        globalThis.cancelAnimationFrame(id);
      }
    }
    if (timerId !== null) {
      clearTimeout(timerId);
      timerId = null;
    }
  };

  const commitFlush = () => {
    cancelPending();
    if (!dirty) return;
    dirty = false;
    lastFlushedAt = Date.now();
    options.onFlush(buffer);
  };

  const scheduleFlush = () => {
    if (rafId !== null || timerId !== null) return;
    const elapsed = Date.now() - lastFlushedAt;
    if (elapsed >= throttleMs) {
      if (typeof globalThis.requestAnimationFrame === 'function') {
        rafId = globalThis.requestAnimationFrame(() => {
          rafId = null;
          commitFlush();
        });
      } else {
        timerId = setTimeout(() => {
          timerId = null;
          commitFlush();
        }, 0);
      }
      return;
    }
    const waitMs = Math.max(1, throttleMs - elapsed);
    timerId = setTimeout(() => {
      timerId = null;
      if (typeof globalThis.requestAnimationFrame === 'function') {
        rafId = globalThis.requestAnimationFrame(() => {
          rafId = null;
          commitFlush();
        });
      } else {
        commitFlush();
      }
    }, waitMs);
  };

  return {
    append: (rawChunk) => {
      const clean = stripAnsiForLogMirror(rawChunk);
      if (!clean) return;
      if (clean.length >= maxChars) {
        buffer = clean.slice(clean.length - maxChars);
      } else {
        const combined = buffer + clean;
        buffer =
          combined.length > maxChars
            ? combined.slice(combined.length - maxChars)
            : combined;
      }
      dirty = true;
      scheduleFlush();
    },
    getText: () => buffer,
    flushNow: () => {
      commitFlush();
    },
    clear: () => {
      cancelPending();
      buffer = '';
      dirty = false;
      lastFlushedAt = -Infinity;
      options.onFlush('');
    },
    cancelPending,
  };
}

/** 无分配估算字符串的 UTF-8 字节长度（用于背压水位线记账）。 */
export function utf8ByteLength(text: string): number {
  let bytes = 0;
  for (let i = 0; i < text.length; i += 1) {
    const code = text.charCodeAt(i);
    if (code <= 0x7f) {
      bytes += 1;
    } else if (code <= 0x7ff) {
      bytes += 2;
    } else if (code >= 0xd800 && code <= 0xdbff) {
      // UTF-16 代理对对应 4 字节 UTF-8，跳过低位代理
      bytes += 4;
      i += 1;
    } else {
      bytes += 3;
    }
  }
  return bytes;
}

export interface TerminalWriteBackpressureOptions {
  /** 底层终端写入函数（须在渲染器消化完分片后触发 `callback`）。 */
  write: (chunk: string, callback?: () => void) => void;
  highWaterBytes?: number;
  lowWaterBytes?: number;
  maxBufferedBytes?: number;
  drainSliceBytes?: number;
  onPausedChange?: (paused: boolean) => void;
}

export interface TerminalWriteBackpressure {
  /** 向终端提交输出分片；在途字节数触及高水位时自动缓冲并受最大内存上限保护。 */
  write: (chunk: string, onCommitted?: () => void) => void;
  /** 重置队列与代次计数（清屏、切换渲染器或销毁终端时调用，忽略过期回调）。 */
  reset: () => void;
  readonly inFlightBytes: number;
  readonly queuedBytes: number;
  readonly paused: boolean;
  readonly droppedBytes: number;
}

/**
 * 创建带高/低水位线与有界溢出保护的终端写入背压控制器：
 * - 通过 `write(chunk, cb)` 的完成回调扣减在途字节数；
 * - 在途字节数 `>= highWaterBytes` 时暂停继续向 xterm 塞入同步解析队列；
 * - 扣减至 `<= lowWaterBytes` 时按 `drainSliceBytes` 合并排空缓冲队列，避免高吞吐输出拖死渲染线程或堆内存膨胀。
 */
export function createTerminalWriteBackpressure(
  options: TerminalWriteBackpressureOptions,
): TerminalWriteBackpressure {
  const highWaterBytes = Math.max(
    1,
    options.highWaterBytes ?? PTY_WRITE_HIGH_WATER_BYTES,
  );
  const lowWaterBytes = Math.min(
    highWaterBytes,
    Math.max(0, options.lowWaterBytes ?? PTY_WRITE_LOW_WATER_BYTES),
  );
  const maxBufferedBytes = Math.max(
    highWaterBytes,
    options.maxBufferedBytes ?? PTY_WRITE_MAX_BUFFERED_BYTES,
  );
  const drainSliceBytes = Math.max(
    1,
    options.drainSliceBytes ?? PTY_WRITE_DRAIN_SLICE_BYTES,
  );

  interface QueuedWrite {
    chunk: string;
    bytes: number;
    onCommitted?: () => void;
  }

  let generation = 0;
  let inFlightBytes = 0;
  let queuedBytes = 0;
  let droppedBytes = 0;
  let paused = false;
  let draining = false;
  const queue: QueuedWrite[] = [];

  const setPaused = (next: boolean) => {
    if (paused === next) return;
    paused = next;
    options.onPausedChange?.(next);
  };

  const dispatchNow = (
    chunk: string,
    bytes: number,
    onCommitted?: () => void,
  ) => {
    const token = generation;
    inFlightBytes += bytes;
    if (inFlightBytes >= highWaterBytes) {
      setPaused(true);
    }
    options.write(chunk, () => {
      if (token !== generation) return;
      inFlightBytes = Math.max(0, inFlightBytes - bytes);
      onCommitted?.();
      if (paused && inFlightBytes <= lowWaterBytes) {
        setPaused(false);
        drainQueue();
      } else if (
        !paused &&
        queue.length > 0 &&
        inFlightBytes < highWaterBytes
      ) {
        drainQueue();
      }
    });
  };

  const drainQueue = () => {
    if (draining) return;
    draining = true;
    try {
      while (!paused && queue.length > 0 && inFlightBytes < highWaterBytes) {
        const head = queue.shift();
        if (!head) break;
        queuedBytes = Math.max(0, queuedBytes - head.bytes);

        if (head.onCommitted) {
          dispatchNow(head.chunk, head.bytes, head.onCommitted);
          continue;
        }

        let mergedChunk = head.chunk;
        let mergedBytes = head.bytes;
        while (
          queue.length > 0 &&
          mergedBytes < drainSliceBytes &&
          inFlightBytes + mergedBytes < highWaterBytes
        ) {
          const next = queue[0];
          if (!next || next.onCommitted) break;
          if (mergedBytes + next.bytes > drainSliceBytes) break;
          queue.shift();
          queuedBytes = Math.max(0, queuedBytes - next.bytes);
          mergedChunk += next.chunk;
          mergedBytes += next.bytes;
        }
        dispatchNow(mergedChunk, mergedBytes);
      }
    } finally {
      draining = false;
    }
  };

  const enqueueChunk = (
    chunk: string,
    bytes: number,
    onCommitted?: () => void,
  ) => {
    queue.push({ chunk, bytes, onCommitted });
    queuedBytes += bytes;
    // 超出硬内存上限时从队头淘汰最旧积压块，确保单块超大输出也不会突破有界内存假设
    while (queuedBytes > maxBufferedBytes && queue.length > 1) {
      const evicted = queue.shift();
      if (!evicted) break;
      queuedBytes = Math.max(0, queuedBytes - evicted.bytes);
      droppedBytes += evicted.bytes;
    }
  };

  return {
    write: (chunk, onCommitted) => {
      if (!chunk) {
        onCommitted?.();
        return;
      }
      const bytes = utf8ByteLength(chunk);
      if (paused || queue.length > 0 || inFlightBytes >= highWaterBytes) {
        setPaused(true);
        enqueueChunk(chunk, bytes, onCommitted);
        return;
      }
      dispatchNow(chunk, bytes, onCommitted);
    },
    reset: () => {
      generation += 1;
      inFlightBytes = 0;
      queuedBytes = 0;
      queue.length = 0;
      setPaused(false);
    },
    get inFlightBytes() {
      return inFlightBytes;
    },
    get queuedBytes() {
      return queuedBytes;
    },
    get paused() {
      return paused;
    },
    get droppedBytes() {
      return droppedBytes;
    },
  };
}

export interface PtyLogEntry {
  id: string;
  kind: 'cmd' | 'out' | 'ok' | 'err';
  text: string;
}

export interface PtyExitInfo {
  code: number | null;
  reason: 'exit' | 'disconnect' | 'not_found';
  /** 可选的连接失败或断连错误说明（供断线错误态展示）。 */
  message?: string;
}

/**
 * 仅供 Storybook 与组件单测注入的离线假终端会话选项（与 `@/testing/mock-zsh` 结构兼容）。
 * 生产代码严禁导入 `src/testing/**`，确保假终端实现绝不进入生产路径。
 */
export interface OfflineMockShellOptions {
  cwd: string;
  branch: string;
  onOutput: (chunk: string) => void;
  onLog?: (entry: { kind: PtyLogEntry['kind']; text: string }) => void;
  onClear?: () => void;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  onExit?: (code: number) => void;
}

/** 离线假终端会话契约（仅测试/Storybook 显式注入）。 */
export interface OfflineMockShellSession {
  writePrompt: (leadingNewline?: boolean) => void;
  feed: (data: string) => void;
  runCommand: (command: string) => void;
  interrupt: () => void;
  clear: () => void;
  dispose: () => void;
}

export type OfflineMockShellFactory = (
  options: OfflineMockShellOptions,
) => OfflineMockShellSession;

let registeredOfflineMockFactory: OfflineMockShellFactory | null = null;

/**
 * 注册仅供 Storybook 与组件单测使用的离线假终端工厂。
 * 生产构建永不注册；且仅当调用方同时显式传入 `offlineMock: true` 时才会生效。
 */
export function registerOfflineMockShellFactory(
  factory: OfflineMockShellFactory | null,
): void {
  registeredOfflineMockFactory = factory;
}

export interface PtyTransportOptions {
  cwd: string;
  branch: string;
  /** 真实 PTY WebSocket 端点（`ws(s)://.../v1/terminals/{tid}/ws?ticket=...`）。 */
  wsUrl?: string | null;
  /**
   * 仅当显式传入 `true` 时启用离线假终端（仅供 Storybook 与组件单测）。
   * 生产路径默认 `false`：缺少 WS 地址、握手失败或断连一律进入 `error` 态，绝不隐式启动假终端。
   */
  offlineMock?: boolean;
  /** 可选直接注入离线假终端工厂（仅供单测使用；未传时读取 `registerOfflineMockShellFactory` 注册项）。 */
  createOfflineMockSession?: OfflineMockShellFactory;
  onOutput: (chunk: string) => void;
  onLog: (entry: PtyLogEntry) => void;
  /** 可选判定当前是否需要生成 DOM 降级日志条目（xterm/WebGL 画布已挂载时返回 `false` 跳过无用对象分配）。 */
  shouldEmitLog?: () => boolean;
  onClear: () => void;
  onModeChange: (mode: PtyConnectionMode) => void;
  onActiveProcessChange: (active: boolean, processLabel?: string) => void;
  onExit?: (info: PtyExitInfo) => void;
}

export interface PtyTransport {
  sendInput: (data: string) => void;
  sendCommand: (command: string) => Promise<void>;
  resize: (cols: number, rows: number) => void;
  interrupt: () => void;
  clear: () => void;
  dispose: () => void;
}

let logSeq = 1;
function nextLogId(): string {
  logSeq += 1;
  return `pty-log-${String(logSeq)}`;
}

interface PtyControlFrame {
  type?: string;
  code?: number | string | null;
  message?: string;
  data?: string;
  active?: boolean;
  label?: string;
}

function parseControlFrame(raw: string): PtyControlFrame | null {
  if (!raw.startsWith('{')) return null;
  try {
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed === 'object' && parsed !== null) {
      return parsed;
    }
    return null;
  } catch {
    return null;
  }
}

/**
 * 创建真实 PTY WebSocket 传输（对齐 `WS /v1/terminals/{tid}/ws`：二进制 UTF-8 输出帧 + JSON 控制帧）。
 *
 * 生产模式（`offlineMock !== true`）下绝不隐式回退至 mock zsh：
 * 缺失 `wsUrl`、WS 握手失败、运行时异常或远端断开均进入 `error` 状态并上报断连事件，由上层展示断线提示与「重新连接」动作。
 * 仅当调用方显式传入 `offlineMock: true`（Storybook 与组件单测）时，才使用注册/注入的假终端工厂。
 */
export function createPtyTransport(options: PtyTransportOptions): PtyTransport {
  type PendingTransportOp =
    { kind: 'input'; data: string } | { kind: 'interrupt' } | { kind: 'clear' };

  const offlineMock = options.offlineMock === true;
  const state = { disposed: false };
  const isDisposed = () => state.disposed;
  let mode: PtyConnectionMode | null = null;
  let socket: WebSocket | null = null;
  let mockZsh: OfflineMockShellSession | null = null;
  let exitReasonReported: PtyExitInfo['reason'] | null = null;
  const pendingOps: PendingTransportOp[] = [];
  let pendingResize: { cols: number; rows: number } | null = null;
  const decoder = new TextDecoder('utf-8');

  const emitLog = (kind: PtyLogEntry['kind'], text: string) => {
    if (options.shouldEmitLog && !options.shouldEmitLog()) return;
    options.onLog({ id: nextLogId(), kind, text });
  };

  const setMode = (next: PtyConnectionMode) => {
    if (isDisposed() || mode === next) return;
    mode = next;
    options.onModeChange(next);
  };

  const reportExit = (info: PtyExitInfo) => {
    if (isDisposed()) return;
    if (
      exitReasonReported === null ||
      (info.reason === 'not_found' && exitReasonReported !== 'not_found')
    ) {
      exitReasonReported = info.reason;
      options.onExit?.(info);
    }
  };

  const enterErrorState = (info: PtyExitInfo) => {
    if (isDisposed()) return;
    socket = null;
    pendingOps.length = 0;
    pendingResize = null;
    options.onActiveProcessChange(false);
    setMode('error');
    reportExit(info);
  };

  const flushPendingOpsToSocket = (targetSocket: WebSocket) => {
    if (pendingResize && targetSocket.readyState === WebSocket.OPEN) {
      targetSocket.send(
        JSON.stringify({
          type: 'resize',
          cols: pendingResize.cols,
          rows: pendingResize.rows,
        }),
      );
      pendingResize = null;
    }
    if (pendingOps.length === 0) return;
    const queued = pendingOps.splice(0, pendingOps.length);
    for (const op of queued) {
      if (targetSocket.readyState !== WebSocket.OPEN) break;
      if (op.kind === 'input') {
        targetSocket.send(JSON.stringify({ type: 'input', data: op.data }));
      } else if (op.kind === 'interrupt') {
        targetSocket.send(JSON.stringify({ type: 'signal', signal: 'SIGINT' }));
      } else {
        options.onClear();
        targetSocket.send(JSON.stringify({ type: 'input', data: '\x0c' }));
      }
    }
  };

  const isJsdom =
    typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent);

  if (offlineMock) {
    setMode('mock');
    const mockFactory =
      options.createOfflineMockSession ?? registeredOfflineMockFactory;
    if (mockFactory) {
      const session = mockFactory({
        cwd: options.cwd,
        branch: options.branch,
        onOutput: (chunk) => {
          if (!isDisposed()) {
            options.onOutput(chunk);
          }
        },
        onLog: (entry) => {
          if (!isDisposed()) {
            emitLog(entry.kind, entry.text);
          }
        },
        onClear: () => {
          if (!isDisposed()) {
            options.onClear();
          }
        },
        onActiveProcessChange: (active, label) => {
          if (!isDisposed()) {
            options.onActiveProcessChange(active, label);
          }
        },
        onExit: (code) => {
          reportExit({ code, reason: 'exit' });
        },
      });
      mockZsh = session;
      if (!isDisposed()) {
        session.writePrompt(false);
      }
    }
  } else if (options.wsUrl && typeof WebSocket !== 'undefined' && !isJsdom) {
    setMode('connecting');
    try {
      const ws = new WebSocket(options.wsUrl);
      ws.binaryType = 'arraybuffer';
      socket = ws;
      ws.addEventListener('open', () => {
        if (isDisposed()) {
          ws.close();
          return;
        }
        setMode('ws');
        flushPendingOpsToSocket(ws);
      });
      ws.addEventListener('message', (event) => {
        if (isDisposed()) return;
        if (
          event.data instanceof ArrayBuffer ||
          Object.prototype.toString.call(event.data) === '[object ArrayBuffer]'
        ) {
          const text = decoder.decode(
            new Uint8Array(event.data as ArrayBuffer),
            {
              stream: true,
            },
          );
          if (text) {
            options.onOutput(text);
            emitLog('out', text);
          }
          return;
        }
        if (typeof event.data === 'string') {
          const ctrl = parseControlFrame(event.data);
          if (ctrl?.type === 'ping') {
            if (ws.readyState === WebSocket.OPEN) {
              ws.send(JSON.stringify({ type: 'pong' }));
            }
            return;
          }
          if (ctrl?.type === 'replay_done') {
            return;
          }
          if (ctrl?.type === 'process') {
            options.onActiveProcessChange(Boolean(ctrl.active), ctrl.label);
            return;
          }
          if (ctrl?.type === 'exit') {
            const parsedCode =
              typeof ctrl.code === 'number'
                ? ctrl.code
                : typeof ctrl.code === 'string' && /^-?\d+$/.test(ctrl.code)
                  ? Number.parseInt(ctrl.code, 10)
                  : 0;
            const exitMsg = `\r\n[process exited with code ${String(parsedCode)}]`;
            options.onActiveProcessChange(false);
            options.onOutput(exitMsg);
            emitLog(
              parsedCode === 0 ? 'ok' : 'err',
              `[process exited with code ${String(parsedCode)}]`,
            );
            reportExit({ code: parsedCode, reason: 'exit' });
            return;
          }
          if (ctrl?.type === 'error') {
            const errMsg = ctrl.message ?? 'PTY error';
            options.onOutput(`\r\n\x1b[31m${errMsg}\x1b[0m`);
            emitLog('err', errMsg);
            return;
          }
          if (ctrl?.type === 'output' && typeof ctrl.data === 'string') {
            options.onOutput(ctrl.data);
            emitLog('out', ctrl.data);
            return;
          }
          options.onOutput(event.data);
          emitLog('out', event.data);
        }
      });
      ws.addEventListener('error', () => {
        if (isDisposed()) return;
        enterErrorState({ code: null, reason: 'disconnect' });
      });
      ws.addEventListener('close', (event) => {
        if (isDisposed()) return;
        // 后端关闭码 4404 表示原附着 PTY 已结束或不存在：绝不回退为假 mock 或静默重连死循环。
        if (event.code === 4404) {
          enterErrorState({ code: 4404, reason: 'not_found' });
          return;
        }
        if (mode === 'ws' || mode === 'connecting') {
          enterErrorState({ code: null, reason: 'disconnect' });
        }
      });
    } catch (error: unknown) {
      const message =
        error instanceof Error && error.message.trim()
          ? error.message.trim()
          : undefined;
      enterErrorState({
        code: null,
        reason: 'disconnect',
        ...(message ? { message } : {}),
      });
    }
  } else {
    enterErrorState({ code: null, reason: 'disconnect' });
  }

  return {
    sendInput: (data) => {
      if (isDisposed()) return;
      // 真实 PTY 模式：逐键透传原始 UTF-8 / VT 序列，前端零本地二次回显
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'input', data }));
        return;
      }
      if (mode === 'connecting') {
        pendingOps.push({ kind: 'input', data });
        return;
      }
      if (offlineMock && mockZsh) {
        mockZsh.feed(data);
      }
    },

    sendCommand: (command) => {
      if (isDisposed()) return Promise.resolve();
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'input', data: `${command}\r` }));
        return Promise.resolve();
      }
      if (mode === 'connecting') {
        pendingOps.push({ kind: 'input', data: `${command}\r` });
        return Promise.resolve();
      }
      if (offlineMock && mockZsh) {
        mockZsh.runCommand(command);
      }
      return Promise.resolve();
    },

    resize: (cols, rows) => {
      if (isDisposed()) return;
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'resize', cols, rows }));
        return;
      }
      if (mode === 'connecting') {
        pendingResize = { cols, rows };
      }
    },

    interrupt: () => {
      if (isDisposed()) return;
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'signal', signal: 'SIGINT' }));
        return;
      }
      if (mode === 'connecting') {
        pendingOps.push({ kind: 'interrupt' });
        return;
      }
      if (offlineMock && mockZsh) {
        mockZsh.interrupt();
      }
    },

    clear: () => {
      if (isDisposed()) return;
      if (socket && socket.readyState === WebSocket.OPEN) {
        options.onClear();
        socket.send(JSON.stringify({ type: 'input', data: '\x0c' }));
        return;
      }
      if (mode === 'connecting') {
        pendingOps.push({ kind: 'clear' });
        return;
      }
      if (offlineMock && mockZsh) {
        mockZsh.clear();
      }
    },

    dispose: () => {
      state.disposed = true;
      pendingOps.length = 0;
      pendingResize = null;
      mockZsh?.dispose();
      mockZsh = null;
      if (socket) {
        socket.close();
        socket = null;
      }
    },
  };
}
