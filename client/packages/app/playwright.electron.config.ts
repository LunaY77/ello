import { defineConfig } from '@playwright/test';

/**
 * 真实 Electron 打包产物（`file://.../app/dist/index.html`）+ 真实 Python `ello serve` 冒烟配置。
 * 绝不启动 Vite DevServer，验证零白屏、零 ERR_FILE_NOT_FOUND、零 CORS、非 8765 端口自动发现与主工作台渲染。
 */
export default defineConfig({
  testDir: './e2e/live',
  testMatch: 'electron-smoke.spec.ts',
  outputDir: './e2e/.artifacts/electron-smoke-results',
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 25_000 },
  reporter: [['list']],
});
