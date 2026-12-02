export type PtyConnectionMode = 'connecting' | 'ws' | 'mock' | 'error';

export interface PtyLogEntry {
  id: string;
  kind: 'cmd' | 'out' | 'ok' | 'err';
  text: string;
}

export interface PtyCommandResult {
  output: string;
  ok: boolean;
}

export interface PtyTransportOptions {
  cwd: string;
  branch: string;
  /** 可选真实 WS PTY 端点（如 ws://127.0.0.1:8765/v1/terminals/{tid}/ws）。 */
  wsUrl?: string | null;
  /** 离线或 fake-backend 下可选的命令执行器（如 shell.api.runTerminalCommand）。 */
  runCommand?: (command: string) => Promise<PtyCommandResult>;
  onOutput: (chunk: string) => void;
  onLog: (entry: PtyLogEntry) => void;
  onClear: () => void;
  onModeChange: (mode: PtyConnectionMode) => void;
  onActiveProcessChange: (active: boolean, processLabel?: string) => void;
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

/** 创建真实 WS PTY 传输，连接不可用或离线时无缝回退至交互式本地 Mock PTY 流。 */
export function createPtyTransport(options: PtyTransportOptions): PtyTransport {
  const state = { disposed: false };
  const isDisposed = () => state.disposed;
  let mode: PtyConnectionMode = 'mock';
  let socket: WebSocket | null = null;
  let lineBuffer = '';
  let activeProcessTimer: ReturnType<typeof setInterval> | null = null;
  let activeProcessName: string | null = null;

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

  const executeMockCommand = async (raw: string) => {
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

    options.onLog({ id: nextLogId(), kind: 'cmd', text: trimmed });

    // Long-running command simulation to exercise active-process close guard
    if (
      /^(?:pnpm\s+dev|npm\s+run\s+dev|vite|uvicorn|watch|sleep\b|tail\s+-f)/.test(
        trimmed,
      )
    ) {
      stopActiveProcess(false);
      activeProcessName = trimmed;
      options.onActiveProcessChange(true, trimmed);
      const startMsg = `Started "${trimmed}" (PID 4821) — press Ctrl+C to stop`;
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

    if (options.runCommand) {
      try {
        const res = await options.runCommand(trimmed);
        if (isDisposed()) return;
        if (res.output) {
          const color = res.ok ? '\x1b[32m' : '\x1b[31m';
          options.onOutput(
            `\r\n${color}${res.output.replace(/\n/g, '\r\n')}\x1b[0m`,
          );
          options.onLog({
            id: nextLogId(),
            kind: res.ok ? 'ok' : 'err',
            text: res.output,
          });
        }
      } catch (err: unknown) {
        if (isDisposed()) return;
        const text = err instanceof Error ? err.message : String(err);
        options.onOutput(`\r\n\x1b[31m${text}\x1b[0m`);
        options.onLog({ id: nextLogId(), kind: 'err', text });
      }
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

  // Optional WS handshake when a real PTY WebSocket URL is provided
  if (options.wsUrl && typeof WebSocket !== 'undefined') {
    setMode('connecting');
    try {
      const ws = new WebSocket(options.wsUrl);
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
        if (typeof event.data === 'string') {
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
          setMode('mock');
          writePrompt();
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
        void executeMockCommand(cmd);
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

    sendCommand: async (command) => {
      if (isDisposed()) return;
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'input', data: `${command}\n` }));
        return;
      }
      options.onOutput(command);
      await executeMockCommand(command);
    },

    resize: (cols, rows) => {
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'resize', cols, rows }));
      }
    },

    interrupt: () => {
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: 'signal', signal: 'SIGINT' }));
        return;
      }
      stopActiveProcess(true);
    },

    clear: () => {
      options.onClear();
      options.onOutput('\x1b[2J\x1b[H');
      writePrompt();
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
