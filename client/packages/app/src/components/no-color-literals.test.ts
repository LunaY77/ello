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

describe('color literals', () => {
  it.each(Object.keys(sources))('%s uses tokens only', (path) => {
    const text = sources[path];
    if (!text) throw new Error(`missing source for ${path}`);
    expect(text).not.toMatch(/#[0-9a-f]{3,8}\b(?![-\w])/i);
    expect(text).not.toMatch(/\b(rgb|rgba|oklch|hsl)\(/);
  });
});
