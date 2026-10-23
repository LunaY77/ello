/* eslint-disable no-control-regex -- 解析终端转义序列需要匹配 ESC、BEL 等控制字符 */
/** 一次按键或一段文本输入；由 Ink 的原始输入事件解析，不经 useInput（它把 Backspace 报告为 delete）。 */
export type KeyEvent =
  | { type: 'text'; text: string; paste: boolean }
  | {
      type: 'key';
      name: KeyName;
      ctrl: boolean;
      meta: boolean;
      shift: boolean;
    };

export type KeyName =
  | 'enter'
  | 'newline'
  | 'tab'
  | 'backtab'
  | 'backspace'
  | 'delete'
  | 'escape'
  | 'up'
  | 'down'
  | 'left'
  | 'right'
  | 'home'
  | 'end'
  | 'pageup'
  | 'pagedown'
  | 'space'
  | `ctrl-${string}`;

const key = (
  name: KeyName,
  mods: Partial<{ ctrl: boolean; meta: boolean; shift: boolean }> = {},
): KeyEvent => ({
  type: 'key',
  name,
  ctrl: mods.ctrl ?? false,
  meta: mods.meta ?? false,
  shift: mods.shift ?? false,
});

const CSI_TILDE: Record<string, KeyName> = {
  '1': 'home',
  '7': 'home',
  '4': 'end',
  '8': 'end',
  '3': 'delete',
  '5': 'pageup',
  '6': 'pagedown',
};
const CSI_LETTER: Record<string, KeyName> = {
  A: 'up',
  B: 'down',
  C: 'right',
  D: 'left',
  H: 'home',
  F: 'end',
  Z: 'backtab',
};

/**
 * 解析一次原始输入。Ink 已按转义序列切分，连续的普通文本作为一段到达；其中的控制字符（`\r`、`\n`、`\t`
 * 之外）各自是一次按键，其余文本按粘贴处理。
 */
export function parseInputs(data: string): KeyEvent[] {
  if (data.length <= 1 || data.startsWith('\x1b')) {
    const event = parseInput(data);
    return event ? [event] : [];
  }
  const out: KeyEvent[] = [];
  let run = '';
  const flush = () => {
    if (!run) return;
    const event = parseInput(run);
    if (event) out.push(event);
    run = '';
  };
  for (const ch of data) {
    const code = ch.charCodeAt(0);
    if (
      (code < 0x20 && ch !== '\r' && ch !== '\n' && ch !== '\t') ||
      code === 0x7f
    ) {
      flush();
      const event = parseInput(ch);
      if (event) out.push(event);
    } else {
      run += ch;
    }
  }
  flush();
  return out;
}

/** 解析一个按键或一段文本（Ink 已按转义序列切分）。无法识别时返回 null。 */
export function parseInput(data: string): KeyEvent | null {
  if (data === '\r' || data === '\x1b\r')
    return data.length === 2 ? key('newline', { meta: true }) : key('enter');
  if (data === '\n') return key('newline', { ctrl: true });
  if (data === '\t') return key('tab');
  if (data === '\x7f' || data === '\b') return key('backspace');
  if (data === '\x1b\x7f' || data === '\x1b\b')
    return key('backspace', { meta: true });
  if (data === '\x1b' || data === '\x1b\x1b') return key('escape');
  if (data.startsWith('\x1b[') || data.startsWith('\x1bO'))
    return parseSequence(data);
  if (data.length === 2 && data[0] === '\x1b') {
    const ch = data[1]!;
    if (ch === 'b') return key('left', { meta: true });
    if (ch === 'f') return key('right', { meta: true });
    return { type: 'text', text: ch, paste: false };
  }
  if (data.length === 1) {
    const code = data.charCodeAt(0);
    if (code < 0x20)
      return key(`ctrl-${String.fromCharCode(code + 96)}`, { ctrl: true });
    if (data === ' ') return { type: 'text', text: ' ', paste: false };
    return { type: 'text', text: data, paste: false };
  }
  // 多字符的普通文本：一次粘贴（或一次读取到的快速输入）
  const text = data.replace(/\x1b\[20[01]~/g, '');
  return text ? { type: 'text', text, paste: [...text].length > 1 } : null;
}

function parseSequence(data: string): KeyEvent | null {
  // kitty 键盘协议：CSI <code>[;<mods>]u
  const kitty = /^\x1b\[(\d+)(?::\d+)*(?:;(\d+)(?::\d+)?)?u$/.exec(data);
  if (kitty) {
    const code = Number(kitty[1]);
    const mods = decodeMods(Number(kitty[2] ?? 1));
    if (code === 13)
      return mods.shift || mods.meta
        ? key('newline', mods)
        : key('enter', mods);
    if (code === 9) return key(mods.shift ? 'backtab' : 'tab', mods);
    if (code === 27) return key('escape', mods);
    if (code === 127 || code === 8) return key('backspace', mods);
    if (code === 32)
      return mods.ctrl
        ? key('ctrl-space', mods)
        : { type: 'text', text: ' ', paste: false };
    if (mods.ctrl && code >= 97 && code <= 122)
      return key(`ctrl-${String.fromCharCode(code)}`, mods);
    if (code >= 32)
      return { type: 'text', text: String.fromCodePoint(code), paste: false };
    return null;
  }
  const tilde = /^\x1b\[(\d+)(?:;(\d+))?~$/.exec(data);
  if (tilde) {
    const name = CSI_TILDE[tilde[1]!];
    return name ? key(name, decodeMods(Number(tilde[2] ?? 1))) : null;
  }
  const letter = /^\x1b(?:\[(?:1;)?(\d+)?|O)([A-DHFZ])$/.exec(data);
  if (letter) {
    const name = CSI_LETTER[letter[2]!];
    if (!name) return null;
    const mods = decodeMods(Number(letter[1] ?? 1));
    return key(name, name === 'backtab' ? { ...mods, shift: true } : mods);
  }
  return null; // 鼠标与其他序列不写入缓冲区
}

function decodeMods(value: number): {
  ctrl: boolean;
  meta: boolean;
  shift: boolean;
} {
  const bits = Math.max(0, value - 1);
  return {
    shift: (bits & 1) !== 0,
    meta: (bits & 2) !== 0 || (bits & 8) !== 0,
    ctrl: (bits & 4) !== 0,
  };
}
