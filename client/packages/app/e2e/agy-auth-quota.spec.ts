import { expect, test, type Page } from '@playwright/test';

import {
  SHELL_TOKEN,
  SHELL_URL,
  startFakeShell,
  type FakeShell,
} from './fake-shell';

let shell: FakeShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

async function connect(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: 'Bots' })).toBeVisible();
}

test('bottom-left AGY grouped quota popover & Settings -> Engines Google sign-in flow', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);

  // 1. Bottom-left 24px StatusBar renders Antigravity grouped quota chip
  const chip = page.getByTestId('agy-quota-chip');
  await expect(chip).toBeVisible();
  await expect(chip).toContainText('Gemini');
  await expect(chip).toContainText('22%');

  // 2. Click chip -> upward popover opens with grouped 6px health bars & Used/Remaining toggle
  await chip.click();
  const popover = page.getByTestId('agy-quota-popover');
  await expect(popover).toBeVisible();
  await expect(popover).toContainText('Antigravity 额度');
  await expect(popover.getByTestId('agy-bucket-pct-gemini-weekly')).toHaveText(
    '22%',
  );

  // Toggle to Remaining -> 78%
  await popover.getByTestId('agy-quota-mode-remaining').click();
  await expect(popover.getByTestId('agy-bucket-pct-gemini-weekly')).toHaveText(
    '78%',
  );

  // Manual refresh inside popover
  await popover.getByTestId('agy-quota-refresh-btn').click();
  await expect(popover).toBeVisible();

  // 3. Footer shortcut -> jump straight to Settings -> Engines
  await popover.getByTestId('agy-quota-open-engines').click();
  const agyRow = page.getByTestId('engine-row-agy');
  await expect(agyRow).toBeVisible();
  await expect(agyRow).toContainText('已登录');

  // 4. Open inline Google sign-in card (Switch account) and complete verification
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
});
