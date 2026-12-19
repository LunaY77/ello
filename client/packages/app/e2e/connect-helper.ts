import { expect, type Page } from '@playwright/test';

import { SHELL_TOKEN } from './fake-shell';

/**
 * 通过新版 ConnectScreen 的次级折叠入口（「手动填写地址与 Token」）连接到模拟后端，
 * 并等待左侧 Bots 导航栏出现。
 */
export async function connectToShell(
  page: Page,
  url: string,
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

/**
 * 适配左栏新规则：经由左侧 Bot 入口进入工作区，再通过右侧栏 `Chats` 面板打开历史会话标签，
 * 并默认将右侧栏切回 `Home` 页签（若此前右侧栏处于折叠态则自动展开并按需复位）。
 */
export async function openBotHistoryChat(
  page: Page,
  botName: string,
  sessionTitle: string,
  options: { returnToHomeTab?: boolean } = {},
): Promise<void> {
  const { returnToHomeTab = true } = options;
  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText(botName, { exact: true }).first().click();

  const chatsTab = page.getByTestId('inspector-tab-chats');
  let expandedTemporarily = false;
  if (!(await chatsTab.isVisible())) {
    const expandBtn = page.getByTestId('space-expand-right-panel');
    await expect(expandBtn).toBeVisible();
    await expandBtn.click();
    expandedTemporarily = true;
  }

  await expect(chatsTab).toBeVisible();
  await chatsTab.click();
  const chatsPanel = page.getByTestId('bot-chats-panel');
  await expect(chatsPanel).toBeVisible();

  const chatBtn = chatsPanel
    .locator('[data-testid^="bot-chat-open-"]')
    .filter({ hasText: sessionTitle })
    .first();
  await expect(chatBtn).toBeVisible();
  await chatBtn.click();

  if (returnToHomeTab) {
    await page.getByTestId('inspector-tab-home').click();
  }
  if (expandedTemporarily) {
    await page.getByTestId('inspector-collapse-button').click();
  }
}
