import { describe, expect, it } from 'vitest';

// 颜色只来自 index.css 的 token；组件里出现颜色字面量视为缺陷。shadcn 组件（components/ui）除外。
const sources = import.meta.glob<string>(
  [
    '/src/**/*.tsx',
    '!/src/components/ui/**',
    '!/src/**/*.test.tsx',
    '!/src/**/*.stories.tsx',
  ],
  {
    eager: true,
    query: '?raw',
    import: 'default',
  },
);

const HEX_LITERAL_RE = /#[0-9a-f]{3,8}\b(?![-\w])/i;
const COLOR_FN_RE = /\b(rgb|rgba|oklch|hsl)\(/;

describe('color literals', () => {
  it('uses design tokens only across all non-UI component sources', () => {
    const entries = Object.entries(sources);
    expect(entries.length).toBeGreaterThan(0);

    const violations: string[] = [];
    for (const [path, text] of entries) {
      if (!text) {
        violations.push(`${path}: missing source`);
        continue;
      }
      const hexMatch = text.match(HEX_LITERAL_RE);
      if (hexMatch) {
        violations.push(`${path}: hex color literal "${hexMatch[0]}"`);
      }
      const fnMatch = text.match(COLOR_FN_RE);
      if (fnMatch) {
        violations.push(`${path}: color function literal "${fnMatch[0]}"`);
      }
    }

    expect(
      violations,
      violations.length > 0
        ? `Color literal violations (${violations.length}):\n${violations.join('\n')}`
        : undefined,
    ).toEqual([]);
  });
});
