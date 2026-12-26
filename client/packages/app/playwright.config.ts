import { defineConfig, devices } from '@playwright/test';

import { APP_PORT } from './e2e/go-server-launcher';

/**
 * 解析 Playwright E2E 并发 Worker 数：默认 4（支持 `PW_WORKERS` 环境变量覆盖）。
 */
function resolveWorkers(): number {
  const raw = process.env.PW_WORKERS?.trim();
  if (raw) {
    const parsed = Number.parseInt(raw, 10);
    if (!Number.isInteger(parsed) || parsed < 1) {
      throw new Error(`PW_WORKERS 必须为正整数，当前为：${raw}`);
    }
    return parsed;
  }
  return 4;
}

const IS_CI = Boolean(process.env.CI);

/**
 * 全量 Playwright E2E 配置（`./scripts/run-smoke.sh` / `make app-go-e2e`）：
 * 真实浏览器 Web 渲染层直连本地编译版 Go `ello-server` + 本地 `MockOpenAIServer`，
 * 隔离临时 `ELLO_HOME` 与动态 `127.0.0.1:0` 端口，零外部模型费用，不读写宿主机 `~/.ello`。
 * CI 模式下通过未压缩构建产物 + `vite preview` 消除冷启动 `optimizeDeps` 尖峰与 dev 热刷抖动；
 * Electron 40 打包真机冒烟使用 `playwright.electron.config.ts` 单独运行。
 */
export default defineConfig({
  testDir: './e2e',
  testMatch: '**/*.spec.ts',
  testIgnore: 'live/**',
  globalSetup: './e2e/go-server-global-setup.ts',
  outputDir: './e2e/.artifacts/results',
  fullyParallel: true,
  workers: resolveWorkers(),
  forbidOnly: IS_CI,
  retries: 0,
  timeout: 90_000,
  expect: { timeout: 15_000 },
  reporter: [['list']],
  webServer: {
    command: IS_CI
      ? `pnpm --filter @ello/desktop-contract build && pnpm exec vite build --minify=false && pnpm exec vite preview --host 127.0.0.1 --port ${APP_PORT} --strictPort`
      : `pnpm exec vite --port ${APP_PORT} --strictPort`,
    url: `http://127.0.0.1:${APP_PORT}`,
    timeout: IS_CI ? 120_000 : 60_000,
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
