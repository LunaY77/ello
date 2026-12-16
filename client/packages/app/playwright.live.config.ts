import { defineConfig, devices } from '@playwright/test';

import { LIVE_APP_PORT } from './e2e/live/live-shell';

/**
 * 对着编译版 Go `ello-server` 的端到端测试（`make app-live`）：真实浏览器里的 Web 版对着临时 `ELLO_HOME` 的
 * `ello-server serve`，调用真实模型。服务由测试自己启动和停止；不读写 `~/.ello`。
 * 需要环境变量 `ELLO_LIVE_API_KEY`（模型服务的 key）。
 */
export default defineConfig({
  testDir: './e2e/live',
  outputDir: './e2e/.artifacts/live-results',
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 300_000,
  expect: { timeout: 90_000 },
  reporter: [['list']],
  webServer: {
    command: `pnpm exec vite --port ${LIVE_APP_PORT} --strictPort`,
    url: `http://127.0.0.1:${LIVE_APP_PORT}`,
    reuseExistingServer: false,
    stdout: 'ignore',
  },
  use: {
    baseURL: `http://127.0.0.1:${LIVE_APP_PORT}`,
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
