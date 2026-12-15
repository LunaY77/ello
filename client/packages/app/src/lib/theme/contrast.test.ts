import { describe, expect, it } from 'vitest';

import css from '@/index.css?raw';

/** `selector { --name: #hex; … }` 中的 hex 颜色 token。 */
function tokens(selector: string): Record<string, string> {
  const start = css.indexOf(`${selector} {`);
  const block = css.slice(start, css.indexOf('}', start));
  return Object.fromEntries(
    [...block.matchAll(/--([a-z0-9-]+):\s*(#[0-9a-f]{6})\s*;/gi)].flatMap(
      (match) => (match[1] && match[2] ? [[match[1], match[2]] as const] : []),
    ),
  );
}

function luminance(hex: string): number {
  const channel = (index: number) => {
    const value = parseInt(hex.slice(1 + index * 2, 3 + index * 2), 16) / 255;
    return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * channel(0) + 0.7152 * channel(1) + 0.0722 * channel(2);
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
