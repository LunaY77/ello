export interface MockZshLogEntry {
  kind: 'cmd' | 'out' | 'ok' | 'err';
  text: string;
}

export interface MockZshOptions {
  cwd: string;
  branch: string;
  onOutput: (chunk: string) => void;
  onLog?: (entry: MockZshLogEntry) => void;
  onClear?: () => void;
  onActiveProcessChange?: (active: boolean, processLabel?: string) => void;
  onExit?: (code: number) => void;
}

export interface MockZshSession {
  writePrompt: (leadingNewline?: boolean) => void;
  feed: (data: string) => void;
  runCommand: (command: string) => void;
  interrupt: () => void;
  clear: () => void;
  dispose: () => void;
  getLineBuffer: () => string;
  getCursorOffset: () => number;
  getHistory: () => readonly string[];
}

const COMPLETION_COMMANDS = [
  'ls',
  'pwd',
  'git status -sb',
  'pytest',
  'pnpm test',
  'pnpm dev',
  'clear',
  'help',
  'exit',
] as const;

const LONG_RUNNING_RE =
  /^(?:pnpm\s+dev|npm\s+run\s+dev|vite|uvicorn|watch|sleep\b|tail\s+-f)/;

function commonPrefix(items: readonly string[]): string {
  if (items.length === 0) return '';
  let prefix = items[0] ?? '';
  for (let i = 1; i < items.length; i += 1) {
    const item = items[i] ?? '';
    let j = 0;
    while (j < prefix.length && j < item.length && prefix[j] === item[j]) {
      j += 1;
    }
    prefix = prefix.slice(0, j);
    if (!prefix) break;
  }
  return prefix;
}

/**
 * 字符级实时 zsh 行编辑器状态机（仅供 `src/testing`、Storybook、组件单测与 `scripts/fake-backend.ts` 使用；
 * 生产代码严禁导入本模块）：
 * - 逐字实时回显、行内插入/删除（Backspace / Delete）
 * - 光标移动（ArrowLeft / ArrowRight / Ctrl+A / Ctrl+E / Home / End）
 * - 历史记录浏览（ArrowUp / ArrowDown）与 Tab 补全
 * - Ctrl+C 中断 / Ctrl+L 清屏 / 真实 ANSI 彩色命令结果与 exit 退出事件
 */
export function createMockZshSession(options: MockZshOptions): MockZshSession {
  let disposed = false;
  let lineBuffer = '';
  let cursorOffset = 0;
  const history: string[] = [];
  let historyIndex = -1;
  let draftBeforeHistory = '';
  let activeProcessName: string | null = null;
  let activeProcessTimer: ReturnType<typeof setInterval> | null = null;
  let exited = false;

  const formatPrompt = () =>
    `\x1b[36m${options.cwd}\x1b[0m \x1b[32m(${options.branch})\x1b[0m % `;

  const emit = (chunk: string) => {
    if (disposed || !chunk) return;
    options.onOutput(chunk);
  };

  const writePrompt = (leadingNewline = true) => {
    if (disposed || exited) return;
    emit(`${leadingNewline ? '\r\n' : ''}${formatPrompt()}`);
  };

  const moveCursorLeft = (count: number) => {
    if (count > 0) {
      emit(`\x1b[${String(count)}D`);
    }
  };

  const moveCursorRight = (count: number) => {
    if (count > 0) {
      emit(`\x1b[${String(count)}C`);
    }
  };

  const replaceCurrentLine = (nextLine: string) => {
    moveCursorLeft(cursorOffset);
    emit('\x1b[K');
    lineBuffer = nextLine;
    cursorOffset = nextLine.length;
    if (nextLine) {
      emit(nextLine);
    }
  };

  const stopActiveProcess = (announce = true) => {
    if (activeProcessTimer !== null) {
      clearInterval(activeProcessTimer);
      activeProcessTimer = null;
    }
    if (activeProcessName !== null) {
      const stopped = activeProcessName;
      activeProcessName = null;
      options.onActiveProcessChange?.(false);
      if (announce && !disposed) {
        emit(`\r\n^C\r\n\x1b[33m[${stopped} stopped]\x1b[0m`);
        options.onLog?.({ kind: 'out', text: `^C [${stopped} stopped]` });
        writePrompt(true);
      }
      return true;
    }
    return false;
  };

  const executeCommand = (raw: string) => {
    if (disposed || exited) return;
    const trimmed = raw.trim();
    if (!trimmed) {
      writePrompt(true);
      return;
    }

    if (history[history.length - 1] !== trimmed) {
      history.push(trimmed);
    }

    if (trimmed === 'clear') {
      options.onClear?.();
      emit('\x1b[2J\x1b[H');
      writePrompt(false);
      return;
    }

    const exitMatch = /^exit(?:\s+(-?\d+))?$/.exec(trimmed);
    if (exitMatch) {
      const code = exitMatch[1] ? Number.parseInt(exitMatch[1], 10) : 0;
      const exitMsg = `[process exited with code ${String(code)}]`;
      stopActiveProcess(false);
      exited = true;
      options.onLog?.({ kind: 'cmd', text: trimmed });
      emit(`\r\n${exitMsg}`);
      options.onLog?.({
        kind: code === 0 ? 'ok' : 'err',
        text: exitMsg,
      });
      options.onExit?.(code);
      return;
    }

    options.onLog?.({ kind: 'cmd', text: trimmed });

    if (LONG_RUNNING_RE.test(trimmed)) {
      stopActiveProcess(false);
      activeProcessName = trimmed;
      options.onActiveProcessChange?.(true, trimmed);
      const startMsg = `Started "${trimmed}" — press Ctrl+C to stop`;
      emit(`\r\n\x1b[32m${startMsg}\x1b[0m`);
      options.onLog?.({ kind: 'ok', text: startMsg });
      let tick = 1;
      activeProcessTimer = setInterval(() => {
        if (disposed || !activeProcessName) return;
        const msg = `[${trimmed}] ready · heartbeat #${String(tick)}`;
        tick += 1;
        emit(`\r\n${msg}`);
        options.onLog?.({ kind: 'out', text: msg });
      }, 4500);
      return;
    }

    if (trimmed === 'pwd') {
      emit(`\r\n${options.cwd}`);
      options.onLog?.({ kind: 'out', text: options.cwd });
      writePrompt(true);
      return;
    }

    if (trimmed === 'ls' || trimmed.startsWith('ls ')) {
      const ansiOut =
        '\x1b[34mcli/\x1b[0m  \x1b[34mclient/\x1b[0m  \x1b[34mdocs/\x1b[0m  \x1b[34mscripts/\x1b[0m  \x1b[34mserver/\x1b[0m  Makefile  README.md';
      const plainOut =
        'cli/  client/  docs/  scripts/  server/  Makefile  README.md';
      emit(`\r\n${ansiOut}`);
      options.onLog?.({ kind: 'out', text: plainOut });
      writePrompt(true);
      return;
    }

    if (trimmed === 'git status' || trimmed === 'git status -sb') {
      const ansiOut = [
        `\x1b[32m## ${options.branch}...origin/${options.branch}\x1b[0m`,
        ' \x1b[33mM\x1b[0m src/features/workspace-panel/components/TerminalTab.tsx:42',
        ' \x1b[33mM\x1b[0m src/features/settings/components/TerminalSection.tsx:18',
      ].join('\r\n');
      const plainOut = [
        `## ${options.branch}...origin/${options.branch}`,
        ' M src/features/workspace-panel/components/TerminalTab.tsx:42',
        ' M src/features/settings/components/TerminalSection.tsx:18',
      ].join('\n');
      emit(`\r\n${ansiOut}`);
      options.onLog?.({ kind: 'out', text: plainOut });
      writePrompt(true);
      return;
    }

    if (trimmed.startsWith('pytest') || trimmed.startsWith('pnpm test')) {
      const ansiOut = [
        '\x1b[32m✓\x1b[0m src/features/workspace-panel/components/TerminalTab.test.tsx:24',
        '\x1b[32m42 passed in 2.74s\x1b[0m',
      ].join('\r\n');
      const plainOut =
        '✓ src/features/workspace-panel/components/TerminalTab.test.tsx:24\n42 passed in 2.74s';
      emit(`\r\n${ansiOut}`);
      options.onLog?.({ kind: 'ok', text: plainOut });
      writePrompt(true);
      return;
    }

    if (trimmed === 'help') {
      const ansiOut =
        '\x1b[36mCommands:\x1b[0m ls, pwd, git status -sb, pytest, pnpm test, pnpm dev, echo <text>, clear, exit [code]';
      const plainOut =
        'Commands: ls, pwd, git status -sb, pytest, pnpm test, pnpm dev, echo <text>, clear, exit [code]';
      emit(`\r\n${ansiOut}`);
      options.onLog?.({ kind: 'out', text: plainOut });
      writePrompt(true);
      return;
    }

    if (trimmed === 'echo' || trimmed.startsWith('echo ')) {
      const body = trimmed.slice(4).trim();
      emit(`\r\n${body}`);
      options.onLog?.({ kind: 'out', text: body });
      writePrompt(true);
      return;
    }

    const cmdWord = trimmed.split(/\s+/)[0] ?? trimmed;
    const errMsg = `zsh: command not found: ${cmdWord}`;
    emit(`\r\n\x1b[31m${errMsg}\x1b[0m`);
    options.onLog?.({ kind: 'err', text: errMsg });
    writePrompt(true);
  };

  const handleTabComplete = () => {
    const prefix = lineBuffer.slice(0, cursorOffset);
    if (!prefix) return;
    const matches = COMPLETION_COMMANDS.filter((cmd) => cmd.startsWith(prefix));
    if (matches.length === 0) return;
    const target =
      matches.length === 1 ? (matches[0] ?? prefix) : commonPrefix(matches);
    if (target.length > prefix.length) {
      const suffix = target.slice(prefix.length);
      const tail = lineBuffer.slice(cursorOffset);
      lineBuffer = prefix + suffix + tail;
      cursorOffset += suffix.length;
      emit(suffix + tail);
      moveCursorLeft(tail.length);
    }
  };

  const handleCtrlC = () => {
    if (disposed || exited) return;
    if (stopActiveProcess(true)) {
      lineBuffer = '';
      cursorOffset = 0;
      historyIndex = -1;
      return;
    }
    lineBuffer = '';
    cursorOffset = 0;
    historyIndex = -1;
    emit('^C');
    writePrompt(true);
  };

  const handleClearScreen = () => {
    if (disposed || exited) return;
    options.onClear?.();
    emit('\x1b[2J\x1b[H');
    writePrompt(false);
    if (lineBuffer) {
      emit(lineBuffer);
      moveCursorLeft(lineBuffer.length - cursorOffset);
    }
  };

  const feed = (data: string) => {
    if (disposed || exited || !data) return;

    let i = 0;
    while (i < data.length) {
      const ch = data[i] ?? '';

      // ANSI escape sequences
      if (ch === '\x1b') {
        if (data.startsWith('\x1b[A', i)) {
          // ArrowUp: previous history
          if (!activeProcessName && history.length > 0) {
            if (historyIndex === -1) {
              draftBeforeHistory = lineBuffer;
              historyIndex = history.length - 1;
            } else if (historyIndex > 0) {
              historyIndex -= 1;
            }
            replaceCurrentLine(history[historyIndex] ?? '');
          }
          i += 3;
          continue;
        }
        if (data.startsWith('\x1b[B', i)) {
          // ArrowDown: next history
          if (!activeProcessName && historyIndex !== -1) {
            if (historyIndex < history.length - 1) {
              historyIndex += 1;
              replaceCurrentLine(history[historyIndex] ?? '');
            } else {
              historyIndex = -1;
              replaceCurrentLine(draftBeforeHistory);
            }
          }
          i += 3;
          continue;
        }
        if (data.startsWith('\x1b[C', i)) {
          // ArrowRight
          if (!activeProcessName && cursorOffset < lineBuffer.length) {
            cursorOffset += 1;
            emit('\x1b[C');
          }
          i += 3;
          continue;
        }
        if (data.startsWith('\x1b[D', i)) {
          // ArrowLeft
          if (!activeProcessName && cursorOffset > 0) {
            cursorOffset -= 1;
            emit('\x1b[D');
          }
          i += 3;
          continue;
        }
        if (data.startsWith('\x1b[3~', i)) {
          // Delete forward
          if (!activeProcessName && cursorOffset < lineBuffer.length) {
            const tail = lineBuffer.slice(cursorOffset + 1);
            lineBuffer = lineBuffer.slice(0, cursorOffset) + tail;
            emit(`${tail} `);
            moveCursorLeft(tail.length + 1);
          }
          i += 4;
          continue;
        }
        if (data.startsWith('\x1b[H', i) || data.startsWith('\x1bOH', i)) {
          if (!activeProcessName && cursorOffset > 0) {
            moveCursorLeft(cursorOffset);
            cursorOffset = 0;
          }
          i += 3;
          continue;
        }
        if (data.startsWith('\x1b[F', i) || data.startsWith('\x1bOF', i)) {
          if (!activeProcessName && cursorOffset < lineBuffer.length) {
            moveCursorRight(lineBuffer.length - cursorOffset);
            cursorOffset = lineBuffer.length;
          }
          i += 3;
          continue;
        }
        // Consume other unknown CSI sequences cleanly
        if (data[i + 1] === '[') {
          let j = i + 2;
          while (j < data.length) {
            const code = data.charCodeAt(j);
            if (code >= 0x40 && code <= 0x7e) {
              j += 1;
              break;
            }
            j += 1;
          }
          i = j;
          continue;
        }
        i += 1;
        continue;
      }

      if (ch === '\x03') {
        handleCtrlC();
        i += 1;
        continue;
      }

      if (ch === '\x0c') {
        handleClearScreen();
        i += 1;
        continue;
      }

      if (activeProcessName) {
        if (ch === '\r' || ch === '\n') {
          emit('\r\n');
          if (ch === '\r' && data[i + 1] === '\n') i += 1;
        }
        i += 1;
        continue;
      }

      if (ch === '\x01') {
        // Ctrl+A: start of line
        if (cursorOffset > 0) {
          moveCursorLeft(cursorOffset);
          cursorOffset = 0;
        }
        i += 1;
        continue;
      }

      if (ch === '\x05') {
        // Ctrl+E: end of line
        if (cursorOffset < lineBuffer.length) {
          moveCursorRight(lineBuffer.length - cursorOffset);
          cursorOffset = lineBuffer.length;
        }
        i += 1;
        continue;
      }

      if (ch === '\t') {
        handleTabComplete();
        i += 1;
        continue;
      }

      if (ch === '\x7f' || ch === '\b') {
        // Backspace
        if (cursorOffset > 0) {
          const tail = lineBuffer.slice(cursorOffset);
          lineBuffer = lineBuffer.slice(0, cursorOffset - 1) + tail;
          cursorOffset -= 1;
          emit(`\b${tail} `);
          moveCursorLeft(tail.length + 1);
        }
        i += 1;
        continue;
      }

      if (ch === '\r' || ch === '\n') {
        if (ch === '\r' && data[i + 1] === '\n') {
          i += 1;
        }
        const cmd = lineBuffer;
        lineBuffer = '';
        cursorOffset = 0;
        historyIndex = -1;
        draftBeforeHistory = '';
        executeCommand(cmd);
        i += 1;
        continue;
      }

      const code = ch.charCodeAt(0);
      if (code >= 0x20 && code !== 0x7f) {
        const tail = lineBuffer.slice(cursorOffset);
        lineBuffer = lineBuffer.slice(0, cursorOffset) + ch + tail;
        cursorOffset += 1;
        if (tail.length === 0) {
          emit(ch);
        } else {
          emit(ch + tail);
          moveCursorLeft(tail.length);
        }
      }
      i += 1;
    }
  };

  return {
    writePrompt,
    feed,
    runCommand: (command) => {
      if (disposed || exited) return;
      emit(command);
      executeCommand(command);
    },
    interrupt: handleCtrlC,
    clear: () => {
      if (disposed || exited) return;
      lineBuffer = '';
      cursorOffset = 0;
      options.onClear?.();
      emit('\x1b[2J\x1b[H');
      writePrompt(false);
    },
    dispose: () => {
      disposed = true;
      stopActiveProcess(false);
    },
    getLineBuffer: () => lineBuffer,
    getCursorOffset: () => cursorOffset,
    getHistory: () => history,
  };
}
