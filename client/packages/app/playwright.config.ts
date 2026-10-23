import { defineConfig, devices } from '@playwright/test';

import { ARTIFACTS, PORT } from './e2e/live-env';

/**
 * Web 版端到端验收（`make test-live`，调用真实模型）。global-setup 在临时 ELLO_HOME 上启动本机 daemon 与
 * `vite preview`，preview 把 /ws 代理到 daemon 的 Unix socket；没有 ELLO_LIVE_TESTS=1 时全部跳过。
 */
export default defineConfig({
  testDir: './e2e/tests',
  outputDir: `${ARTIFACTS}/results`,
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 240_000,
  expect: { timeout: 15_000 },
  reporter: [
    ['list'],
    ['html', { open: 'never', outputFolder: 'playwright-report' }],
  ],
  globalSetup: './e2e/global-setup.ts',
  globalTeardown: './e2e/global-teardown.ts',
  use: {
    baseURL: `http://127.0.0.1:${PORT}`,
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
