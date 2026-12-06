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
  await expect(
    page.getByRole('navigation', { name: 'Bots & 项目' }),
  ).toBeVisible();
}

test('Mission Control (C27): 2-level tree, detail drawer approval, and keyboard triage', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1280, height: 840 });
  await connect(page);

  await page.getByTestId('rail-tasks').click();
  await expect(page.getByTestId('mission-control-page')).toBeVisible();
  await expect(
    page.getByRole('heading', { name: 'Mission Control' }),
  ).toBeVisible();

  // Verify 4 groups and parent item with progress ring
  await expect(
    page.getByText('交付 C27 全局 Mission Control MVP'),
  ).toBeVisible();
  await expect(page.getByText('推送分支并创建 PR #95')).toBeVisible();

  // Expand parent item and verify child items render
  const parentRow = page
    .locator('[data-slot="mc-row"]')
    .filter({ hasText: '交付 C27 全局 Mission Control MVP' });
  await parentRow.locator('[data-slot="mc-expand-btn"]').click();
  await expect(
    page.getByText('封装 /v1/items 游标分页 API 与 FakeBackend'),
  ).toBeVisible();

  // Click approval item -> opens right split ItemDetail with .security-surface approval card
  await page.getByText('推送分支并创建 PR #95').click();
  await expect(page.getByTestId('mc-detail-split')).toBeVisible();
  await expect(page.getByRole('button', { name: '允许' })).toBeVisible();
  await page.getByRole('button', { name: '允许' }).click();
  await expect(page.getByRole('button', { name: '允许' })).toBeHidden();

  // Close detail via Escape and test `/` search focus
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('mc-detail-split')).toBeHidden();

  await page.keyboard.press('/');
  await expect(page.getByTestId('mc-search-input')).toBeFocused();
});
