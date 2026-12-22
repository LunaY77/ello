import { defineConfig, devices } from '@playwright/test';

import { APP_PORT } from './e2e/fake-shell';

/**
 * 冒烟测试（`make app-smoke`）：真实浏览器里的 Web 版对着 `scripts/fake-backend.ts`。
 * Vite dev server 由 webServer 启动；模拟服务由每个测试自己启动和停止（要演示断线与恢复）。
 * 不调用模型，不读写 `~/.ello`。`e2e/live/electron-smoke.spec.ts` 是对着打包 Electron 与真实 `ello-server` 的冒烟测试，用 `playwright.electron.config.ts` 单独跑。
 */
export default defineConfig({
  testDir: './e2e',
  testIgnore: 'live/**',
  outputDir: './e2e/.artifacts/results',
  fullyParallel: true,
  workers: process.env.CI ? 2 : 4,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: [['list']],
  webServer: {
    command: `pnpm exec vite --port ${APP_PORT} --strictPort`,
    url: `http://127.0.0.1:${APP_PORT}`,
    reuseExistingServer: false,
    stdout: 'ignore',
  },
  use: {
    baseURL: `http://127.0.0.1:${APP_PORT}`,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        viewport: { width: 1280, height: 820 },
      },
    },
  ],
});
