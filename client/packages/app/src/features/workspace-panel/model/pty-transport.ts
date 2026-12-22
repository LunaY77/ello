export type PtyConnectionMode = 'connecting' | 'ws' | 'mock' | 'error';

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
            options.onLog({ id: nextLogId(), ...entry });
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
        if (event.data instanceof ArrayBuffer) {
          const text = decoder.decode(new Uint8Array(event.data), {
            stream: true,
          });
          if (text) {
            options.onOutput(text);
            options.onLog({ id: nextLogId(), kind: 'out', text });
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
            options.onLog({
              id: nextLogId(),
              kind: parsedCode === 0 ? 'ok' : 'err',
              text: `[process exited with code ${String(parsedCode)}]`,
            });
            reportExit({ code: parsedCode, reason: 'exit' });
            return;
          }
          if (ctrl?.type === 'error') {
            const errMsg = ctrl.message ?? 'PTY error';
            options.onOutput(`\r\n\x1b[31m${errMsg}\x1b[0m`);
            options.onLog({ id: nextLogId(), kind: 'err', text: errMsg });
            return;
          }
          if (ctrl?.type === 'output' && typeof ctrl.data === 'string') {
            options.onOutput(ctrl.data);
            options.onLog({ id: nextLogId(), kind: 'out', text: ctrl.data });
            return;
          }
          options.onOutput(event.data);
          options.onLog({ id: nextLogId(), kind: 'out', text: event.data });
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
