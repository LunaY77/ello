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

/** 从连接页手工填地址和 token（Web 版只有这一种方式）。 */
async function connect(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: '会话' })).toBeVisible();
}

test('connect, open a session, send and watch the run', async ({ page }) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await expect(nav.getByText('整理本周的待办')).toBeVisible();
  await expect(nav.getByText('每日简报')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/01-list.png' });

  await nav.getByText('整理本周的待办').click();
  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByText(/已经写回/)).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/02-session.png' });

  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('再看看 reports 里有什么');
  await box.press('Enter');
  // 待发 -> 交付给运行 -> 工具调用 -> 回答。
  await expect(log.getByText('再看看 reports 里有什么')).toBeVisible();
  await expect(log.getByRole('button', { name: /^bash/ })).toBeVisible();
  await expect(box).toBeEnabled();
  await page.screenshot({ path: 'e2e/.artifacts/03-running.png' });
  await expect(
    log.getByText(/收到：「再看看 reports 里有什么」/),
  ).toBeVisible();
  await expect(page.getByText('正在运行 · 新消息会并入')).toBeHidden();
  // 贴底跟随：新内容到达后仍在底部。
  await expect
    .poll(() =>
      log.evaluate((node) =>
        Math.round(node.scrollHeight - node.clientHeight - node.scrollTop),
      ),
    )
    .toBeLessThanOrEqual(4);
  await page.screenshot({ path: 'e2e/.artifacts/04-done.png' });

  // 事件卡片和失败的运行。
  await nav.getByText('查一下报销进度').click();
  await expect(log.getByRole('alert')).toContainText('C1003');
  await nav.getByText('整理 inbox 里的 PDF').click();
  await expect(
    log.getByRole('region', { name: '委派完成 · worker' }),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/05-event.png' });
});

test('shows the outage and recovers when the shell comes back', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await nav.getByText('整理本周的待办').click();
  await expect(page.getByRole('log', { name: '对话' })).toBeVisible();

  await shell.stop();
  await expect(page.getByText(/与外壳的连接断开/)).toBeVisible();
  // 内容照常显示。
  await expect(nav.getByText('整理本周的待办')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/06-offline.png' });

  shell = await startFakeShell();
  await page.getByRole('button', { name: '立即重试' }).click();
  await expect(page.getByText(/与外壳的连接断开/)).toBeHidden();
  await expect(nav.getByText('整理本周的待办')).toBeVisible();

  // 重新连上的是新进程：发消息照样能跑完。
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('恢复了吗');
  await box.press('Enter');
  await expect(
    page.getByRole('log', { name: '对话' }).getByText(/收到：「恢复了吗」/),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/07-recovered.png' });

  // 新会话，暗色主题下截一张。
  await page.emulateMedia({ colorScheme: 'dark' });
  await nav.getByRole('button', { name: /新会话/ }).click();
  await page.getByRole('textbox', { name: '消息' }).fill('帮我整理 inbox');
  await page.getByRole('textbox', { name: '消息' }).press('Enter');
  await expect(nav.getByText('帮我整理 inbox')).toBeVisible();
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByText(/收到：「帮我整理 inbox」/),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/08-dark-new.png' });
});
