import { defineConfig, devices } from '@playwright/test';

import { APP_PORT } from './e2e/go-server-launcher';

/**
 * 全量 Playwright E2E 配置（`./scripts/run-smoke.sh` / `make app-go-e2e`）：
 * 真实浏览器 Web 渲染层直连本地编译版 Go `ello-server` + 本地 `MockOpenAIServer`，
 * 隔离临时 `ELLO_HOME` 与动态 `127.0.0.1:0` 端口，零外部模型费用，不读写宿主机 `~/.ello`。
 * Electron 40 打包真机冒烟使用 `playwright.electron.config.ts` 单独运行。
 */
export default defineConfig({
  testDir: './e2e',
  testMatch: '**/*.spec.ts',
  testIgnore: 'live/**',
  globalSetup: './e2e/go-server-global-setup.ts',
  outputDir: './e2e/.artifacts/results',
  fullyParallel: true,
  workers: process.env.CI ? 2 : 4,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 90_000,
  expect: { timeout: 15_000 },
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
