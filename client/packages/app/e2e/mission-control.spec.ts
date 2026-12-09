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

test('Mission Control (C27 v3 Phase 1): zero-form 9+ bot multi-select, delegation tree with read-only Checklist, morphing approval, and Cmd+Shift+U', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);

  await page.getByTestId('rail-tasks').click();

  // 1. Page loads with single-layer header, ZERO + New Item button, and ZERO @ bot prefix
  await expect(page.getByTestId('mission-control-page')).toBeVisible();
  await expect(page.getByTestId('mc-new-item-btn')).toHaveCount(0);
  await expect(
    page
      .locator('[data-slot="mc-row"]')
      .filter({ hasText: '推送分支并创建 PR #95' }),
  ).toBeVisible();

  // 2. First Needs you item auto-focuses and opens same-layer shared Scheme A+ drawer
  const detailView = page.getByTestId('item-detail-view');
  await expect(detailView).toBeVisible();

  // 3. Morphing dual-capsule approval: [允许执行] -> [仅此次] -> /v1/inbox/{id}/resolve
  await detailView.getByRole('button', { name: '允许执行' }).click();
  await expect(
    detailView.getByRole('button', { name: '本会话允许' }),
  ).toBeVisible();
  await detailView.getByRole('button', { name: '仅此次' }).click();

  // 4. Close drawer with Escape, open Bot multi-select via B key
  await page.keyboard.press('Escape');
  await page.keyboard.press('b');
  await expect(page.getByTestId('mc-bot-picker-popover')).toBeVisible();
  await page.keyboard.press('Escape');

  // 5. Expand parent-child tree & click delegated child row -> NEVER mutates status, shows parent breadcrumb & read-only Checklist
  const parentRow = page
    .locator('[data-slot="mc-row"]')
    .filter({ hasText: '交付 C27 全局 Mission Control MVP' });
  await parentRow.locator('[data-slot="mc-expand-btn"]').click();

  const childRow = page
    .locator('[data-row-variant="child"]')
    .filter({ hasText: '封装游标分页 API 与模拟后端路由' });
  await expect(childRow).toBeVisible();
  await childRow.click();

  // Scheme B: Parent & Chat live in metadata table (zero top-right "打开会话" button, zero top-left pill)
  await expect(detailView.getByTestId('item-open-session-btn')).toHaveCount(0);
  await expect(detailView.getByTestId('item-parent-row')).toBeVisible();
  await expect(detailView.getByTestId('item-chat-row')).toBeVisible();
  await expect(detailView.getByTestId('readonly-checklist-card')).toBeVisible();
  await expect(detailView.getByTestId('readonly-checklist-row')).toHaveCount(3);

  // Navigate back to parent via Scheme B Parent row -> shows 委派子项 & hides Parent row on root
  await detailView.getByTestId('item-parent-row').click();
  await expect(detailView.getByText('委派子项')).toBeVisible();
  await expect(detailView.getByTestId('item-parent-row')).toHaveCount(0);

  // 6. Navigate away and test global Cmd+Shift+U jump back to Mission Control
  await page.getByTestId('rail-bots').click();
  await expect(page.getByTestId('mission-control-page')).toHaveCount(0);
  const urgentShortcut = await page.evaluate(() => {
    const navObj = navigator as Navigator & {
      userAgentData?: { platform?: string };
    };
    const mac = /mac/i.test(navObj.userAgentData?.platform ?? navObj.userAgent);
    return mac ? 'Meta+Shift+KeyU' : 'Control+Shift+KeyU';
  });
  await page.keyboard.press(urgentShortcut);
  await expect(page.getByTestId('mission-control-page')).toBeVisible();
});
