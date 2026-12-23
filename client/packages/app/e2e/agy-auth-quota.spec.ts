import { expect, test } from '@playwright/test';

import { connectToShell } from './connect-helper';
import {
  startGoServer,
  trackBrowserErrors,
  type GoServerHandle,
} from './go-server-launcher';

let server: GoServerHandle | null = null;

test.afterEach(async () => {
  await server?.stop();
  server = null;
});

test('bottom-left AGY grouped quota popover & Settings -> Engines Google sign-in flow', async ({
  page,
}) => {
  server = await startGoServer();
  const failures = trackBrowserErrors(page, server.url);

  const nowIso = new Date().toISOString();
  const agyQuotaPayload = {
    status: 'ok',
    fetched_at: nowIso,
    stale: false,
    error_message: null,
    most_constrained_percent: 22,
    buckets: [
      {
        id: 'gemini-weekly',
        group: 'Gemini models',
        label: 'Weekly',
        window: 'weekly',
        window_minutes: 10_080,
        remaining_fraction: 0.78,
        used_percent: 22,
        resets_at: new Date(Date.now() + 4 * 24 * 3600 * 1000).toISOString(),
      },
      {
        id: 'claude-5h',
        group: 'Claude models',
        label: '5h',
        window: '5h',
        window_minutes: 300,
        remaining_fraction: 0.92,
        used_percent: 8,
        resets_at: new Date(Date.now() + 3 * 3600 * 1000).toISOString(),
      },
    ],
  };

  let authFlow: {
    flow_id: string;
    intent: 'sign_in' | 'change_account';
    phase: 'waiting' | 'signedIn';
    url: string | null;
    opens_host_browser: boolean;
    expires_at: string;
    error: string | null;
  } | null = null;

  // Real Go ello-server serves auth, bootstrap, Global SSE, settings, and all other harnesses.
  // Only intercept external third-party Antigravity binary / Google OAuth upstream responses.
  await page.route('**/v1/harnesses', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as {
      items?: Array<Record<string, unknown>>;
    };
    const items = (body.items ?? []).map((item) =>
      item.harness_id === 'agy'
        ? {
            ...item,
            installed: true,
            healthy: true,
            authenticated: true,
            auth_mode: 'personal_subscription',
          }
        : item,
    );
    await route.fulfill({ response, json: { ...body, items } });
  });

  await page.route('**/v1/harnesses/agy/quota*', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      json: { ...agyQuotaPayload, fetched_at: new Date().toISOString() },
    });
  });

  await page.route('**/v1/harnesses/agy/auth/status', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      json: {
        authenticated: true,
        auth_mode: 'personal_subscription',
        flow: authFlow,
      },
    });
  });

  await page.route('**/v1/harnesses/agy/auth/login', async (route) => {
    const reqBody = route.request().postDataJSON() as {
      intent?: 'sign_in' | 'change_account';
    } | null;
    authFlow = {
      flow_id: 'agy_flow_e2e_1',
      intent: reqBody?.intent ?? 'change_account',
      phase: 'waiting',
      url: 'https://accounts.google.com/o/oauth2/v2/auth?client_id=agy-e2e',
      opens_host_browser: false,
      expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
      error: null,
    };
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      json: authFlow,
    });
  });

  await page.route('**/v1/harnesses/agy/auth/complete', async (route) => {
    authFlow = {
      flow_id: 'agy_flow_e2e_1',
      intent: authFlow?.intent ?? 'change_account',
      phase: 'signedIn',
      url: null,
      opens_host_browser: false,
      expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
      error: null,
    };
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      json: authFlow,
    });
  });

  await connectToShell(page, server.url, server.token);

  // 1. Sidebar footer quota slot renders LiveProviderQuota with Antigravity summary
  const quotaTrigger = page.getByTestId('provider-quota-trigger-expanded');
  await expect(quotaTrigger).toBeVisible();
  await expect(quotaTrigger).toContainText('Antigravity');

  // 2. Click quota trigger -> popover opens with grouped health bars & Remaining/Used toggle
  await quotaTrigger.click();
  const popover = page.getByTestId('provider-quota-popover');
  await expect(popover).toBeVisible();
  await expect(popover.getByTestId('provider-section-agy')).toBeVisible();
  await expect(popover.getByTestId('quota-pct-agy-gemini-weekly')).toHaveText(
    '78%',
  );

  // Toggle to Used -> 22%, then back to Remaining -> 78%
  await popover.getByTestId('provider-quota-mode-used').click();
  await expect(popover.getByTestId('quota-pct-agy-gemini-weekly')).toHaveText(
    '22%',
  );
  await popover.getByTestId('provider-quota-mode-remaining').click();
  await expect(popover.getByTestId('quota-pct-agy-gemini-weekly')).toHaveText(
    '78%',
  );

  // Manual refresh inside popover
  await popover.getByTestId('provider-quota-refresh-all').click();
  await expect(popover).toBeVisible();

  // 3. Footer shortcut "Usage" -> jumps directly to embedded /settings/usage
  await popover.getByTestId('provider-quota-open-usage').click();
  await expect(page.getByTestId('settings-page')).toBeVisible();
  await expect(page.getByTestId('usage-section')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('settings-page')).toBeHidden();

  // 4. Footer shortcut "Manage providers" -> jumps straight to Settings -> Engines
  await quotaTrigger.click();
  await expect(popover).toBeVisible();
  await popover.getByTestId('provider-quota-manage-providers').click();
  const agyRow = page.getByTestId('engine-row-agy');
  await expect(agyRow).toBeVisible();
  await expect(agyRow).toContainText('已登录');

  // 5. Open inline Google sign-in card (Switch account) and complete verification
  await agyRow.getByTestId('agy-engines-switch-btn').click();
  const signInCard = agyRow.getByTestId('agy-sign-in-card');
  await expect(signInCard).toBeVisible();
  await expect(signInCard.getByTestId('agy-signin-open-browser')).toBeVisible();
  await expect(signInCard.getByTestId('agy-signin-copy-url')).toBeVisible();

  await signInCard
    .getByTestId('agy-signin-code-input')
    .fill('4/0AeanS0_playwright_smoke_ok');
  await signInCard.getByTestId('agy-signin-submit-code').click();
  await expect(signInCard).toBeHidden();
  await expect(agyRow).toContainText('已登录');

  expect(failures).toEqual([]);
});
