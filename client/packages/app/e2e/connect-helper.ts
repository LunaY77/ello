import { expect, type Page } from '@playwright/test';

import { SHELL_TOKEN, SHELL_URL } from './fake-shell';

/**
 * 通过新版 ConnectScreen 的次级折叠入口（「手动填写地址与 Token」）连接到模拟后端，
 * 并等待左侧 Bots 导航栏出现。
 */
export async function connectToShell(
  page: Page,
  url: string = SHELL_URL,
  token: string = SHELL_TOKEN,
): Promise<void> {
  await page.goto('/');
  await expect(
    page.getByRole('heading', { name: '添加 Ello 主机' }),
  ).toBeVisible();
  const manualToggle = page.getByTestId('connect-manual-toggle');
  if ((await manualToggle.getAttribute('aria-expanded')) !== 'true') {
    await manualToggle.click();
  }
  const urlInput = page.getByTestId('connect-manual-url');
  await expect(urlInput).toBeVisible();
  await urlInput.fill(url);
  await page.getByTestId('connect-manual-token').fill(token);
  await page.getByTestId('connect-manual-submit').click();
  await expect(page.getByRole('navigation', { name: 'Bots' })).toBeVisible();
}
