import { expect, test, type Page } from '@playwright/test';

import { connectToShell, openBotHistoryChat } from './connect-helper';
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

  const nav = page.getByRole('navigation', { name: 'Bots' });
  const botsSec = nav.getByRole('region', { name: 'Bots' });

  // Pure Bot-First sidebar: zero Projects tree and zero sidebar WorktreeRows
  await expect(nav.getByText('项目', { exact: true })).toBeHidden();
  await expect(
    botsSec.getByText('Connectors daemon', { exact: true }),
  ).toBeHidden();
  await expect(botsSec.locator('[data-slot="worktree-row"]')).toHaveCount(0);

  // Open historical side chat via right-panel Chats -> appears under Bot in left sidebar
  await openBotHistoryChat(page, 'Dev Lead', 'wt-5-connectors');
  const wt5Link = botsSec.getByRole('link', { name: 'wt-5-connectors' });
  await expect(wt5Link).toBeVisible();

  // Open 0ms ⌘K from top Search bar and verify Create Worktree… action is reachable
  await nav.getByTestId('sidebar-search-trigger').click();
  const palette = page.getByRole('dialog', { name: '命令面板' });
  await expect(palette).toBeVisible();
  await expect(palette.getByText('新建工作树…')).toBeVisible();
  await palette.getByRole('combobox').press('Escape');
  await expect(palette).toBeHidden();

  // Unified SessionHandoverDialog from a Bot-owned side chat session
  await wt5Link.click({ button: 'right' });
  await page.getByRole('menuitem', { name: '移交会话…' }).click();
  const handDialog = page.getByRole('dialog');
  await expect(handDialog.getByText(/原会话记录完整保留/)).toBeVisible();
  await handDialog.getByRole('radio', { name: /Researcher/ }).click();
  await handDialog.getByTestId('handover-confirm-btn').click();
  await expect(handDialog).toBeHidden();

  // Bot context menu -> single-step hard delete modal (no half-baked archive option)
  await botsSec.getByText('QA Watch').click({ button: 'right' });
  const menu = page.getByRole('menu');
  await expect(menu.getByRole('menuitem', { name: '恢复 Bot' })).toBeVisible();
  await expect(
    menu.getByRole('menuitemcheckbox', { name: '静音通知' }),
  ).toBeVisible();
  await menu.getByRole('menuitem', { name: '删除 Bot…' }).click();

  const deleteDialog = page.getByRole('dialog');
  await expect(
    deleteDialog.getByRole('button', { name: '确认停用归档' }),
  ).toHaveCount(0);
  await expect(
    deleteDialog.getByRole('button', { name: '取消' }),
  ).toBeFocused();
  await expect(deleteDialog.getByLabel('资产移交目标 Bot')).toBeVisible();
  await deleteDialog.getByRole('button', { name: '确认删除并移交' }).click();
  await expect(deleteDialog).toBeHidden();
  await expect(botsSec.getByText('QA Watch')).toBeHidden();

  expect(failures).toEqual([]);
});

test('Pure Bot Home / Bot Settings, zero Diff tab, rg Contents search, unified right-panel Terminal (⌘J), and T3 Code Usage + heatmap (⌘U)', async ({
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
  const aclId = seeded.aclSessionId ?? '';
  const turnResp = await server.sendMessage(aclId, '汇总权限模型与测试状态');
  expect(turnResp.status).toBe(202);
  await server.waitForSessionIdle(aclId, { minSeq: 2 });

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // Verify removed Diff tab ("变更") does not appear and pure Bot Home renders
  await expect(
    page.getByRole('button', { name: '变更', exact: true }),
  ).toHaveCount(0);
  await expect(page.getByTestId('bot-home-header')).toBeVisible();

  // Drill into Bot Settings via ⚙️ and return via Escape
  await page.getByRole('button', { name: 'Bot Settings' }).click();
  const settingsView = page.getByTestId('bot-settings-view');
  await expect(settingsView).toBeVisible();
  await settingsView.focus();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('bot-home-header')).toBeVisible();

  // Open a File/Code tab via top SpaceTabBar '+' full-page launcher -> open real Go worktree Contents search
  await page.getByTestId('space-tab-add-primary').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-split-open-file').click();
  await page.getByRole('button', { name: '全文搜索' }).click();
  const searchInput = page.getByPlaceholder(/rg 全文检索/);
  await searchInput.fill('PermissionMode');
  await expect(page.getByText(/处匹配/)).toBeVisible();

  // Verify sidebar bottom dock does not render a Terminal button; open Bot Space Terminal tab via ⌘J / Ctrl+J
  await expect(
    nav.getByRole('button', { name: '终端', exact: true }),
  ).toHaveCount(0);
  const terminalShortcut = await resolvePrimaryShortcut(page, 'j');
  await page.keyboard.press(terminalShortcut);
  const workspace = page.getByTestId('bot-space-workspace');
  const terminalSection = workspace.getByRole('region', { name: '终端' });
  await expect(terminalSection).toBeVisible();

  await terminalSection.getByRole('button', { name: '水平分屏' }).click();
  await expect(
    terminalSection.locator('[data-split-mode="horizontal"]'),
  ).toBeVisible();

  // Verify no bottom command input box exists
  await expect(terminalSection.getByPlaceholder(/pytest/)).toHaveCount(0);

  // Type a real long-running foreground command into the real Go PTY shell
  const firstPane = terminalSection.locator('[data-pty-pane]').first();
  await expect(firstPane.locator('.xterm')).toBeVisible();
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

  // Interrupt the running sleep process cleanly so shell returns idle before teardown
  await firstPane.getByRole('button', { name: 'Ctrl+C' }).click();

  // Switch back to pinned Home tab cleanly (terminal stays alive in persistent pool)
  await page.getByTestId('space-tab-pinned-home').click();

  // Open Usage FinOps dialog via StatusBar quota chip -> T3 Code layout + real Go UsageReportResponse
  const todayUtc = new Date().toISOString().slice(0, 10);
  await page.getByTestId('status-quota-chip').click();
  const usageDialog = page.getByRole('dialog');
  await expect(
    usageDialog.getByRole('img', { name: '每日费用' }),
  ).toBeVisible();
  await expect(usageDialog.getByRole('grid', { name: '活跃度' })).toBeVisible();
  await expect(
    usageDialog.getByText('缓存节省', { exact: true }),
  ).toBeVisible();
  await usageDialog.getByRole('button', { name: '按日' }).click();
  await expect(usageDialog.getByText(todayUtc)).toBeVisible();
  await usageDialog.getByRole('tab', { name: 'Tokens' }).click();
  await expect(
    usageDialog.getByRole('img', { name: '按类型 Tokens' }),
  ).toBeVisible();
  await usageDialog.getByRole('tab', { name: '限额' }).click();
  await expect(usageDialog.getByText('Global concurrent runs')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(usageDialog).toBeHidden();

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
  await page.getByTestId('rail-account').click();
  await page.getByRole('button', { name: /^设置…/ }).click();
  const settingsPage = page.getByTestId('settings-page');
  await expect(settingsPage).toBeVisible();
  await settingsPage.getByTestId('settings-nav-terminal').click();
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
