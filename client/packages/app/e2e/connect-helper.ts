import { expect, type Page } from '@playwright/test';

/**
 * 通过 ConnectScreen 的次级折叠入口（「手动填写地址与 Token」）连接到真实 Go `ello-server`，
 * 并等待左侧 Bots 导航栏与首页全览画布出现。
 */
export async function connectToShell(
  page: Page,
  url: string,
  token: string,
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
 * 点击左侧栏 Bot 入口进入单 Bot 概览页（`/b/:botId`）。
 */
export async function openBotOverview(
  page: Page,
  botName: string,
): Promise<void> {
  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText(botName, { exact: true }).first().click();
  await expect(page.getByTestId('bot-overview-page')).toBeVisible();
}

/**
 * 经由单 Bot 概览页（`/b/:botId`）进入该 Bot 的主对话工作台（`/s/:homeSessionId`）。
 */
export async function openBotHomeSession(
  page: Page,
  botName: string,
): Promise<void> {
  await openBotOverview(page, botName);
  const overview = page.getByTestId('bot-overview-page');
  const chatsTab = overview.getByTestId('bot-overview-tab-chats');
  if ((await chatsTab.getAttribute('aria-selected')) !== 'true') {
    await chatsTab.click();
  }
  const homeCard = overview
    .locator('[data-slot="session-thumbnail-card"][data-size="home"]')
    .first();
  await expect(homeCard).toBeVisible();
  await homeCard.click();
  await expect(page.getByTestId('session-workbench')).toBeVisible();
}

/**
 * 经由单 Bot 概览页（`/b/:botId`）的会话页签打开指定标题的历史会话（`/s/:sessionId`）。
 */
export async function openBotHistoryChat(
  page: Page,
  botName: string,
  sessionTitle: string,
): Promise<void> {
  await openBotOverview(page, botName);
  const overview = page.getByTestId('bot-overview-page');
  const chatsTab = overview.getByTestId('bot-overview-tab-chats');
  if ((await chatsTab.getAttribute('aria-selected')) !== 'true') {
    await chatsTab.click();
  }

  const targetSession = overview
    .locator(
      '[data-testid^="session-thumbnail-card-"], [data-testid^="bot-overview-session-row-"]',
    )
    .filter({ hasText: sessionTitle })
    .first();
  await expect(targetSession).toBeVisible();
  await targetSession.click();
  await expect(page.getByTestId('session-workbench')).toBeVisible();
}
