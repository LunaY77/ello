import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';

import react from '@vitejs/plugin-react';
import { defineConfig } from 'vitest/config';

const APP_ROOT = import.meta.dirname;
const SRC_ROOT = resolve(APP_ROOT, 'src');
const JSDOM_PRAGMA_RE =
  /^\s*(?:\/\/|\/\*+|\*)\s*@vitest-environment\s+jsdom(?:\s|\*\/|$)/m;

/**
 * 扫描 `src/**\/*.test.ts` 中显式声明 `@vitest-environment jsdom` 的测试文件。
 * 机械防回归约定：纯逻辑 `.test.ts` 默认自动进入极速 `node` project（零 jsdom、零 setup-tests.ts）；
 * 仅确实依赖浏览器 DOM / localStorage / RTL 的 `.test.ts` 才在文件首部声明 `@vitest-environment jsdom`，
 * 自动路由至 `jsdom` project。
 */
function collectJsdomTsTests(dir: string): string[] {
  const matched: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = resolve(dir, entry.name);
    if (entry.isDirectory()) {
      matched.push(...collectJsdomTsTests(full));
    } else if (entry.isFile() && entry.name.endsWith('.test.ts')) {
      const head = readFileSync(full, 'utf8').slice(0, 512);
      if (JSDOM_PRAGMA_RE.test(head)) {
        matched.push(relative(APP_ROOT, full).replace(/\\/g, '/'));
      }
    }
  }
  return matched.sort();
}

const jsdomTsTests = collectJsdomTsTests(SRC_ROOT);
const sharedAlias = { '@': SRC_ROOT };

export default defineConfig({
  test: {
    projects: [
      {
        resolve: { alias: sharedAlias },
        test: {
          name: 'node',
          environment: 'node',
          globals: true,
          include: ['src/**/*.test.ts'],
          exclude: jsdomTsTests,
          // 只处理 index.css（对比度与静态 CSS 守卫以 ?raw 读取）；其他样式不参与测试。
          css: { include: [/index\.css/] },
        },
      },
      {
        plugins: [react()],
        resolve: { alias: sharedAlias },
        test: {
          name: 'jsdom',
          environment: 'jsdom',
          globals: true,
          setupFiles: ['src/testing/setup-tests.ts'],
          include: ['src/**/*.test.tsx', ...jsdomTsTests],
          css: { include: [/index\.css/] },
        },
      },
    ],
  },
});
