import { defineConfig, devices } from '@playwright/test';

function port(name: string, fallback: number): number {
  const raw = process.env[name];
  if (raw === undefined || raw === '') return fallback;
  const value = Number(raw);
  if (!Number.isInteger(value) || value < 1024 || value > 65535) {
    throw new Error(`${name} must be a port between 1024 and 65535`);
  }
  return value;
}

const APP_PORT = port('ELLO_FULLSTACK_APP_PORT', 4197);

/**
 * 真实 Python `ControlPlaneV2` 全栈冒烟测试配置（不花模型 API）：
 * 启动真实 `@ello/app` Vite 服务与临时 `ELLO_HOME` 下的真实 `ello serve`，验证 v2 契约端到端零错误。
 */
export default defineConfig({
  testDir: './e2e/live',
  testMatch: 'fullstack-v2.spec.ts',
  outputDir: './e2e/.artifacts/fullstack-results',
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 20_000 },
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
        viewport: { width: 1440, height: 900 },
      },
    },
  ],
});
