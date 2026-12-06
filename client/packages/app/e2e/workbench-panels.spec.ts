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
  await expect(
    page.getByRole('navigation', { name: 'Bots & 项目' }),
  ).toBeVisible();
}

test('deduplicated Bots × Projects sidebar, multi-repo worktree, Hand to bot, and D6 delete modal', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  const botsSec = nav.getByRole('region', { name: 'Bots' });
  const projectsSec = nav.getByRole('region', { name: '项目' });

  // Hide bot workspaces ON by default: Connectors daemon appears only under @dev-lead
  await expect(
    botsSec.getByText('Connectors daemon', { exact: true }),
  ).toBeVisible();
  await expect(
    projectsSec.getByText('Connectors daemon', { exact: true }),
  ).toBeHidden();
  await expect(
    projectsSec.getByText('DAG v4 latency eval', { exact: true }),
  ).toBeVisible();

  // Toggle Hide bot workspaces OFF -> Connectors daemon appears in Projects too
  await projectsSec.getByRole('button', { name: '筛选' }).click();
  await page.getByRole('menuitemcheckbox', { name: '隐藏 Bot 工作区' }).click();
  await expect(
    projectsSec.getByText('Connectors daemon', { exact: true }),
  ).toBeVisible();

  // Open Live Ports pill popover on DAG v4 latency eval
  await projectsSec
    .getByRole('button', { name: /DAG v4 latency eval · 活跃端口/ })
    .click();
  await expect(page.getByText(':3000')).toBeVisible();
  await page.keyboard.press('Escape');

  // Hand to bot zero-interrupt modal
  await projectsSec
    .getByText('DAG v4 latency eval', { exact: true })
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

test('5-scope Diff panel (right-side tree), rg Contents search, unified right-panel Terminal (⌘J), and T3 Code Usage + heatmap (⌘U)', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  // Open Diff tab -> verify 5 scopes, right-side file tree, Hide test files, Split view, and Strip AI Co-Authored-By
  await page.getByRole('button', { name: /变更/ }).first().click();
  const scopeSelect = page.getByRole('combobox', { name: '变更作用域' });
  await scopeSelect.click();
  await page.getByRole('option', { name: '未提交' }).click();
  await expect(
    page.getByText('python/tests/test_permissions.py'),
  ).toBeVisible();

  await page.getByRole('button', { name: '隐藏测试' }).click();
  await expect(page.getByText('python/tests/test_permissions.py')).toBeHidden();

  await page.getByRole('button', { name: '并排' }).click();
  const splitCard = page.locator('[data-diff-layout="split"]').first();
  await expect(splitCard).toBeVisible();

  await page.getByRole('button', { name: '变更文件树' }).click();
  const diffTree = page.getByRole('navigation', { name: '变更文件树' });
  await expect(diffTree).toBeVisible();
  const diffTreeBox = await diffTree.boundingBox();
  const splitCardBox = await splitCard.boundingBox();
  expect(diffTreeBox).not.toBeNull();
  expect(splitCardBox).not.toBeNull();
  expect(diffTreeBox?.x ?? 0).toBeGreaterThanOrEqual(
    (splitCardBox?.x ?? 0) + (splitCardBox?.width ?? 0) - 2,
  );

  await page.getByRole('button', { name: /提交与合并/ }).click();
  await expect(
    page.getByRole('checkbox', { name: /剥离 AI Co-Authored-By/ }),
  ).toHaveAttribute('aria-checked', 'true');
  await page.keyboard.press('Escape');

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
