import { createMockZshSession, type MockZshSession } from './mock-zsh';

export type PtyConnectionMode = 'connecting' | 'ws' | 'mock' | 'error';

export interface PtyLogEntry {
  id: string;
  kind: 'cmd' | 'out' | 'ok' | 'err';
  text: string;
}

export interface PtyExitInfo {
  code: number | null;
  reason: 'exit' | 'disconnect' | 'not_found';
}

export interface PtyTransportOptions {
  cwd: string;
  branch: string;
  /** 真实 PTY WebSocket 端点（`ws(s)://.../v1/terminals/{tid}/ws?ticket=...`）。 */
  wsUrl?: string | null;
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
 * 创建真实 PTY WebSocket 传输（对齐 `WS /v1/terminals/{tid}/ws`：二进制 UTF-8 输出帧 + JSON 控制帧），
 * 当处于 Storybook / 离线无 WS 地址时安全降级为字符级实时 Mock zsh 状态机。
 */
export function createPtyTransport(options: PtyTransportOptions): PtyTransport {
  type PendingTransportOp =
    { kind: 'input'; data: string } | { kind: 'interrupt' } | { kind: 'clear' };

  const state = { disposed: false };
  const isDisposed = () => state.disposed;
  let mode: PtyConnectionMode = 'mock';
  let socket: WebSocket | null = null;
  let mockZsh: MockZshSession | null = null;
  let exitReported = false;
  const pendingOps: PendingTransportOp[] = [];
  let pendingResize: { cols: number; rows: number } | null = null;
  const decoder = new TextDecoder('utf-8');

  const setMode = (next: PtyConnectionMode) => {
    if (isDisposed()) return;
    mode = next;
    options.onModeChange(next);
  };

  const ensureMockZsh = (emitBanner: boolean): MockZshSession => {
    if (mockZsh) return mockZsh;
    const session = createMockZshSession({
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
        if (!isDisposed() && !exitReported) {
          exitReported = true;
          options.onExit?.({ code, reason: 'exit' });
        }
      },
    });
    mockZsh = session;
    if (emitBanner && !isDisposed()) {
      session.writePrompt(false);
    }
    return session;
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

  const fallbackToMock = () => {
    socket = null;
    pendingResize = null;
    setMode('mock');
    const session = ensureMockZsh(true);
    if (pendingOps.length === 0) return;
    const queued = pendingOps.splice(0, pendingOps.length);
    for (const op of queued) {
      if (op.kind === 'input') {
        session.feed(op.data);
      } else if (op.kind === 'interrupt') {
        session.interrupt();
      } else {
        session.clear();
      }
    }
  };

  const isJsdom =
    typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent);

  if (options.wsUrl && typeof WebSocket !== 'undefined' && !isJsdom) {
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
            exitReported = true;
            options.onExit?.({ code: parsedCode, reason: 'exit' });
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
        fallbackToMock();
      });
      ws.addEventListener('close', (event) => {
        if (isDisposed()) return;
        // 后端关闭码 4404 表示原附着 PTY 已结束或不存在：绝不回退为假 mock 或静默重连死循环。
        if (event.code === 4404) {
          socket = null;
          setMode('error');
          if (!exitReported) {
            exitReported = true;
            options.onExit?.({ code: 4404, reason: 'not_found' });
          }
          return;
        }
        if (mode === 'ws') {
          socket = null;
          setMode('error');
          if (!exitReported) {
            exitReported = true;
            options.onExit?.({ code: null, reason: 'disconnect' });
          }
        } else if (mode === 'connecting') {
          fallbackToMock();
        }
      });
    } catch {
      fallbackToMock();
    }
  } else {
    setMode('mock');
    ensureMockZsh(true);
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
      ensureMockZsh(false).feed(data);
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
      ensureMockZsh(false).runCommand(command);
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
      ensureMockZsh(false).interrupt();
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
      ensureMockZsh(false).clear();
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
