import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

const SRC_ROOT = resolve(__dirname, '..');

/**
 * 收集全部非 `components/ui/**` 的生产 `.tsx` 源码文件（直接走 `node:fs`，避免 `import.meta.glob(?raw)` 的模块图膨胀）。
 */
function collectComponentSources(
  dir: string,
  out: Array<[string, string]> = [],
): Array<[string, string]> {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const fullPath = resolve(dir, entry.name);
    if (entry.isDirectory()) {
      collectComponentSources(fullPath, out);
      continue;
    }
    if (!entry.isFile() || !entry.name.endsWith('.tsx')) continue;
    if (
      entry.name.endsWith('.test.tsx') ||
      entry.name.endsWith('.stories.tsx')
    ) {
      continue;
    }
    const relPath = relative(SRC_ROOT, fullPath).replace(/\\/g, '/');
    if (relPath.startsWith('components/ui/')) continue;
    out.push([`/src/${relPath}`, readFileSync(fullPath, 'utf8')]);
  }
  return out;
}

const HEX_LITERAL_RE = /#[0-9a-f]{3,8}\b(?![-\w])/i;
const COLOR_FN_RE = /\b(rgb|rgba|oklch|hsl)\(/;

// 颜色只来自 index.css 的 token；组件里出现颜色字面量视为缺陷。shadcn 组件（components/ui）除外。
describe('color literals', () => {
  it('uses design tokens only across all non-UI component sources', () => {
    const entries = collectComponentSources(SRC_ROOT).sort(([a], [b]) =>
      a.localeCompare(b),
    );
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
