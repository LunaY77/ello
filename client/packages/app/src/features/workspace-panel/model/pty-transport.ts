export type PtyConnectionMode = 'connecting' | 'ws' | 'mock' | 'error';

export interface PtyLogEntry {
  id: string;
  kind: 'cmd' | 'out' | 'ok' | 'err';
  text: string;
}

export interface PtyExitInfo {
  code: number | null;
  reason: 'exit' | 'disconnect';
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
  return `pty-log-${logSeq}`;
}

interface PtyControlFrame {
  type?: string;
  code?: number | string | null;
  message?: string;
  data?: string;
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
 * 当处于 Storybook / 离线无 WS 地址时安全降级为本地交互式 Mock PTY。
 */
export function createPtyTransport(options: PtyTransportOptions): PtyTransport {
  const state = { disposed: false };
  const isDisposed = () => state.disposed;
  let mode: PtyConnectionMode = 'mock';
  let socket: WebSocket | null = null;
  let lineBuffer = '';
  let activeProcessTimer: ReturnType<typeof setInterval> | null = null;
  let activeProcessName: string | null = null;
  let exitReported = false;
  const decoder = new TextDecoder('utf-8');

  const setMode = (next: PtyConnectionMode) => {
    if (isDisposed()) return;
    mode = next;
    options.onModeChange(next);
  };

  const writePrompt = () => {
    if (isDisposed()) return;
    options.onOutput(
      `\r\n\x1b[36m${options.cwd}\x1b[0m \x1b[32m(${options.branch})\x1b[0m $ `,
    );
  };

  const stopActiveProcess = (announce = true) => {
    if (activeProcessTimer !== null) {
      clearInterval(activeProcessTimer);
      activeProcessTimer = null;
    }
    if (activeProcessName !== null) {
      const stopped = activeProcessName;
      activeProcessName = null;
      options.onActiveProcessChange(false);
      if (announce && !isDisposed()) {
        options.onOutput(`\r\n^C\r\n[${stopped} stopped]`);
        options.onLog({
          id: nextLogId(),
          kind: 'out',
          text: `^C [${stopped} stopped]`,
        });
        writePrompt();
      }
    }
  };

  const executeOfflineCommand = (raw: string) => {
    if (isDisposed()) return;
    const trimmed = raw.trim();
    if (!trimmed) {
      writePrompt();
      return;
    }

    if (trimmed === 'clear') {
      options.onClear();
      options.onOutput('\x1b[2J\x1b[H');
      writePrompt();
      return;
    }

    const exitMatch = /^exit(?:\s+(-?\d+))?$/.exec(trimmed);
    if (exitMatch) {
      const code = exitMatch[1] ? Number.parseInt(exitMatch[1], 10) : 0;
      const exitMsg = `[process exited with code ${String(code)}]`;
      stopActiveProcess(false);
      options.onLog({ id: nextLogId(), kind: 'cmd', text: trimmed });
      options.onOutput(`\r\n${exitMsg}`);
      options.onLog({
        id: nextLogId(),
        kind: code === 0 ? 'ok' : 'err',
        text: exitMsg,
      });
      exitReported = true;
      options.onExit?.({ code, reason: 'exit' });
      return;
    }

    options.onLog({ id: nextLogId(), kind: 'cmd', text: trimmed });

    if (
      /^(?:pnpm\s+dev|npm\s+run\s+dev|vite|uvicorn|watch|sleep\b|tail\s+-f)/.test(
        trimmed,
      )
    ) {
      stopActiveProcess(false);
      activeProcessName = trimmed;
      options.onActiveProcessChange(true, trimmed);
      const startMsg = `Started "${trimmed}" — press Ctrl+C to stop`;
      options.onOutput(`\r\n\x1b[32m${startMsg}\x1b[0m`);
      options.onLog({ id: nextLogId(), kind: 'ok', text: startMsg });
      let tick = 1;
      activeProcessTimer = setInterval(() => {
        if (isDisposed() || !activeProcessName) return;
        const msg = `[${trimmed}] ready · heartbeat #${tick}`;
        tick += 1;
        options.onOutput(`\r\n${msg}`);
        options.onLog({ id: nextLogId(), kind: 'out', text: msg });
      }, 4500);
      return;
    }

    if (trimmed === 'pwd') {
      options.onOutput(`\r\n${options.cwd}`);
      options.onLog({ id: nextLogId(), kind: 'out', text: options.cwd });
      writePrompt();
      return;
    }

    if (trimmed === 'ls') {
      const out = 'client/  docs/  integrations/  python/  scripts/  Makefile';
      options.onOutput(`\r\n${out}`);
      options.onLog({ id: nextLogId(), kind: 'out', text: out });
      writePrompt();
      return;
    }

    const fallback = trimmed.startsWith('pytest')
      ? '42 passed in 2.74s'
      : trimmed === 'git status'
        ? `On branch ${options.branch}\nnothing to commit, working tree clean`
        : `echo: ${trimmed}`;
    options.onOutput(`\r\n\x1b[32m${fallback.replace(/\n/g, '\r\n')}\x1b[0m`);
    options.onLog({ id: nextLogId(), kind: 'ok', text: fallback });
    writePrompt();
  };

  if (options.wsUrl && typeof WebSocket !== 'undefined') {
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
        socket = null;
        setMode('mock');
        writePrompt();
      });
      ws.addEventListener('close', () => {
        if (isDisposed()) return;
        if (mode === 'ws') {
          socket = null;
          setMode('error');
          if (!exitReported) {
            exitReported = true;
            options.onExit?.({ code: null, reason: 'disconnect' });
          }
        }
      });
    } catch {
      socket = null;
      setMode('mock');
      writePrompt();
    }
  } else {
    setMode('mock');
    options.onOutput(`Ello PTY (${options.branch})`);
    writePrompt();
  }

  return {
    sendInput: (data) => {
      if (isDisposed()) return;
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'input', data }));
        return;
      }
      if (data === '\x03') {
        stopActiveProcess(true);
        lineBuffer = '';
        return;
      }
      if (data === '\r' || data === '\n') {
        const cmd = lineBuffer;
        lineBuffer = '';
        executeOfflineCommand(cmd);
        return;
      }
      if (data === '\x7f' || data === '\b') {
        if (lineBuffer.length > 0) {
          lineBuffer = lineBuffer.slice(0, -1);
          options.onOutput('\b \b');
        }
        return;
      }
      lineBuffer += data;
      options.onOutput(data);
    },

    sendCommand: (command) => {
      if (isDisposed()) return Promise.resolve();
      if (socket && socket.readyState === WebSocket.OPEN) {
        const trimmed = command.trim();
        options.onLog({ id: nextLogId(), kind: 'cmd', text: command });
        if (
          /^(?:pnpm\s+dev|npm\s+run\s+dev|vite|uvicorn|watch|sleep\b|tail\s+-f)/.test(
            trimmed,
          )
        ) {
          activeProcessName = trimmed;
          options.onActiveProcessChange(true, trimmed);
        }
        socket.send(JSON.stringify({ type: 'input', data: `${command}\n` }));
        return Promise.resolve();
      }
      options.onOutput(command);
      executeOfflineCommand(command);
      return Promise.resolve();
    },

    resize: (cols, rows) => {
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'resize', cols, rows }));
      }
    },

    interrupt: () => {
      if (socket && socket.readyState === WebSocket.OPEN) {
        if (activeProcessName !== null) {
          activeProcessName = null;
          options.onActiveProcessChange(false);
        }
        socket.send(JSON.stringify({ type: 'signal', signal: 'SIGINT' }));
        return;
      }
      stopActiveProcess(true);
    },

    clear: () => {
      options.onClear();
      options.onOutput('\x1b[2J\x1b[H');
      if (!socket || socket.readyState !== WebSocket.OPEN) {
        writePrompt();
      }
    },

    dispose: () => {
      state.disposed = true;
      stopActiveProcess(false);
      if (socket) {
        socket.close();
        socket = null;
      }
    },
  };
}
