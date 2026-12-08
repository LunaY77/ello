import { expect, test, type Page } from '@playwright/test';

import {
  SHELL_TOKEN,
  SHELL_URL,
  startFakeShell,
  type FakeShell,
} from './fake-shell';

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

test('pure Bot-First sidebar, ⌘K workspace actions, Hand to bot, and D6 delete modal', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  const botsSec = nav.getByRole('region', { name: 'Bots' });

  // Pure Bot-First sidebar: zero Projects tree and zero sidebar WorktreeRows
  await expect(nav.getByText('项目', { exact: true })).toBeHidden();
  await expect(
    botsSec.getByText('Connectors daemon', { exact: true }),
  ).toBeHidden();
  await expect(botsSec.locator('[data-slot="worktree-row"]')).toHaveCount(0);
  await expect(
    botsSec.getByText('wt-5-connectors', { exact: true }),
  ).toBeVisible();

  // Open 0ms ⌘K from top Search bar and verify Create Worktree… action is reachable
  await nav.getByTestId('sidebar-search-trigger').click();
  const palette = page.getByRole('dialog', { name: '命令面板' });
  await expect(palette).toBeVisible();
  await expect(palette.getByText('新建工作树…')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(palette).toBeHidden();

  // Hand to bot zero-interrupt modal from a Bot-owned side chat session
  await botsSec
    .getByText('wt-5-connectors', { exact: true })
    .click({ button: 'right' });
  await page.getByRole('menuitem', { name: '移交给 Bot…' }).click();
  const handDialog = page.getByRole('dialog');
  await expect(handDialog.getByText(/运行中的 Agent 不会中断/)).toBeVisible();
  await handDialog.getByRole('radio', { name: /@researcher/ }).click();
  await handDialog.getByRole('button', { name: /确认移交/ }).click();
  await expect(handDialog).toBeHidden();

  // Bot context menu -> D6 Two-Step Delete modal (Archive recommended vs Hard delete & reassign)
  await botsSec.getByText('@qa-watch').click({ button: 'right' });
  const menu = page.getByRole('menu');
  await expect(menu.getByRole('menuitem', { name: '恢复 Bot' })).toBeVisible();
  await expect(
    menu.getByRole('menuitemcheckbox', { name: '静音通知' }),
  ).toBeVisible();
  await menu.getByRole('menuitem', { name: '删除 Bot…' }).click();

  const deleteDialog = page.getByRole('dialog');
  await expect(
    deleteDialog.getByRole('radio', { name: /停用归档（推荐）/ }),
  ).toBeChecked();
  await deleteDialog.getByRole('button', { name: '下一步' }).click();
  await deleteDialog.getByRole('button', { name: '确认停用归档' }).click();
  await expect(deleteDialog).toBeHidden();
  await expect(botsSec.getByText('@qa-watch')).toBeHidden();
});

test('Pure Bot Home / Bot Settings, zero Diff tab, rg Contents search, unified right-panel Terminal (⌘J), and T3 Code Usage + heatmap (⌘U)', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  // Verify legacy Diff tab ("变更") is completely removed and pure Bot Home renders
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

  // Open a Code tab via '+' launcher -> open rg Contents search with Case Sensitive & Whole Word
  await page.getByRole('button', { name: '新标签页' }).click();
  const launcherSearch = page.getByPlaceholder('搜索文件、工具或输入网址…');
  await launcherSearch.fill('__init__.py');
  await page
    .getByRole('button', { name: /__init__\.py/ })
    .first()
    .click();
  await page.getByRole('button', { name: '全文搜索' }).click();
  const searchInput = page.getByPlaceholder(/rg 全文检索/);
  await searchInput.fill('PermissionMode');
  await expect(page.getByText(/处匹配/)).toBeVisible();

  // Verify sidebar bottom dock does not render a Terminal button; toggle unified right-panel Terminal tab via ⌘J / Ctrl+J
  await expect(
    nav.getByRole('button', { name: '终端', exact: true }),
  ).toHaveCount(0);
  const terminalShortcut = await resolvePrimaryShortcut(page, 'j');
  await page.keyboard.press(terminalShortcut);
  const rightAside = page.getByRole('complementary', { name: '右侧栏' });
  const terminalSection = rightAside.getByRole('region', { name: '终端' });
  await expect(terminalSection).toBeVisible();

  await terminalSection.getByRole('button', { name: '水平分屏' }).click();
  await expect(
    terminalSection.locator('[data-split-mode="horizontal"]'),
  ).toBeVisible();

  // Verify no bottom command input box exists (Red Box 3 eliminated)
  await expect(terminalSection.getByPlaceholder(/pytest/)).toHaveCount(0);

  // Type directly into the xterm canvas to start a long-running process
  const firstPane = terminalSection.locator('[data-pty-pane]').first();
  await expect(firstPane.locator('.xterm')).toBeVisible();
  await firstPane.locator('.xterm').click();
  await page.keyboard.type('pnpm dev');
  await page.keyboard.press('Enter');
  await expect(firstPane.getByText('pnpm dev', { exact: true })).toBeVisible();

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

  // Press ⌘J / Ctrl+J again -> cleanly collapses right panel
  await page.keyboard.press(terminalShortcut);
  await expect(terminalSection).toBeHidden();

  // Open Usage FinOps dialog (⌘U equivalent via C07 StatusBar quota chip) -> T3 Code layout + GitHub Activity heatmap + Tokens + Limits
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
  await expect(usageDialog.getByText('2026-12-01')).toBeVisible();
  await usageDialog.getByRole('tab', { name: 'Tokens' }).click();
  await expect(
    usageDialog.getByRole('img', { name: '按类型 Tokens' }),
  ).toBeVisible();
  await usageDialog.getByRole('tab', { name: '限额' }).click();
  await expect(usageDialog.getByText('订阅配额窗口')).toBeVisible();
  await expect(usageDialog.getByText('Claude 5h Window')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(usageDialog).toBeHidden();
});
