import { defineConfig, devices } from '@playwright/test';

function resolveGoServerAppPort(): number {
  const raw = process.env.ELLO_GO_E2E_APP_PORT;
  if (raw === undefined || raw === '') return 4196;
  const value = Number(raw);
  if (!Number.isInteger(value) || value < 1024 || value > 65535) {
    throw new Error(`ELLO_GO_E2E_APP_PORT must be 1024..65535, got ${raw}`);
  }
  return value;
}

const GO_SERVER_APP_PORT = resolveGoServerAppPort();

/**
 * Playwright Smoke E2E configuration targeting a freshly compiled Go `ello-server`
 * running with dynamic `127.0.0.1:0` ports and an isolated temporary `ELLO_HOME`.
 * Never reads or writes `~/.ello` and never interferes with `playwright.config.ts`.
 */
export default defineConfig({
  testDir: './e2e',
  testMatch: /go-server-launcher\.ts$/,
  outputDir: './e2e/.artifacts/go-server-results',
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  reporter: [['list']],
  webServer: {
    command: `pnpm exec vite --port ${GO_SERVER_APP_PORT} --strictPort`,
    url: `http://127.0.0.1:${GO_SERVER_APP_PORT}`,
    reuseExistingServer: false,
    stdout: 'ignore',
  },
  use: {
    baseURL: `http://127.0.0.1:${GO_SERVER_APP_PORT}`,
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
