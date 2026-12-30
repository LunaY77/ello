import { expect, type Page } from '@playwright/test';

/**
 * 通过 ConnectScreen 的次级折叠入口（「手动填写地址与 Token」）连接到真实 Go `ello-server`，
 * 并等待推开式侧栏、顶部导航栏与首页全览画布出现。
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
  await expect(page.getByTestId('chrome-sidebar')).toBeVisible();
  await expect(page.getByTestId('chrome-topbar')).toBeVisible();
}

/**
 * 确保推开式侧栏处于固定展开态，便于直接点击 Bots 列表与底栏入口。
 */
export async function ensureSidebarExpanded(page: Page): Promise<void> {
  const sidebar = page.getByTestId('chrome-sidebar');
  await expect(sidebar).toBeVisible();
  const state = await sidebar.getAttribute('data-visual-state');
  if (state === 'collapsed') {
    await page.getByTestId('chrome-toggle-sidebar').first().click();
    await expect(sidebar).toHaveAttribute('data-visual-state', 'pinned');
  }
}

/**
 * 经由全页设置的外观分区切换界面语言后按 Escape 返回原工作区。
 */
export async function switchLocaleViaSettings(
  page: Page,
  locale: 'zh-CN' | 'en',
): Promise<void> {
  await ensureSidebarExpanded(page);
  await page.getByTestId('chrome-open-settings').click();
  const settingsPage = page.getByTestId('settings-page');
  await expect(settingsPage).toBeVisible();
  const appearanceNav = settingsPage.getByTestId(
    'chrome-settings-item-appearance',
  );
  if (await appearanceNav.isVisible()) {
    await appearanceNav.click();
  } else {
    const mobileSelect = settingsPage.locator('[data-slot="select-trigger"]');
    await mobileSelect.click();
    await page.getByRole('option', { name: /外观|Appearance/ }).click();
  }
  await settingsPage
    .getByRole('button', {
      name: locale === 'en' ? 'English' : '简体中文',
      exact: true,
    })
    .click();
  await page.keyboard.press('Escape');
  await expect(settingsPage).toBeHidden();
}

/**
 * 点击左侧栏 Bot 行右侧 `⚙` 按钮进入单层「Bot 档案、记忆与技能」页（`/b/:botId`）。
 */
export async function openBotOverview(
  page: Page,
  botName: string,
): Promise<void> {
  await ensureSidebarExpanded(page);
  const botsSection = page.getByTestId('chrome-bots-section');
  const botRow = botsSection
    .locator('[data-testid^="chrome-bot-row-"]')
    .filter({ hasText: botName })
    .first();
  await expect(botRow).toBeVisible();
  const botId = await botRow.getAttribute('data-bot-id');
  await botRow.hover();
  if (botId) {
    await botsSection.getByTestId(`chrome-bot-profile-${botId}`).click();
  } else {
    const shell = botsSection
      .locator('[data-testid^="chrome-bot-shell-"]')
      .filter({ hasText: botName })
      .first();
    await shell.locator('[data-testid^="chrome-bot-profile-"]').first().click();
  }
  await expect(page.getByTestId('bot-overview-page')).toBeVisible();
}

/**
 * 经由 `⌘K` 命令面板精确进入该 Bot 的主对话工作台（`/s/:homeSessionId`）。
 */
export async function openBotHomeSession(
  page: Page,
  botName: string,
): Promise<void> {
  await ensureSidebarExpanded(page);
  await page.getByTestId('chrome-nav-search').click();
  const palette = page.getByRole('dialog', {
    name: /命令面板|Command Palette/i,
  });
  await expect(palette).toBeVisible();
  const input = palette.getByRole('combobox');
  await input.fill(botName);

  const sessionOptions = palette
    .locator('[data-palette-group="sessions"]')
    .filter({ hasText: botName });
  await expect(sessionOptions.first()).toBeVisible();
  const homeOption = sessionOptions
    .filter({ has: page.locator('svg.lucide-house, svg.lucide-home') })
    .first();
  if ((await homeOption.count()) > 0) {
    await homeOption.click();
  } else {
    await sessionOptions.first().click();
  }
  await expect(palette).toBeHidden();
  await expect(page.getByTestId('session-workbench')).toBeVisible();
}

/**
 * 打开指定标题的历史会话（优先点击左侧栏已展开的子会话行，否则经 `⌘K` 精确直达 `/s/:sessionId`）。
 */
export async function openBotHistoryChat(
  page: Page,
  _botName: string,
  sessionTitle: string,
): Promise<void> {
  await ensureSidebarExpanded(page);
  const sidebarSession = page
    .getByTestId('chrome-bots-section')
    .locator('[data-testid^="chrome-bot-session-"]')
    .filter({ hasText: sessionTitle })
    .first();
  if (await sidebarSession.isVisible()) {
    await sidebarSession.click();
    await expect(page.getByTestId('session-workbench')).toBeVisible();
    return;
  }

  await page.getByTestId('chrome-nav-search').click();
  const palette = page.getByRole('dialog', {
    name: /命令面板|Command Palette/i,
  });
  await expect(palette).toBeVisible();
  const input = palette.getByRole('combobox');
  await input.fill(sessionTitle);
  const targetOption = palette
    .locator('[data-palette-group="sessions"]')
    .filter({ hasText: sessionTitle })
    .first();
  await expect(targetOption).toBeVisible();
  await targetOption.click();
  await expect(palette).toBeHidden();
  await expect(page.getByTestId('session-workbench')).toBeVisible();
}
