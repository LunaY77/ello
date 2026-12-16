import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

/**
 * 静态动效工程门禁（Issue #130 · Emil 调校版 + Owner 覆盖裁决）：
 * 1. 全仓零 `transition-all` / `transition: all`；
 * 2. 全仓零 UI `ease-in`（排除 `ease-in-out` 与注释）；
 * 3. 除 `src/index.css` 统一 Token 定义外，业务源码严禁裸写 `cubic-bezier(...)`；
 * 4. 全仓零 `transition-[max-height]` hack；
 * 5. 除 Owner 覆盖裁决 ① 授权的抽屉/侧栏外，严禁超预算慢速过渡（`duration-500/700/1000`）；
 * 6. 校验 `src/index.css` 动效语义 Token 与 `prefers-reduced-motion: reduce` 原子归零护栏。
 */
const tsxSources = import.meta.glob<string>(
  ['/src/**/*.tsx', '!/src/**/*.test.tsx', '!/src/**/*.stories.tsx'],
  {
    eager: true,
    query: '?raw',
    import: 'default',
  },
);

const SRC_ROOT = resolve(__dirname, '..');

/** Vitest 会把直接 glob 的 `.css` 模块替换为占位空串，因此显式用 `readFileSync` 读取全部样式表原文。 */
const CSS_FILES = [
  '/src/index.css',
  '/src/features/session/components/composer/composer.css',
  '/src/features/session/components/transcript/transcript-tokens.css',
  '/src/features/settings/components/theme-preview.css',
] as const;

const sources: Record<string, string> = {
  ...tsxSources,
  ...Object.fromEntries(
    CSS_FILES.map((file) => [
      file,
      readFileSync(resolve(SRC_ROOT, file.replace(/^\/src\//, '')), 'utf8'),
    ]),
  ),
};

/** Owner 覆盖裁决 ① 明确授权保留 `500ms ease-in-out` 的抽屉/侧栏开合文件白名单。 */
const OWNER_APPROVED_DRAWER_500MS_FILES = new Set([
  '/src/components/ui/sheet/Sheet.tsx',
  '/src/components/layouts/AppShell.tsx',
  '/src/features/mission-control/components/MissionControlPage.tsx',
]);

function stripComments(source: string): string {
  return source
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|\s)\/\/.*$/gm, '$1');
}

describe('motion hygiene & CSS token gates (Issue #130)', () => {
  it('enforces zero sluggish or banned motion patterns across all sources', () => {
    const entries = Object.entries(sources);
    expect(entries.length).toBeGreaterThan(0);

    const violations: string[] = [];
    for (const [path, raw] of entries) {
      if (!raw) {
        violations.push(`${path}: missing source`);
        continue;
      }
      const code = stripComments(raw);

      if (/\btransition-all\b/.test(code)) {
        violations.push(`${path}: banned transition-all`);
      }
      if (/\btransition\s*:\s*all\b/.test(code)) {
        violations.push(`${path}: banned transition: all`);
      }
      if (/\bease-in\b(?!-out)/.test(code)) {
        violations.push(`${path}: banned UI ease-in`);
      }
      if (path !== '/src/index.css' && /\bcubic-bezier\(/.test(code)) {
        violations.push(`${path}: hardcoded cubic-bezier() outside index.css`);
      }
      if (/transition-\[max-height\]/.test(code)) {
        violations.push(`${path}: banned transition-[max-height]`);
      }
      if (/\bduration-(?:700|1000)\b/.test(code)) {
        violations.push(`${path}: banned duration-700/1000`);
      }
      if (
        !OWNER_APPROVED_DRAWER_500MS_FILES.has(path) &&
        /\bduration-500\b/.test(code)
      ) {
        violations.push(`${path}: unapproved duration-500`);
      }
    }

    expect(
      violations,
      violations.length > 0
        ? `Motion hygiene violations (${violations.length}):\n${violations.join('\n')}`
        : undefined,
    ).toEqual([]);
  });

  it('keeps CSS easing tokens, press scale, and prefers-reduced-motion atomic zeroing intact in index.css', () => {
    const indexCss = sources['/src/index.css'] ?? '';
    expect(indexCss).toContain('--ease-drawer-smooth: ease-in-out;');
    expect(indexCss).toContain('--ease-tab: ease-in-out;');
    expect(indexCss).toContain('--ease-row: ease;');
    expect(indexCss).toMatch(/\.ello-press\s*\{[\s\S]*?scale/);

    const reducedBlock = indexCss.match(
      /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{([\s\S]*?)\n\s*\}/,
    );
    expect(reducedBlock).not.toBeNull();
    expect(reducedBlock?.[1]).toMatch(/transition-duration:\s*0s\s*!important/);
    expect(reducedBlock?.[1]).not.toMatch(/transition-duration:\s*0\.01ms/);
    expect(indexCss).toMatch(
      /@media\s*\(prefers-reduced-motion:\s*reduce\)[\s\S]*--scale-press:\s*1;[\s\S]*--scale-press-subtle:\s*1;/,
    );
    expect(indexCss).toMatch(
      /\.ello-press:active:not\(:disabled\),\s*\.ello-press-subtle:active:not\(:disabled\)\s*\{\s*scale:\s*1\s*!important;\s*\}/,
    );
  });
});
