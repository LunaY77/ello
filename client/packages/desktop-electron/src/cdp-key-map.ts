/**
 * CDP 键盘按键解析、滚动参数归一化、文件上传路径解析与 Console/Exception 格式化辅助模块。
 */

export interface CdpModifierKeyDescriptor {
  key: string;
  code: string;
  windowsVirtualKeyCode: number;
  bit: number;
}

export interface ParsedCdpKeyChord {
  raw: string;
  modifiers: number;
  modifierKeys: readonly CdpModifierKeyDescriptor[];
  key: string;
  code: string;
  windowsVirtualKeyCode: number;
  nativeVirtualKeyCode: number;
  text: string;
  unmodifiedText: string;
  commands?: string[];
}

export type ScrollDirection = 'up' | 'down' | 'left' | 'right';

export type ParsedScrollParams =
  | {
      ok: true;
      direction: ScrollDirection;
      amount: number;
      deltaX: number;
      deltaY: number;
    }
  | {
      ok: false;
      errorCode: 'INVALID_PARAMS';
      errorMessage: string;
    };

const MODIFIER_ALT = 1;
const MODIFIER_CONTROL = 2;
const MODIFIER_META = 4;
const MODIFIER_SHIFT = 8;

const MODIFIER_TABLE: Record<string, CdpModifierKeyDescriptor> = {
  alt: {
    key: 'Alt',
    code: 'AltLeft',
    windowsVirtualKeyCode: 18,
    bit: MODIFIER_ALT,
  },
  option: {
    key: 'Alt',
    code: 'AltLeft',
    windowsVirtualKeyCode: 18,
    bit: MODIFIER_ALT,
  },
  control: {
    key: 'Control',
    code: 'ControlLeft',
    windowsVirtualKeyCode: 17,
    bit: MODIFIER_CONTROL,
  },
  ctrl: {
    key: 'Control',
    code: 'ControlLeft',
    windowsVirtualKeyCode: 17,
    bit: MODIFIER_CONTROL,
  },
  meta: {
    key: 'Meta',
    code: 'MetaLeft',
    windowsVirtualKeyCode: 91,
    bit: MODIFIER_META,
  },
  cmd: {
    key: 'Meta',
    code: 'MetaLeft',
    windowsVirtualKeyCode: 91,
    bit: MODIFIER_META,
  },
  command: {
    key: 'Meta',
    code: 'MetaLeft',
    windowsVirtualKeyCode: 91,
    bit: MODIFIER_META,
  },
  super: {
    key: 'Meta',
    code: 'MetaLeft',
    windowsVirtualKeyCode: 91,
    bit: MODIFIER_META,
  },
  shift: {
    key: 'Shift',
    code: 'ShiftLeft',
    windowsVirtualKeyCode: 16,
    bit: MODIFIER_SHIFT,
  },
};

interface KeyDefinition {
  key: string;
  code: string;
  keyCode: number;
  text?: string;
}

const NAMED_KEY_TABLE: Record<string, KeyDefinition> = {
  enter: { key: 'Enter', code: 'Enter', keyCode: 13, text: '\r' },
  return: { key: 'Enter', code: 'Enter', keyCode: 13, text: '\r' },
  tab: { key: 'Tab', code: 'Tab', keyCode: 9 },
  escape: { key: 'Escape', code: 'Escape', keyCode: 27 },
  esc: { key: 'Escape', code: 'Escape', keyCode: 27 },
  backspace: { key: 'Backspace', code: 'Backspace', keyCode: 8 },
  delete: { key: 'Delete', code: 'Delete', keyCode: 46 },
  del: { key: 'Delete', code: 'Delete', keyCode: 46 },
  insert: { key: 'Insert', code: 'Insert', keyCode: 45 },
  space: { key: ' ', code: 'Space', keyCode: 32, text: ' ' },
  spacebar: { key: ' ', code: 'Space', keyCode: 32, text: ' ' },
  arrowleft: { key: 'ArrowLeft', code: 'ArrowLeft', keyCode: 37 },
  left: { key: 'ArrowLeft', code: 'ArrowLeft', keyCode: 37 },
  arrowup: { key: 'ArrowUp', code: 'ArrowUp', keyCode: 38 },
  up: { key: 'ArrowUp', code: 'ArrowUp', keyCode: 38 },
  arrowright: { key: 'ArrowRight', code: 'ArrowRight', keyCode: 39 },
  right: { key: 'ArrowRight', code: 'ArrowRight', keyCode: 39 },
  arrowdown: { key: 'ArrowDown', code: 'ArrowDown', keyCode: 40 },
  down: { key: 'ArrowDown', code: 'ArrowDown', keyCode: 40 },
  home: { key: 'Home', code: 'Home', keyCode: 36 },
  end: { key: 'End', code: 'End', keyCode: 35 },
  pageup: { key: 'PageUp', code: 'PageUp', keyCode: 33 },
  pagedown: { key: 'PageDown', code: 'PageDown', keyCode: 34 },
  f1: { key: 'F1', code: 'F1', keyCode: 112 },
  f2: { key: 'F2', code: 'F2', keyCode: 113 },
  f3: { key: 'F3', code: 'F3', keyCode: 114 },
  f4: { key: 'F4', code: 'F4', keyCode: 115 },
  f5: { key: 'F5', code: 'F5', keyCode: 116 },
  f6: { key: 'F6', code: 'F6', keyCode: 117 },
  f7: { key: 'F7', code: 'F7', keyCode: 118 },
  f8: { key: 'F8', code: 'F8', keyCode: 119 },
  f9: { key: 'F9', code: 'F9', keyCode: 120 },
  f10: { key: 'F10', code: 'F10', keyCode: 121 },
  f11: { key: 'F11', code: 'F11', keyCode: 122 },
  f12: { key: 'F12', code: 'F12', keyCode: 123 },
};

const PUNCTUATION_TABLE: Record<
  string,
  { code: string; keyCode: number; shifted?: boolean; unmodified?: string }
> = {
  '-': { code: 'Minus', keyCode: 189 },
  _: { code: 'Minus', keyCode: 189, shifted: true, unmodified: '-' },
  '=': { code: 'Equal', keyCode: 187 },
  '+': { code: 'Equal', keyCode: 187, shifted: true, unmodified: '=' },
  '[': { code: 'BracketLeft', keyCode: 219 },
  '{': { code: 'BracketLeft', keyCode: 219, shifted: true, unmodified: '[' },
  ']': { code: 'BracketRight', keyCode: 221 },
  '}': { code: 'BracketRight', keyCode: 221, shifted: true, unmodified: ']' },
  '\\': { code: 'Backslash', keyCode: 220 },
  '|': { code: 'Backslash', keyCode: 220, shifted: true, unmodified: '\\' },
  ';': { code: 'Semicolon', keyCode: 186 },
  ':': { code: 'Semicolon', keyCode: 186, shifted: true, unmodified: ';' },
  "'": { code: 'Quote', keyCode: 222 },
  '"': { code: 'Quote', keyCode: 222, shifted: true, unmodified: "'" },
  ',': { code: 'Comma', keyCode: 188 },
  '<': { code: 'Comma', keyCode: 188, shifted: true, unmodified: ',' },
  '.': { code: 'Period', keyCode: 190 },
  '>': { code: 'Period', keyCode: 190, shifted: true, unmodified: '.' },
  '/': { code: 'Slash', keyCode: 191 },
  '?': { code: 'Slash', keyCode: 191, shifted: true, unmodified: '/' },
  '`': { code: 'Backquote', keyCode: 192 },
  '~': { code: 'Backquote', keyCode: 192, shifted: true, unmodified: '`' },
  '!': { code: 'Digit1', keyCode: 49, shifted: true, unmodified: '1' },
  '@': { code: 'Digit2', keyCode: 50, shifted: true, unmodified: '2' },
  '#': { code: 'Digit3', keyCode: 51, shifted: true, unmodified: '3' },
  $: { code: 'Digit4', keyCode: 52, shifted: true, unmodified: '4' },
  '%': { code: 'Digit5', keyCode: 53, shifted: true, unmodified: '5' },
  '^': { code: 'Digit6', keyCode: 54, shifted: true, unmodified: '6' },
  '&': { code: 'Digit7', keyCode: 55, shifted: true, unmodified: '7' },
  '*': { code: 'Digit8', keyCode: 56, shifted: true, unmodified: '8' },
  '(': { code: 'Digit9', keyCode: 57, shifted: true, unmodified: '9' },
  ')': { code: 'Digit0', keyCode: 48, shifted: true, unmodified: '0' },
};

const VALID_SCROLL_DIRECTIONS = new Set<ScrollDirection>([
  'up',
  'down',
  'left',
  'right',
]);

/**
 * 将按键表达式（如 `Enter`、`Escape`、`Shift+Tab`、`Control+a`、`Meta+Shift+z`）
 * 解析为标准 CDP `Input.dispatchKeyEvent` 所需的 `code`、`keyCode`、修饰键位掩码与文本载荷。
 */
export function parseCdpKeyChord(rawKey: string): ParsedCdpKeyChord {
  const trimmed = rawKey === ' ' ? ' ' : rawKey.trim();
  if (!trimmed) {
    throw new Error('Key must not be empty');
  }

  let tokens: string[];
  if (trimmed === '+') {
    tokens = ['+'];
  } else if (trimmed === ' ') {
    tokens = [' '];
  } else {
    tokens = trimmed.split('+').filter((part, idx, arr) => {
      if (part.length > 0) return true;
      // Handle trailing "+" as literal Plus key (e.g. "Control++").
      return idx === arr.length - 1;
    });
    if (tokens.length > 1 && tokens.at(-1) === '') {
      tokens.pop();
      tokens[tokens.length - 1] = '+';
    }
  }

  let modifiers = 0;
  const modifierKeys: CdpModifierKeyDescriptor[] = [];
  const seenModBits = new Set<number>();
  const mainParts: string[] = [];

  for (let i = 0; i < tokens.length; i += 1) {
    const token = tokens[i] ?? '';
    const lower = token.trim().toLowerCase();
    const mod = MODIFIER_TABLE[lower];
    if (mod && i < tokens.length - 1) {
      if (!seenModBits.has(mod.bit)) {
        seenModBits.add(mod.bit);
        modifiers |= mod.bit;
        modifierKeys.push(mod);
      }
    } else {
      mainParts.push(token);
    }
  }

  const mainRaw = mainParts.join('+') || trimmed;
  const mainLower = mainRaw.toLowerCase();
  const hasNonShiftMod =
    (modifiers & (MODIFIER_CONTROL | MODIFIER_META | MODIFIER_ALT)) !== 0;

  // Standalone modifier key press (e.g. "Shift", "Control").
  const standaloneMod = MODIFIER_TABLE[mainLower];
  if (standaloneMod && mainParts.length === 1 && tokens.length === 1) {
    return {
      raw: trimmed,
      modifiers: standaloneMod.bit,
      modifierKeys: [],
      key: standaloneMod.key,
      code: standaloneMod.code,
      windowsVirtualKeyCode: standaloneMod.windowsVirtualKeyCode,
      nativeVirtualKeyCode: standaloneMod.windowsVirtualKeyCode,
      text: '',
      unmodifiedText: '',
    };
  }

  // Named non-character or special key.
  const named = NAMED_KEY_TABLE[mainLower];
  if (named) {
    const text = !hasNonShiftMod && named.text ? named.text : '';
    return {
      raw: trimmed,
      modifiers,
      modifierKeys,
      key: named.key,
      code: named.code,
      windowsVirtualKeyCode: named.keyCode,
      nativeVirtualKeyCode: named.keyCode,
      text,
      unmodifiedText: named.text ?? '',
    };
  }

  if (mainRaw === ' ') {
    return {
      raw: trimmed,
      modifiers,
      modifierKeys,
      key: ' ',
      code: 'Space',
      windowsVirtualKeyCode: 32,
      nativeVirtualKeyCode: 32,
      text: hasNonShiftMod ? '' : ' ',
      unmodifiedText: ' ',
    };
  }

  // Single ASCII letter a-z / A-Z.
  if (/^[a-zA-Z]$/.test(mainRaw)) {
    const upper = mainRaw.toUpperCase();
    const lower = mainRaw.toLowerCase();
    const isUpper = mainRaw === upper && mainRaw !== lower;
    if (isUpper && (modifiers & MODIFIER_SHIFT) === 0) {
      modifiers |= MODIFIER_SHIFT;
      const shiftDesc = MODIFIER_TABLE.shift;
      if (shiftDesc && !seenModBits.has(shiftDesc.bit)) {
        seenModBits.add(shiftDesc.bit);
        modifierKeys.push(shiftDesc);
      }
    }
    const effectiveShift = (modifiers & MODIFIER_SHIFT) !== 0;
    const keyChar = effectiveShift ? upper : lower;
    const keyCode = upper.charCodeAt(0);
    const commands = resolveEditingCommands(modifiers, lower);
    return {
      raw: trimmed,
      modifiers,
      modifierKeys,
      key: keyChar,
      code: `Key${upper}`,
      windowsVirtualKeyCode: keyCode,
      nativeVirtualKeyCode: keyCode,
      text: hasNonShiftMod ? '' : keyChar,
      unmodifiedText: lower,
      ...(commands ? { commands } : {}),
    };
  }

  // Single ASCII digit 0-9.
  if (/^[0-9]$/.test(mainRaw)) {
    const keyCode = mainRaw.charCodeAt(0);
    return {
      raw: trimmed,
      modifiers,
      modifierKeys,
      key: mainRaw,
      code: `Digit${mainRaw}`,
      windowsVirtualKeyCode: keyCode,
      nativeVirtualKeyCode: keyCode,
      text: hasNonShiftMod ? '' : mainRaw,
      unmodifiedText: mainRaw,
    };
  }

  // Punctuation / symbol.
  const punct = PUNCTUATION_TABLE[mainRaw];
  if (punct) {
    if (punct.shifted && (modifiers & MODIFIER_SHIFT) === 0) {
      modifiers |= MODIFIER_SHIFT;
      const shiftDesc = MODIFIER_TABLE.shift;
      if (shiftDesc && !seenModBits.has(shiftDesc.bit)) {
        seenModBits.add(shiftDesc.bit);
        modifierKeys.push(shiftDesc);
      }
    }
    return {
      raw: trimmed,
      modifiers,
      modifierKeys,
      key: mainRaw,
      code: punct.code,
      windowsVirtualKeyCode: punct.keyCode,
      nativeVirtualKeyCode: punct.keyCode,
      text: hasNonShiftMod ? '' : mainRaw,
      unmodifiedText: punct.unmodified ?? mainRaw,
    };
  }

  // Fallback for any other single character or DOM key token.
  const firstCodePoint = mainRaw.codePointAt(0);
  const isSingleChar =
    firstCodePoint !== undefined &&
    mainRaw.length === (firstCodePoint > 0xffff ? 2 : 1);
  return {
    raw: trimmed,
    modifiers,
    modifierKeys,
    key: mainRaw,
    code: mainRaw,
    windowsVirtualKeyCode: isSingleChar ? mainRaw.charCodeAt(0) : 0,
    nativeVirtualKeyCode: isSingleChar ? mainRaw.charCodeAt(0) : 0,
    text: isSingleChar && !hasNonShiftMod ? mainRaw : '',
    unmodifiedText: isSingleChar ? mainRaw : '',
  };
}

function formatUnknownValue(val: unknown): string {
  if (typeof val === 'string') return val;
  if (
    typeof val === 'number' ||
    typeof val === 'boolean' ||
    typeof val === 'bigint'
  ) {
    return String(val);
  }
  if (
    typeof val === 'symbol' ||
    typeof val === 'function' ||
    val === undefined
  ) {
    return '';
  }
  try {
    return JSON.stringify(val);
  } catch {
    return '';
  }
}

function resolveEditingCommands(
  modifiers: number,
  lowerKey: string,
): string[] | undefined {
  const isPrimaryAccel =
    (modifiers & (MODIFIER_CONTROL | MODIFIER_META)) !== 0 &&
    (modifiers & MODIFIER_ALT) === 0;
  if (!isPrimaryAccel) return undefined;
  const shifted = (modifiers & MODIFIER_SHIFT) !== 0;
  if (!shifted && lowerKey === 'a') return ['selectAll'];
  if (!shifted && lowerKey === 'c') return ['copy'];
  if (!shifted && lowerKey === 'x') return ['cut'];
  if (!shifted && lowerKey === 'v') return ['paste'];
  if (!shifted && lowerKey === 'z') return ['undo'];
  if ((shifted && lowerKey === 'z') || (!shifted && lowerKey === 'y')) {
    return ['redo'];
  }
  return undefined;
}

/**
 * 统一解析 `scroll` 动作的方向与像素偏移量：
 * 优先读取 `extra_args.direction` / `extra_args.amount`，同时兼容 `value`（如 `"up"`、`"600"`、`"-250"`、`"left 300"`）。
 */
export function parseScrollParams(
  params: Record<string, unknown>,
): ParsedScrollParams {
  const extra =
    params.extra_args &&
    typeof params.extra_args === 'object' &&
    !Array.isArray(params.extra_args)
      ? (params.extra_args as Record<string, unknown>)
      : null;

  let rawDir =
    typeof extra?.direction === 'string'
      ? extra.direction.trim().toLowerCase()
      : '';
  let amount =
    typeof extra?.amount === 'number' &&
    Number.isFinite(extra.amount) &&
    extra.amount > 0
      ? Math.round(extra.amount)
      : 0;

  if (typeof params.value === 'string' && params.value.trim().length > 0) {
    const parts = params.value.trim().split(/\s+/);
    if (parts.length === 1) {
      const token = parts[0] ?? '';
      if (/^-?\d+$/.test(token)) {
        const parsed = Number.parseInt(token, 10);
        if (parsed < 0) {
          if (!rawDir) rawDir = 'up';
          if (amount === 0) amount = Math.abs(parsed);
        } else if (parsed > 0 && amount === 0) {
          amount = parsed;
        }
      } else if (!rawDir) {
        rawDir = token.toLowerCase();
      }
    } else if (parts.length === 2) {
      const dirPart = (parts[0] ?? '').toLowerCase();
      const amtPart = parts[1] ?? '';
      if (!rawDir) rawDir = dirPart;
      if (!/^\d+$/.test(amtPart) || Number.parseInt(amtPart, 10) <= 0) {
        return {
          ok: false,
          errorCode: 'INVALID_PARAMS',
          errorMessage: `Invalid scroll amount "${amtPart}"; expected a positive integer pixel value`,
        };
      }
      if (amount === 0) {
        amount = Number.parseInt(amtPart, 10);
      }
    } else {
      return {
        ok: false,
        errorCode: 'INVALID_PARAMS',
        errorMessage: `Invalid scroll value "${params.value}"; expected direction, pixels, or "<direction> <pixels>"`,
      };
    }
  }

  const direction = (rawDir || 'down') as ScrollDirection;
  if (!VALID_SCROLL_DIRECTIONS.has(direction)) {
    return {
      ok: false,
      errorCode: 'INVALID_PARAMS',
      errorMessage: `Unsupported scroll direction "${rawDir}"; expected one of up, down, left, right`,
    };
  }
  const effectiveAmount = amount > 0 ? amount : 400;
  let deltaX = 0;
  let deltaY = 0;
  if (direction === 'up') deltaY = -effectiveAmount;
  else if (direction === 'down') deltaY = effectiveAmount;
  else if (direction === 'left') deltaX = -effectiveAmount;
  else deltaX = effectiveAmount;

  return {
    ok: true,
    direction,
    amount: effectiveAmount,
    deltaX,
    deltaY,
  };
}

/**
 * 解析 `upload` 动作的文件路径载荷（支持单个文件路径或 JSON 字符串数组用于多文件上传）。
 */
export function parseUploadFilePaths(rawValue: string | undefined): string[] {
  if (!rawValue || !rawValue.trim()) {
    return [];
  }
  const trimmed = rawValue.trim();
  if (trimmed.startsWith('[')) {
    let parsed: unknown;
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      throw new Error(
        'Upload value looks like a JSON array but could not be parsed',
      );
    }
    if (!Array.isArray(parsed) || parsed.length === 0) {
      throw new Error('Upload JSON array must contain at least one file path');
    }
    const paths: string[] = [];
    for (const item of parsed) {
      if (typeof item !== 'string' || !item.trim()) {
        throw new Error(
          'Every entry in upload file array must be a non-empty path string',
        );
      }
      paths.push(item.trim());
    }
    return paths;
  }
  return [trimmed];
}

/** 从 CDP `Runtime.exceptionDetails` 提取简洁可读的首行异常描述。 */
export function extractCdpExceptionMessage(exceptionDetails: unknown): string {
  if (!exceptionDetails || typeof exceptionDetails !== 'object') {
    return 'Uncaught JavaScript exception';
  }
  const details = exceptionDetails as {
    text?: unknown;
    exception?: {
      description?: unknown;
      value?: unknown;
      className?: unknown;
    };
  };
  const exc = details.exception;
  if (exc && typeof exc === 'object') {
    if (typeof exc.description === 'string' && exc.description.trim()) {
      const firstLine = exc.description
        .split(/\r?\n/)
        .map((line) => line.trim())
        .find(Boolean);
      if (firstLine) return firstLine;
    }
    if (exc.value !== undefined && exc.value !== null) {
      const valStr = formatUnknownValue(exc.value).trim();
      if (valStr) {
        if (
          typeof exc.className === 'string' &&
          exc.className.trim() &&
          !valStr.includes(exc.className)
        ) {
          return `${exc.className}: ${valStr}`;
        }
        return valStr;
      }
    }
  }
  if (typeof details.text === 'string' && details.text.trim()) {
    return details.text.trim();
  }
  return 'Uncaught JavaScript exception';
}

/** 将 CDP `Runtime.consoleAPICalled` 参数列表拼接为可读文本。 */
export function formatCdpConsoleArgs(rawArgs: unknown): string {
  if (!Array.isArray(rawArgs)) return '';
  const parts: string[] = [];
  for (const item of rawArgs) {
    if (!item || typeof item !== 'object') continue;
    const arg = item as { description?: unknown; value?: unknown };
    if (typeof arg.description === 'string' && arg.description.trim()) {
      parts.push(arg.description.trim());
    } else if (arg.value !== undefined && arg.value !== null) {
      const formatted = formatUnknownValue(arg.value);
      if (formatted) parts.push(formatted);
    }
  }
  return parts.join(' ').trim();
}
