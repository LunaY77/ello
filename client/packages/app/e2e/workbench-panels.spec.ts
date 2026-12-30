import { expect, test, type Page } from '@playwright/test';

import {
  connectToShell,
  openBotHistoryChat,
  openBotOverview,
} from './connect-helper';
import {
  DEFAULT_WORKSPACE_FILES,
  seedStandardWorkspace,
  startGoServer,
  startMockOpenAIServer,
  trackBrowserErrors,
  type GoServerHandle,
  type MockOpenAIHandle,
} from './go-server-launcher';

async function resolvePrimaryShortcut(
  page: Page,
  key: string,
): Promise<string> {
  return page.evaluate((k) => {
    const navObj = navigator as Navigator & {
      userAgentData?: { platform?: string };
    };
    const mac = /mac/i.test(navObj.userAgentData?.platform ?? navObj.userAgent);
    return mac ? `Meta+${k}` : `Control+${k}`;
  }, key);
}

let server: GoServerHandle | null = null;
let mockOpenAI: MockOpenAIHandle | null = null;

test.afterEach(async () => {
  const activeServer = server;
  const activeMock = mockOpenAI;
  server = null;
  mockOpenAI = null;
  try {
    await activeServer?.stop();
  } finally {
    await activeMock?.stop();
  }
});

test('pure Bot-First sidebar, ⌘K workspace actions, Hand to bot, and D6 delete modal', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, {
    includeQaWatch: true,
    createWt5Session: true,
  });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const sidebar = page.getByTestId('chrome-sidebar');
  const botsSec = page.getByTestId('chrome-bots-section');

  // Pure Bot-First sidebar: zero Projects tree and zero sidebar WorktreeRows
  await expect(sidebar.getByText('项目', { exact: true })).toBeHidden();
  await expect(
    botsSec.getByText('Connectors daemon', { exact: true }),
  ).toBeHidden();
  await expect(botsSec.locator('[data-slot="worktree-row"]')).toHaveCount(0);

  // Open historical side chat via Bot Overview -> appears under Bot in left sidebar
  await openBotHistoryChat(page, 'Dev Lead', 'wt-5-connectors');
  const wt5Btn = botsSec
    .locator('[data-testid^="chrome-bot-session-"]')
    .filter({ hasText: 'wt-5-connectors' })
    .first();
  await expect(wt5Btn).toBeVisible();

  // Open 0ms ⌘K from top Search item and verify Create Worktree… action is reachable
  await page.getByTestId('chrome-nav-search').click();
  const palette = page.getByRole('dialog', { name: '命令面板' });
  await expect(palette).toBeVisible();
  await expect(palette.getByText('新建工作树…')).toBeVisible();
  await palette.getByRole('combobox').press('Escape');
  await expect(palette).toBeHidden();

  // Unified SessionHandoverDialog from TopBar session menu
  await page.getByTestId('chrome-session-menu-trigger').click();
  await page.getByTestId('handoff-trigger').click();
  const handDialog = page.getByRole('dialog');
  await expect(handDialog.getByText(/原会话记录完整保留/)).toBeVisible();
  await handDialog.getByRole('radio', { name: /Researcher/ }).click();
  await handDialog.getByTestId('handover-confirm-btn').click();
  await expect(handDialog).toBeHidden();

  // Bot Profile -> Overview tab -> single-step hard delete confirmation
  await openBotOverview(page, 'QA Watch');
  await page.getByTestId('bot-header-tab-overview').click();
  await expect(page.getByTestId('bot-config-view')).toBeVisible();
  await expect(page.getByTestId('general-paused-switch')).toBeVisible();
  await page.getByTestId('open-delete-bot-btn').click();

  const confirmBox = page.getByTestId('delete-bot-confirm-box');
  await expect(confirmBox).toBeVisible();
  await expect(
    confirmBox.getByRole('button', { name: '确认停用归档' }),
  ).toHaveCount(0);
  await confirmBox.getByTestId('confirm-delete-bot-btn').click();
  await expect(page.getByTestId('command-stage')).toBeVisible();
  await expect(botsSec.getByText('QA Watch')).toBeHidden();

  expect(failures).toEqual([]);
});

test('Bot overview config, rg Contents search, split Terminal (⌘J), and Usage FinOps + heatmap (⌘U)', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content: '已统计使用量并确认权限白名单正常。',
    usage: { prompt_tokens: 4200, completion_tokens: 180, total_tokens: 4380 },
  }));
  server = await startGoServer({
    extraEnv: {
      OPENAI_API_KEY: 'sk-local-go-e2e-mock',
      OPENAI_BASE_URL: mockOpenAI.url,
      ELLO_OPENAI_MODEL: 'gpt-5.2',
    },
    workspaceFiles: DEFAULT_WORKSPACE_FILES,
  });
  const seeded = await seedStandardWorkspace(server, {
    createAclSession: true,
  });

  // Execute one real Native turn so GET /v1/usage aggregates real cost, token, and heatmap rows.
  // Sample UTC dates before and after the turn to handle midnight UTC rollovers deterministically.
  const aclId = seeded.aclSessionId ?? '';
  const beforeUtc = new Date().toISOString().slice(0, 10);
  const turnResp = await server.sendMessage(aclId, '汇总权限模型与测试状态');
  expect(turnResp.status).toBe(202);
  await server.waitForSessionIdle(aclId, { minSeq: 2 });
  const afterUtc = new Date().toISOString().slice(0, 10);

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const sidebar = page.getByTestId('chrome-sidebar');
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // Verify right inspector and standalone Diff tab do not appear
  await expect(
    page.getByRole('button', { name: '变更', exact: true }),
  ).toHaveCount(0);
  await expect(page.getByTestId('inspector-tab-bar')).toHaveCount(0);

  // Open a File/Code tab in right split via TopBar '+' -> NewTabLauncher -> open real Go worktree Contents search
  await page.getByTestId('chrome-new-session').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-action-split-code').click();
  // Collapse sidebar so right code pane widens >=560px (or use compact actions) and open Contents search
  await page.getByTestId('chrome-toggle-sidebar').first().click();
  await page.getByRole('button', { name: '全文搜索' }).click();
  const searchInput = page.getByPlaceholder(/rg 全文检索/);
  await searchInput.fill('PermissionMode');
  await expect(page.getByText(/处匹配/)).toBeVisible();
  await page.getByTestId('chrome-toggle-sidebar').first().click();

  // Verify sidebar footer does not render a Terminal button; open split Terminal tab via ⌘J / Ctrl+J
  await expect(
    sidebar.getByRole('button', { name: '终端', exact: true }),
  ).toHaveCount(0);
  const terminalShortcut = await resolvePrimaryShortcut(page, 'j');
  await page.keyboard.press(terminalShortcut);
  const workspace = page.getByTestId('session-workbench');
  const terminalSection = workspace.getByRole('region', { name: '终端' });
  await expect(terminalSection).toBeVisible();

  await terminalSection
    .getByTestId('terminal-surface')
    .click({ button: 'right' });
  await page.getByRole('menuitem', { name: /左右分屏/ }).click();
  await expect(
    terminalSection.locator('[data-split-mode="horizontal"]'),
  ).toBeVisible();

  // Verify no bottom command input box exists
  await expect(terminalSection.getByPlaceholder(/pytest/)).toHaveCount(0);

  // Type a real long-running foreground command into the real Go PTY shell
  const firstPane = terminalSection.locator('[data-pty-pane]').first();
  await expect(firstPane.locator('.xterm')).toBeVisible();
  // Wait for PTY WebSocket connection and initial shell prompt before typing commands
  await expect(firstPane.getByText(/连接中|Connecting/)).toHaveCount(0);
  await expect(firstPane.getByRole('log')).toHaveText(/\S/, {
    timeout: 15_000,
  });
  await firstPane.locator('.xterm').click();
  await page.keyboard.type('sleep 30');
  await page.keyboard.press('Enter');
  await expect(firstPane.getByRole('button', { name: 'Ctrl+C' })).toBeVisible({
    timeout: 15_000,
  });

  // Verify split-pane status bar buttons [Ctrl+C] and [×] do not physically overlap
  const ctrlCBox = await firstPane
    .getByRole('button', { name: 'Ctrl+C' })
    .boundingBox();
  const closePaneBox = await firstPane
    .getByRole('button', { name: /关闭终端窗格/ })
    .boundingBox();
  expect(ctrlCBox).not.toBeNull();
  expect(closePaneBox).not.toBeNull();
  expect((ctrlCBox?.x ?? 0) + (ctrlCBox?.width ?? 0)).toBeLessThanOrEqual(
    (closePaneBox?.x ?? 0) + 1,
  );

  // Close active split pane -> triggers active-process confirmation guard
  await firstPane.getByRole('button', { name: /关闭终端窗格/ }).click();
  const guardDialog = page.getByRole('dialog');
  await expect(guardDialog.getByText('关闭正在运行的终端？')).toBeVisible();
  await guardDialog.getByRole('button', { name: '取消' }).click();
  await expect(guardDialog).toBeHidden();

  // Interrupt the running sleep process cleanly and wait for stopped state before navigating away
  await firstPane.getByRole('button', { name: 'Ctrl+C' }).click();
  await expect(firstPane.getByRole('button', { name: 'Ctrl+C' })).toBeHidden({
    timeout: 15_000,
  });

  // Zoom up to Bot profile and verify embedded Bot Config view
  await page.getByTestId('chrome-zoom-bot-sessions').click();
  await expect(page.getByTestId('bot-overview-page')).toBeVisible();
  await page.getByTestId('bot-header-tab-overview').click();
  await expect(page.getByTestId('bot-config-view')).toBeVisible();

  // Open embedded Usage section via ⌘U / Ctrl+U -> Settings /settings/usage + real Go UsageReportResponse
  const utcDatePattern = new RegExp([beforeUtc, afterUtc].join('|'));
  const usageShortcut = await resolvePrimaryShortcut(page, 'u');
  await page.keyboard.press(usageShortcut);
  const settingsPage = page.getByTestId('settings-page');
  await expect(settingsPage).toBeVisible();
  const usageSection = settingsPage.getByTestId('usage-section');
  await expect(usageSection).toBeVisible();
  await expect(
    usageSection.getByTestId('usage-section-kpi-grid'),
  ).toBeVisible();
  await expect(
    usageSection.getByTestId('usage-section-kpi-cost'),
  ).toBeVisible();
  await expect(
    usageSection.getByTestId('usage-section-kpi-tokens'),
  ).toBeVisible();
  await expect(
    usageSection.getByTestId('usage-section-kpi-cache'),
  ).toBeVisible();
  await expect(usageSection.getByTestId('usage-trend-card')).toBeVisible();
  await expect(usageSection.getByTestId('usage-heatmap-card')).toHaveCount(0);
  await expect(usageSection.getByTestId('usage-breakdown-card')).toBeVisible();
  await expect(usageSection.getByTestId('usage-limits-card')).toBeVisible();
  await usageSection.getByTestId('usage-breakdown-day').click();
  await expect(usageSection.getByText(utcDatePattern)).toBeVisible();
  await usageSection.getByTestId('usage-trend-tokens').click();
  await expect(
    usageSection.getByTestId('usage-limits-card').getByText('全局并发上限'),
  ).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(settingsPage).toBeHidden();

  expect(failures).toEqual([]);
});

test('ghostty-web terminal renderer activates cleanly via Settings without xterm fallback or console errors', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });

  const failures = trackBrowserErrors(page, server.url);
  const ghosttyRequests: string[] = [];
  page.on('request', (req) => {
    if (/vendor-ghostty/i.test(req.url())) ghosttyRequests.push(req.url());
  });

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // Default backend stays on xterm with zero ghostty chunk download
  const terminalShortcut = await resolvePrimaryShortcut(page, 'j');
  await page.keyboard.press(terminalShortcut);
  const firstPane = page.locator('[data-pty-pane]').first();
  await expect(firstPane).toHaveAttribute('data-terminal-backend', 'xterm');
  await expect(firstPane.locator('.xterm')).toBeVisible();
  expect(ghosttyRequests).toHaveLength(0);

  // Switch to ghostty-web via Settings -> Terminal
  await page.getByTestId('chrome-open-settings').click();
  const settingsPage = page.getByTestId('settings-page');
  await expect(settingsPage).toBeVisible();
  await settingsPage.getByTestId('chrome-settings-item-terminal').click();
  await settingsPage.getByTestId('terminal-renderer-engine-ghostty').click();
  await page.keyboard.press('Escape');
  await expect(settingsPage).toBeHidden();
  await page.keyboard.press(terminalShortcut);

  // Real Chromium ghostty-web activation: [data-terminal-backend="ghostty"], 0 .xterm nodes, canvas mounted
  const ghosttyPane = page.locator('[data-terminal-backend="ghostty"]').first();
  await expect(ghosttyPane).toBeVisible({ timeout: 15_000 });
  await expect(ghosttyPane.locator('canvas').first()).toBeVisible();
  await expect(ghosttyPane.locator('.xterm')).toHaveCount(0);
  expect(failures).toEqual([]);
});
