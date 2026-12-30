import { describe, expect, it } from 'vitest';

import { BOT_AVATAR_PRESETS } from '@/components/bot-avatar/avatar-presets';
import css from '@/index.css?raw';

const HEX_COLOR_RE = /^#[0-9a-f]{6}$/i;
const OKLCH_FN_RE = /^oklch\(\s*([^)]+)\s*\)$/i;
const COLOR_MIX_SRGB_RE = /^color-mix\(\s*in\s+srgb\s*,([\s\S]+)\)$/i;

/** 提取指定选择器顶层块中的全部 CSS 自定义属性（剥离注释并折叠换行空白）。 */
function rawTokens(selector: string): Record<string, string> {
  const start = css.indexOf(`${selector} {`);
  if (start < 0) return {};
  const end = css.indexOf('}', start);
  const block = css.slice(start, end).replace(/\/\*[\s\S]*?\*\//g, '');
  return Object.fromEntries(
    [...block.matchAll(/--([a-z0-9-]+):\s*([^;]+);/gi)].flatMap((match) =>
      match[1] && match[2]
        ? [[match[1], match[2].replace(/\s+/g, ' ').trim()] as const]
        : [],
    ),
  );
}

/** 保持兼容：提取 `selector { --name: #hex; … }` 中的 6 位 hex 颜色 token。 */
function tokens(selector: string): Record<string, string> {
  return Object.fromEntries(
    Object.entries(rawTokens(selector)).filter(([, value]) =>
      HEX_COLOR_RE.test(value),
    ),
  );
}

/** 查找匹配括号右边界索引，用于无正则嵌套风险地解析 `var(...)` 与 `calc(...)`。 */
function findMatchingParen(input: string, openIndex: number): number {
  let depth = 0;
  for (let i = openIndex; i < input.length; i += 1) {
    const ch = input[i];
    if (ch === '(') depth += 1;
    else if (ch === ')') {
      depth -= 1;
      if (depth === 0) return i;
    }
  }
  throw new Error(`Unclosed parenthesis in CSS expression: ${input}`);
}

/** 按顶层逗号拆分 `var(--name, fallback)` 参数，保留嵌套函数内部逗号。 */
function splitVarArgs(inner: string): [string, string | undefined] {
  let depth = 0;
  for (let i = 0; i < inner.length; i += 1) {
    const ch = inner[i];
    if (ch === '(') depth += 1;
    else if (ch === ')') depth -= 1;
    else if (ch === ',' && depth === 0) {
      return [inner.slice(0, i).trim(), inner.slice(i + 1).trim()];
    }
  }
  return [inner.trim(), undefined];
}

/** 递归展开 CSS `var(--token, fallback)` 引用。 */
function resolveCssVars(
  expr: string,
  lookup: (name: string) => string | undefined,
  depth = 0,
): string {
  if (depth > 16) {
    throw new Error(`CSS var() resolution depth exceeded: ${expr}`);
  }
  let result = '';
  let cursor = 0;
  while (cursor < expr.length) {
    const idx = expr.indexOf('var(', cursor);
    if (idx < 0) {
      result += expr.slice(cursor);
      break;
    }
    result += expr.slice(cursor, idx);
    const closeIdx = findMatchingParen(expr, idx + 3);
    const [rawName, fallback] = splitVarArgs(expr.slice(idx + 4, closeIdx));
    const tokenName = rawName.startsWith('--') ? rawName.slice(2) : rawName;
    const resolved = lookup(tokenName) ?? fallback;
    if (resolved === undefined) {
      throw new Error(`Unresolved CSS variable: ${rawName}`);
    }
    result += resolveCssVars(resolved, lookup, depth + 1);
    cursor = closeIdx + 1;
  }
  return result;
}

/** 安全的递归下降四则算术求值器，用于解析 CSS `calc(...)` 数值表达式。 */
function evaluateArithmetic(input: string): number {
  let pos = 0;
  const skipWs = () => {
    while (pos < input.length && /\s/.test(input[pos] ?? '')) {
      pos += 1;
    }
  };

  const parseExpression = (): number => {
    let value = parseTerm();
    for (;;) {
      skipWs();
      const ch = input[pos];
      if (ch === '+') {
        pos += 1;
        value += parseTerm();
      } else if (ch === '-') {
        pos += 1;
        value -= parseTerm();
      } else {
        break;
      }
    }
    return value;
  };

  const parseTerm = (): number => {
    let value = parseFactor();
    for (;;) {
      skipWs();
      const ch = input[pos];
      if (ch === '*') {
        pos += 1;
        value *= parseFactor();
      } else if (ch === '/') {
        pos += 1;
        const divisor = parseFactor();
        if (divisor === 0) {
          throw new Error(`Division by zero in calc(): ${input}`);
        }
        value /= divisor;
      } else {
        break;
      }
    }
    return value;
  };

  const parseFactor = (): number => {
    skipWs();
    const ch = input[pos];
    if (ch === '+') {
      pos += 1;
      return parseFactor();
    }
    if (ch === '-') {
      pos += 1;
      return -parseFactor();
    }
    if (ch === '(') {
      pos += 1;
      const inner = parseExpression();
      skipWs();
      if (input[pos] !== ')') {
        throw new Error(`Expected ')' in calc(): ${input}`);
      }
      pos += 1;
      return inner;
    }
    const match = /^(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?/i.exec(
      input.slice(pos),
    );
    if (!match) {
      throw new Error(`Unexpected token in calc() at ${pos}: ${input}`);
    }
    pos += match[0].length;
    return Number(match[0]);
  };

  const value = parseExpression();
  skipWs();
  if (pos !== input.length) {
    throw new Error(`Trailing characters in calc(): ${input.slice(pos)}`);
  }
  return value;
}

/** 从内到外求值表达式中的所有 `calc(...)` 片段。 */
function resolveCssCalcs(expr: string): string {
  let current = expr;
  for (;;) {
    const idx = current.lastIndexOf('calc(');
    if (idx < 0) return current;
    const closeIdx = findMatchingParen(current, idx + 4);
    const evaluated = evaluateArithmetic(current.slice(idx + 5, closeIdx));
    current = `${current.slice(0, idx)}${evaluated}${current.slice(closeIdx + 1)}`;
  }
}

/** 解析主题选择器下任意 token（先展开 `var()` 与 `calc()`，支持覆写 `--bot-hue` / `--bot-chroma` 等变量）。 */
function resolveThemeToken(
  selector: ':root' | '.dark',
  name: string,
  overrides: Record<string, string | number> = {},
): string {
  const rootMap = rawTokens(':root');
  const themeMap = selector === ':root' ? rootMap : rawTokens(selector);
  const lookup = (tokenName: string): string | undefined => {
    const override = overrides[tokenName];
    if (override !== undefined) return String(override);
    return themeMap[tokenName] ?? rootMap[tokenName];
  };
  const raw = lookup(name);
  if (raw === undefined) {
    throw new Error(`Missing token --${name} in ${selector}`);
  }
  const expanded = resolveCssVars(raw, lookup);
  return resolveCssCalcs(expanded).replace(/\s+/g, ' ').trim();
}

function clamp01(value: number): number {
  return Math.max(0, Math.min(1, value));
}

function parseOklchLightness(raw: string): number {
  if (raw === 'none') return 0;
  if (raw.endsWith('%')) {
    return Number(raw.slice(0, -1)) / 100;
  }
  return Number(raw);
}

function parseOklchChroma(raw: string): number {
  if (raw === 'none') return 0;
  if (raw.endsWith('%')) {
    // CSS Color 4: oklch chroma 100% = 0.4
    return (Number(raw.slice(0, -1)) / 100) * 0.4;
  }
  return Number(raw);
}

function parseOklchHueDeg(raw: string): number {
  if (raw === 'none') return 0;
  if (raw.endsWith('deg')) return Number(raw.slice(0, -3));
  if (raw.endsWith('rad')) return (Number(raw.slice(0, -3)) * 180) / Math.PI;
  if (raw.endsWith('grad')) return Number(raw.slice(0, -4)) * 0.9;
  if (raw.endsWith('turn')) return Number(raw.slice(0, -4)) * 360;
  return Number(raw);
}

/**
 * 解析 `oklch(L C H [/ alpha])` 并按 CSS Color 4 管线换算为 linear sRGB：
 * - 按 CSS Color 4 钳制 `L` 至 `[0, 1]`、`C = Math.max(0, C)`；
 * - 显式拒绝非 `1` / `100%` 的 `/ alpha` 半透明色，避免未经合成假通过对比度校验；
 * - `oklch(L C H)` → OKLab `(L, a, b)` → LMS³ → linear sRGB（钳位到 sRGB 显示色域 `[0, 1]`）。
 */
function oklchToLinearSrgb(color: string): [number, number, number] {
  const match = OKLCH_FN_RE.exec(color.trim());
  if (!match?.[1]) {
    throw new Error(`Invalid oklch() color: ${color}`);
  }
  const slashSegments = match[1].split('/');
  if (slashSegments.length > 2) {
    throw new Error(`Invalid alpha syntax in oklch(): ${color}`);
  }
  if (slashSegments.length === 2) {
    const rawAlpha = slashSegments[1]?.trim() ?? '';
    const alpha = rawAlpha.endsWith('%')
      ? Number(rawAlpha.slice(0, -1)) / 100
      : Number(rawAlpha);
    if (!rawAlpha || !Number.isFinite(alpha) || alpha !== 1) {
      throw new Error(
        `Translucent oklch() color cannot pass contrast check without compositing: ${color}`,
      );
    }
  }

  const channelPart = slashSegments[0]?.trim() ?? '';
  const parts = channelPart.split(/\s+/);
  if (parts.length !== 3) {
    throw new Error(`Expected 3 channels in oklch(): ${color}`);
  }

  const rawL = parseOklchLightness(parts[0] ?? '');
  const rawC = parseOklchChroma(parts[1] ?? '');
  const H = parseOklchHueDeg(parts[2] ?? '');
  if (!Number.isFinite(rawL) || !Number.isFinite(rawC) || !Number.isFinite(H)) {
    throw new Error(`Non-finite oklch() channel in: ${color}`);
  }

  const L = clamp01(rawL);
  const C = Math.max(0, rawC);

  const hRad = (H * Math.PI) / 180;
  const a = C * Math.cos(hRad);
  const b = C * Math.sin(hRad);

  // OKLab -> cube-root LMS
  const lCbrt = L + 0.3963377774 * a + 0.2158037573 * b;
  const mCbrt = L - 0.1055613458 * a - 0.0638541728 * b;
  const sCbrt = L - 0.0894841775 * a - 1.291485548 * b;

  // LMS -> linear sRGB
  const l = lCbrt * lCbrt * lCbrt;
  const m = mCbrt * mCbrt * mCbrt;
  const s = sCbrt * sCbrt * sCbrt;

  const r = 4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s;
  const g = -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s;
  const bLin = -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s;

  return [clamp01(r), clamp01(g), clamp01(bLin)];
}

function srgbChannelToLinear(value: number): number {
  return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
}

function hexToSrgb(hex: string): [number, number, number] {
  return [
    parseInt(hex.slice(1, 3), 16) / 255,
    parseInt(hex.slice(3, 5), 16) / 255,
    parseInt(hex.slice(5, 7), 16) / 255,
  ];
}

/** 解析 `color-mix(in srgb, #hex p%, #hex)` 为 sRGB 三通道（用于校验 `--paper-inset`）。 */
function parseColorMixSrgb(color: string): [number, number, number] {
  const match = COLOR_MIX_SRGB_RE.exec(color.trim());
  if (!match?.[1]) {
    throw new Error(`Invalid color-mix(in srgb, ...) expression: ${color}`);
  }
  const [firstRaw, secondRaw] = splitVarArgs(match[1]);
  if (!secondRaw) {
    throw new Error(`Expected two color stops in color-mix(): ${color}`);
  }
  const parseStop = (stop: string): { hex: string; weight?: number } => {
    const tokensInStop = stop.trim().split(/\s+/);
    const hex = tokensInStop.find((item) => HEX_COLOR_RE.test(item));
    const pct = tokensInStop.find((item) => item.endsWith('%'));
    if (!hex) {
      throw new Error(`Unsupported color stop in color-mix(): ${stop}`);
    }
    return {
      hex,
      weight: pct ? Number(pct.slice(0, -1)) / 100 : undefined,
    };
  };
  const s1 = parseStop(firstRaw);
  const s2 = parseStop(secondRaw);
  let w1 = s1.weight;
  let w2 = s2.weight;
  if (w1 === undefined && w2 === undefined) {
    w1 = 0.5;
    w2 = 0.5;
  } else if (w1 === undefined && w2 !== undefined) {
    w1 = 1 - w2;
  } else if (w1 !== undefined && w2 === undefined) {
    w2 = 1 - w1;
  }
  if (w1 === undefined || w2 === undefined || w1 + w2 <= 0) {
    throw new Error(`Invalid weights in color-mix(): ${color}`);
  }
  const total = w1 + w2;
  const [r1, g1, b1] = hexToSrgb(s1.hex);
  const [r2, g2, b2] = hexToSrgb(s2.hex);
  return [
    clamp01((r1 * w1 + r2 * w2) / total),
    clamp01((g1 * w1 + g2 * w2) / total),
    clamp01((b1 * w1 + b2 * w2) / total),
  ];
}

/** 计算 `#rrggbb`、`oklch(L C H)` 或 `color-mix(in srgb, ...)` 的 WCAG 2.x 相对亮度。 */
function luminance(color: string): number {
  const trimmed = color.trim();
  if (HEX_COLOR_RE.test(trimmed)) {
    const [r, g, b] = hexToSrgb(trimmed);
    return (
      0.2126 * srgbChannelToLinear(r) +
      0.7152 * srgbChannelToLinear(g) +
      0.0722 * srgbChannelToLinear(b)
    );
  }
  if (OKLCH_FN_RE.test(trimmed)) {
    const [r, g, b] = oklchToLinearSrgb(trimmed);
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  }
  if (COLOR_MIX_SRGB_RE.test(trimmed)) {
    const [r, g, b] = parseColorMixSrgb(trimmed);
    return (
      0.2126 * srgbChannelToLinear(r) +
      0.7152 * srgbChannelToLinear(g) +
      0.0722 * srgbChannelToLinear(b)
    );
  }
  throw new Error(`Unsupported color format: ${color}`);
}

function ratio(a: string, b: string): number {
  const [light, dark] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [
    number,
    number,
  ];
  return (light + 0.05) / (dark + 0.05);
}

const TEXT = [
  'foreground',
  'muted-foreground',
  'link',
  'destructive',
  'success',
  'warning',
];
const SURFACES = ['background', 'sidebar', 'muted', 'accent', 'card'];
const PAIRS: [string, string, number][] = [
  ...TEXT.flatMap((text) =>
    SURFACES.map((surface): [string, string, number] => [text, surface, 4.5]),
  ),
  ['primary-foreground', 'primary', 4.5],
  ['destructive-foreground', 'destructive', 4.5],
  ['diff-add-fg', 'diff-add-bg', 4.5],
  ['diff-del-fg', 'diff-del-bg', 4.5],
  ...['diff-add-bg', 'diff-del-bg', 'diff-add-word', 'diff-del-word'].map(
    (surface): [string, string, number] => ['foreground', surface, 4.5],
  ),
  ...['input', 'ring'].flatMap((edge) =>
    ['background', 'card', 'sidebar'].map(
      (surface): [string, string, number] => [edge, surface, 3],
    ),
  ),
];

/**
 * 12 种代表色相（覆盖 0..360° 全色轮，色度 0.35..1.3）：
 * - 前 9 项直接来自 9 枚预设 Bot 头像的人工校准色相与色度；
 * - 补充 3 项（115° 橄榄绿、150° 翡翠绿、335° 莓果洋红）补齐预设间色轮空隙。
 */
const REPRESENTATIVE_FLOOR_HUES: readonly {
  label: string;
  hue: number;
  chroma: number;
}[] = [
  ...BOT_AVATAR_PRESETS.map((preset) => ({
    label: `preset:${preset.id}`,
    hue: preset.hue,
    chroma: preset.chroma,
  })),
  { label: 'extra:chartreuse', hue: 115, chroma: 0.95 },
  { label: 'extra:emerald', hue: 150, chroma: 1.15 },
  { label: 'extra:magenta', hue: 335, chroma: 1.25 },
];

describe('token contrast & security-surface palette', () => {
  it.each([':root', '.dark'])(
    'meets WCAG contrast ratios for all token pairs in %s',
    (selector) => {
      const palette = tokens(selector);
      const violations: string[] = [];
      for (const [front, back, minimum] of PAIRS) {
        const fg = palette[front];
        const bg = palette[back];
        if (!fg || !bg) {
          violations.push(
            `${selector}: missing palette token (${front}=${fg ?? 'undefined'}, ${back}=${bg ?? 'undefined'})`,
          );
          continue;
        }
        const actual = ratio(fg, bg);
        if (actual < minimum) {
          violations.push(
            `${selector}: --${front} (${fg}) on --${back} (${bg}) ratio ${actual.toFixed(2)} < ${minimum}`,
          );
        }
      }

      expect(
        violations,
        violations.length > 0
          ? `Contrast violations in ${selector} (${violations.length}):\n${violations.join('\n')}`
          : undefined,
      ).toEqual([]);
    },
  );

  it('parses oklch(L C H) into accurate WCAG relative luminance', () => {
    expect(luminance('oklch(0 0 0)')).toBeCloseTo(0, 5);
    expect(luminance('oklch(1 0 0)')).toBeCloseTo(1, 5);
    expect(luminance('oklch(100% 0 260deg)')).toBeCloseTo(1, 5);
    // sRGB 三原色对应的 OKLCH 标准参考点
    expect(luminance('oklch(0.627955 0.257683 29.233885)')).toBeCloseTo(
      0.2126,
      3,
    );
    expect(luminance('oklch(0.86644 0.294827 142.4953)')).toBeCloseTo(
      0.7152,
      3,
    );
    expect(luminance('oklch(0.452014 0.313214 264.052)')).toBeCloseTo(
      0.0722,
      3,
    );
    // 支持 turn / rad 角度单位
    expect(luminance('oklch(0.935 0.01 0.5turn)')).toBeCloseTo(
      luminance('oklch(0.935 0.01 180deg)'),
      6,
    );
    expect(ratio('oklch(1 0 0)', 'oklch(0 0 0)')).toBeCloseTo(21, 3);

    // CSS Color 4 边界钳制：L 钳制至 [0, 1]，C 下界钳制为 >= 0
    expect(luminance('oklch(1.35 0 0)')).toBeCloseTo(1, 5);
    expect(luminance('oklch(-0.2 0 0)')).toBeCloseTo(0, 5);
    expect(luminance('oklch(0.6 -0.15 240)')).toBeCloseTo(
      luminance('oklch(0.6 0 240)'),
      6,
    );

    // 显式拒绝半透明 / alpha，仅放行完全不透明（1 / 100%）
    expect(luminance('oklch(0.935 0 260 / 1)')).toBeCloseTo(
      luminance('oklch(0.935 0 260)'),
      6,
    );
    expect(luminance('oklch(0.935 0 260 / 100%)')).toBeCloseTo(
      luminance('oklch(0.935 0 260)'),
      6,
    );
    expect(() => luminance('oklch(0.935 0 260 / 0.5)')).toThrow(/Translucent/);
    expect(() => luminance('oklch(0.935 0 260 / 50%)')).toThrow(/Translucent/);
    expect(() => luminance('oklch(0.935 0 260 / 0)')).toThrow(/Translucent/);
    expect(() => luminance('oklch(0.935 0 260 / none)')).toThrow(/Translucent/);

    // calc() 科学计数法支持（含嵌套表达式产出 e 记法）
    expect(evaluateArithmetic('1e-7 * 1e7')).toBeCloseTo(1, 6);
    expect(evaluateArithmetic('1.5e+2 + 5e-1')).toBeCloseTo(150.5, 6);
    expect(resolveCssCalcs('oklch(0.935 calc(1e-7 * 1e5) 260)')).toBe(
      'oklch(0.935 0.01 260)',
    );
  });

  it('defines ascending 5-tier z-index layers, integer type/radius tokens, and neutral paper-ink / obsidian-graphite floor/paper tokens in index.css', () => {
    const root = rawTokens(':root');
    const dark = rawTokens('.dark');
    const subtreeLight = rawTokens('[data-bot-floor]');
    const subtreeDark = rawTokens('.dark[data-bot-floor]');
    expect(css).toContain('.dark [data-bot-floor]');

    const zSidebar = Number(root['z-sidebar']);
    const zFloatingRail = Number(root['z-floating-rail']);
    const zDeck = Number(root['z-deck']);
    const zOverlay = Number(root['z-overlay']);
    const zToast = Number(root['z-toast']);
    expect(Number.isInteger(zSidebar)).toBe(true);
    expect(Number.isInteger(zFloatingRail)).toBe(true);
    expect(Number.isInteger(zDeck)).toBe(true);
    expect(Number.isInteger(zOverlay)).toBe(true);
    expect(Number.isInteger(zToast)).toBe(true);
    expect(zFloatingRail).toBe(28);
    expect(zSidebar).toBeLessThan(zFloatingRail);
    expect(zFloatingRail).toBeLessThan(zDeck);
    expect(zDeck).toBeLessThan(zOverlay);
    expect(zOverlay).toBeLessThan(zToast);
    // 与现有 Radix 浮层（z-50）对齐，避免破坏既有弹窗层级
    expect(zOverlay).toBeGreaterThanOrEqual(50);

    // 5 档整像素字号与 4 档圆角 Token
    expect(root['fs-2xs']).toBe('11px');
    expect(root['fs-xs']).toBe('12px');
    expect(root['fs-sm']).toBe('13px');
    expect(root['fs-base']).toBe('14px');
    expect(root['fs-lg']).toBe('16px');
    expect(root['r-0']).toBe('0px');
    expect(root['r-sm']).toBe('6px');
    expect(root['r-md']).toBe('10px');
    expect(root['r-full']).toBe('9999px');
    expect(root['radius-paper']).toBe('10px');
    expect(root['radius-deck']).toBe('10px');

    // Light 温暖亚麻底架 × Dark 纯黑曜石墨（暗色彻底停用 --bot-hue 染色）
    expect(root['bot-hue']).toBe('260');
    expect(root['bot-chroma']).toBe('0');
    expect(root.floor).toBe('#f3f1ed');
    expect(root.sidebar).toBe('#f3f1ed');
    expect(root.paper).toBe('#ffffff');
    expect(root['paper-inset']).toBe('#f7f6f3');
    expect(dark.floor).toBe('#111215');
    expect(dark.sidebar).toBe('#111215');
    expect(dark.paper).toBe('#16181d');
    expect(dark['paper-inset']).toBe('#121419');
    expect(dark.card).toBe('#1a1d24');
    expect(dark.popover).toBe('#1d2027');
    expect(dark.border).toBe('#2a2e38');
    expect(dark.foreground).toBe('#eceef3');
    expect(css).toContain('--color-paper-inset: var(--paper-inset);');
    expect(root['paper-lift']).toBeTruthy();
    expect(dark['paper-lift']).toBeTruthy();
    expect(resolveThemeToken(':root', 'floor')).toBe('#f3f1ed');
    expect(resolveThemeToken('.dark', 'floor')).toBe('#111215');
    // 暗色模式下无论 --bot-hue / --bot-chroma 如何变化，--floor 恒定为纯黑曜石墨
    expect(
      resolveThemeToken('.dark', 'floor', { 'bot-hue': 12, 'bot-chroma': 1.2 }),
    ).toBe('#111215');
    expect(subtreeLight.floor).toBe(root.floor);
    expect(subtreeDark.floor).toBe(dark.floor);

    // 全局行内 code 整词换行保护与表单控件继承字号
    expect(css).toMatch(
      /button,\s*input,\s*select,\s*textarea\s*\{[\s\S]*font-size:\s*inherit;/,
    );
    expect(css).toMatch(
      /:not\(pre\)\s*>\s*code\s*\{[\s\S]*word-break:\s*normal;[\s\S]*overflow-wrap:\s*break-word;/,
    );
  });

  it.each([':root', '.dark'] as const)(
    'meets WCAG AA (>= 4.5:1) for --floor across 12 representative hues + neutral default in %s',
    (selector) => {
      expect(REPRESENTATIVE_FLOOR_HUES).toHaveLength(12);
      const samples = [
        { label: 'neutral:default', hue: 260, chroma: 0 },
        ...REPRESENTATIVE_FLOOR_HUES,
      ];
      const palette = tokens(selector);
      const violations: string[] = [];

      for (const sample of samples) {
        const floorColor = resolveThemeToken(selector, 'floor', {
          'bot-hue': sample.hue,
          'bot-chroma': sample.chroma,
        });
        for (const textToken of TEXT) {
          const fg = palette[textToken];
          if (!fg) {
            violations.push(`${selector}: missing text token --${textToken}`);
            continue;
          }
          const actual = ratio(fg, floorColor);
          if (actual < 4.5) {
            violations.push(
              `${selector} [${sample.label} H=${sample.hue} C=${sample.chroma}]: --${textToken} (${fg}) on --floor (${floorColor}) ratio ${actual.toFixed(2)} < 4.5`,
            );
          }
        }
      }

      expect(
        violations,
        violations.length > 0
          ? `Floor contrast violations in ${selector} (${violations.length}):\n${violations.join('\n')}`
          : undefined,
      ).toEqual([]);
    },
  );

  it.each([':root', '.dark'] as const)(
    'meets WCAG AA (>= 4.5:1) for --paper, --paper-inset, and --popover against foreground, muted, link, and status text in %s',
    (selector) => {
      const palette = tokens(selector);
      const surfaces = [
        ['paper', resolveThemeToken(selector, 'paper')],
        ['paper-inset', resolveThemeToken(selector, 'paper-inset')],
        ['popover', resolveThemeToken(selector, 'popover')],
      ] as const;
      const violations: string[] = [];

      for (const [surfaceName, surfaceColor] of surfaces) {
        for (const textToken of TEXT) {
          const fg = palette[textToken];
          if (!fg) {
            violations.push(`${selector}: missing text token --${textToken}`);
            continue;
          }
          const actual = ratio(fg, surfaceColor);
          if (actual < 4.5) {
            violations.push(
              `${selector}: --${textToken} (${fg}) on --${surfaceName} (${surfaceColor}) ratio ${actual.toFixed(2)} < 4.5`,
            );
          }
        }
      }

      expect(
        violations,
        violations.length > 0
          ? `Paper contrast violations in ${selector} (${violations.length}):\n${violations.join('\n')}`
          : undefined,
      ).toEqual([]);
    },
  );

  it('keeps .security-surface inside @layer components with neutral tokens remapping host semantics', () => {
    expect(css).toMatch(/@layer components\s*\{[\s\S]*\.security-surface\s*\{/);
    expect(css).toContain('--sec-code-bg:');
    expect(css).toContain('--sec-option-bg:');
    expect(css).toContain('--sec-selected-ring:');
    expect(css).toContain('--sec-dot-amber:');
    expect(css).toContain('--sec-shadow:');
    expect(css).toContain('--muted-foreground: var(--sec-muted);');
    expect(css).toContain('--warning: var(--sec-warning);');
    expect(css).toContain('--background: var(--sec-bg);');
  });
});
