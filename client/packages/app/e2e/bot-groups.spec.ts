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

test('create bot group, send message with live SSE reply, switch Replies policy, and persist across reload', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  // 1. Create a new bot group via sidebar + dropdown
  await page.getByTestId('sidebar-add-menu').click();
  await page.getByTestId('sidebar-menu-new-group').click();

  const dialog = page.getByRole('dialog');
  await expect(dialog.getByText('新建群聊')).toBeVisible();
  await dialog.getByLabel('输入群聊名称…').fill('Release War Room');
  await dialog.getByRole('checkbox', { name: /Dev Lead/ }).click();
  await dialog.getByRole('checkbox', { name: /Researcher/ }).click();
  await dialog.getByRole('button', { name: '保存' }).click();

  // 2. Group room opens and defaults Replies policy to first active member (Dev Lead)
  await expect(
    page.getByRole('heading', { name: 'Release War Room' }),
  ).toBeVisible();
  const repliesTrigger = page.getByTestId('group-replies-trigger');
  await expect(repliesTrigger).toContainText('Dev Lead');

  // 3. Send message -> user message + live SSE bot reply appear without duplication
  const composer = page.getByRole('textbox', { name: '消息' });
  await composer.fill('确认一下今天的灰度清单');
  await composer.press('Enter');

  const log = page.getByRole('log', { name: 'Release War Room' });
  await expect(
    log.getByText('确认一下今天的灰度清单', { exact: true }),
  ).toBeVisible();
  await expect(log.getByText(/收到，已同步给组内 2 位成员跟进/)).toBeVisible();
  await expect(log.locator('[data-slot="bot-group-message"]')).toHaveCount(2);

  // 4. Switch Replies policy to All bots -> persists via PATCH /v1/bot-groups/{id}
  await repliesTrigger.click();
  const repliesMenu = page.getByTestId('group-replies-menu');
  await repliesMenu.getByRole('menuitemradio', { name: '全部成员' }).click();
  await expect(repliesTrigger).toHaveAttribute('data-reply-policy', 'all');

  // 5. Reload page -> group, Replies policy, and message history all persist from backend
  await page.reload();
  await expect(
    page.getByRole('heading', { name: 'Release War Room' }),
  ).toBeVisible();
  await expect(page.getByTestId('group-replies-trigger')).toHaveAttribute(
    'data-reply-policy',
    'all',
  );
  const logAfterReload = page.getByRole('log', { name: 'Release War Room' });
  await expect(
    logAfterReload.getByText('确认一下今天的灰度清单', { exact: true }),
  ).toBeVisible();
  await expect(
    logAfterReload.getByText(/收到，已同步给组内 2 位成员跟进/),
  ).toBeVisible();
});
