import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

/**
 * 静态动效工程门禁（Issue #130 · Emil 调校版 + Owner 两项覆盖裁决）：
 * 1. 全仓零 `transition-all` / `transition: all`；
 * 2. 全仓零 UI `ease-in`（排除 `ease-in-out` 与注释）；
 * 3. 除 `src/index.css` 统一 Token 定义外，业务源码严禁裸写 `cubic-bezier(...)`；
 * 4. 除 Owner 覆盖裁决 ① 授权的抽屉/侧栏外，严禁超预算慢速过渡（`duration-500/700/1000`）；
 * 5. 锁死 Owner 两项覆盖裁决与核心微交互契约（Split 拖拽 0ms、抽屉 500ms ease-in-out、
 *    Bot Spaces 标签 220ms ease-in-out + `-translate-y-px`、列表行 180ms ease、Tooltip 280/350ms）。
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

describe('motion hygiene & Owner override gates (Issue #130)', () => {
  it.each(Object.keys(sources))(
    '%s has no sluggish or banned motion patterns',
    (path) => {
      const raw = sources[path];
      if (!raw) throw new Error(`missing source for ${path}`);
      const code = stripComments(raw);

      // 1. Zero transition-all / transition: all
      expect(code).not.toMatch(/\btransition-all\b/);
      expect(code).not.toMatch(/\btransition\s*:\s*all\b/);

      // 2. Zero UI ease-in (allow ease-in-out)
      expect(code).not.toMatch(/\bease-in\b(?!-out)/);

      // 3. Zero hardcoded cubic-bezier() outside src/index.css
      if (path !== '/src/index.css') {
        expect(code).not.toMatch(/\bcubic-bezier\(/);
      }

      // 4. Zero transition-[max-height] hack
      expect(code).not.toMatch(/transition-\[max-height\]/);

      // 5. Zero overly slow UI durations unless explicitly approved by Owner Override #1
      expect(code).not.toMatch(/\bduration-(?:700|1000)\b/);
      if (!OWNER_APPROVED_DRAWER_500MS_FILES.has(path)) {
        expect(code).not.toMatch(/\bduration-500\b/);
      }
    },
  );

  it('enforces Owner Override #1 (drawer/sheet/sidebar 500ms ease-in-out + anti-reflow, split drag 0ms)', () => {
    const indexCss = sources['/src/index.css'] ?? '';
    expect(indexCss).toContain('--ease-drawer-smooth: ease-in-out;');
    expect(indexCss).toContain('--ease-tab: ease-in-out;');
    expect(indexCss).toContain('--ease-row: ease;');

    const sheet = sources['/src/components/ui/sheet/Sheet.tsx'] ?? '';
    expect(sheet).toContain('duration-500');
    expect(sheet).toContain('ease-[var(--ease-drawer-smooth)]');

    const mcPage =
      sources[
        '/src/features/mission-control/components/MissionControlPage.tsx'
      ] ?? '';
    expect(mcPage).toContain('duration-500 ease-[var(--ease-drawer-smooth)]');
    expect(mcPage).toContain('mc-drawer-fixed-inner');
    expect(mcPage).toContain('renderedDetailItemId');

    const appShell = sources['/src/components/layouts/AppShell.tsx'] ?? '';
    expect(appShell).toContain('duration-500 ease-[var(--ease-drawer-smooth)]');
    expect(appShell).toContain('transition-none');
    expect(appShell).toContain('sidebar-fixed-inner');
    expect(appShell).toContain('right-panel-fixed-inner');

    // .ello-press / .ello-press-subtle must animate standalone CSS `scale` and be actively consumed
    expect(indexCss).toMatch(/\.ello-press\s*\{[\s\S]*?scale/);
    // Guard against LightningCSS dropping `scale: 1 !important` when paired with `transform: none` under reduced-motion
    expect(indexCss).toMatch(
      /@media\s*\(prefers-reduced-motion:\s*reduce\)[\s\S]*--scale-press:\s*1;[\s\S]*--scale-press-subtle:\s*1;/,
    );
    expect(indexCss).toMatch(
      /\.ello-press:active:not\(:disabled\),\s*\.ello-press-subtle:active:not\(:disabled\)\s*\{\s*scale:\s*1\s*!important;\s*\}/,
    );
    expect(sources['/src/components/ui/button/Button.tsx']).toContain(
      'ello-press',
    );
    expect(sources['/src/components/layouts/SpaceTabBar.tsx']).toContain(
      'ello-press',
    );

    const splitWs = sources['/src/app/routes/BotSpaceWorkspace.tsx'] ?? '';
    expect(splitWs).toContain('transition-none');
    expect(splitWs).toContain('duration-[220ms] ease-[var(--ease-drawer)]');
  });

  it('enforces Owner Override #2 (Bot Spaces tabs 220ms ease-in-out + lift, list rows 180ms ease, warm Tooltip 280/350)', () => {
    const spaceTabBar =
      sources['/src/components/layouts/SpaceTabBar.tsx'] ?? '';
    expect(spaceTabBar).toContain('duration-[220ms] ease-[var(--ease-tab)]');
    expect(spaceTabBar).toContain('[transform:translateY(-1px)]');

    const workItemRow =
      sources['/src/features/mission-control/components/WorkItemRow.tsx'] ?? '';
    expect(workItemRow).toContain('duration-[180ms] ease-[var(--ease-row)]');

    const suggestPopover =
      sources[
        '/src/features/session/components/composer/ComposerSuggestPopover.tsx'
      ] ?? '';
    expect(suggestPopover).toContain('duration-[180ms] ease-[var(--ease-row)]');

    const appProvider = sources['/src/app/AppProvider.tsx'] ?? '';
    expect(appProvider).toContain('delayDuration={280}');
    expect(appProvider).toContain('skipDelayDuration={350}');
  });
});
