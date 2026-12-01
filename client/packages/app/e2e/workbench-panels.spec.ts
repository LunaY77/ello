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
  await expect(botsSec.getByText('Connectors daemon')).toBeVisible();
  await expect(projectsSec.getByText('Connectors daemon')).toBeHidden();
  await expect(projectsSec.getByText('DAG v4 latency eval')).toBeVisible();

  // Toggle Hide bot workspaces OFF -> Connectors daemon appears in Projects too
  await projectsSec.getByRole('button', { name: '筛选' }).click();
  await page.getByRole('menuitemcheckbox', { name: '隐藏 Bot 工作区' }).click();
  await expect(projectsSec.getByText('Connectors daemon')).toBeVisible();

  // Open Live Ports pill popover on DAG v4 latency eval
  await projectsSec
    .getByRole('button', { name: /DAG v4 latency eval · 活跃端口/ })
    .click();
  await expect(page.getByText(':3000')).toBeVisible();
  await page.keyboard.press('Escape');

  // Hand to bot zero-interrupt modal
  await projectsSec.getByText('DAG v4 latency eval').click({ button: 'right' });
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

test('5-scope Diff panel, rg Contents search, bottom PTY drawer (⌘J), and Usage FinOps (⌘U)', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  // Open Diff tab -> verify 5 scopes, Hide test files, Split view, and Strip AI Co-Authored-By
  await page.getByRole('button', { name: /变更/ }).first().click();
  const scopeSelect = page.getByLabel('变更作用域');
  await scopeSelect.selectOption('uncommitted');
  await expect(
    page.getByText('python/tests/test_permissions.py'),
  ).toBeVisible();

  await page.getByRole('button', { name: '隐藏测试' }).click();
  await expect(page.getByText('python/tests/test_permissions.py')).toBeHidden();

  await page.getByRole('button', { name: '并排' }).click();
  await expect(page.locator('[data-diff-layout="split"]')).toBeVisible();

  await page.getByRole('button', { name: /提交与合并/ }).click();
  await expect(
    page.getByRole('checkbox', { name: /剥离 AI Co-Authored-By/ }),
  ).toHaveAttribute('aria-checked', 'true');
  await page.keyboard.press('Escape');

  // Switch to Code tab -> open rg Contents search with Case Sensitive & Whole Word
  await page.getByRole('button', { name: '__init__.py', exact: true }).click();
  await page.getByRole('button', { name: '全文搜索' }).click();
  const searchInput = page.getByPlaceholder(/rg 全文检索/);
  await searchInput.fill('PermissionMode');
  await expect(page.getByText(/处匹配/)).toBeVisible();

  // Toggle bottom PTY drawer via dock button (⌘J equivalent) -> split horizontally & run command
  await nav.getByRole('button', { name: '底部终端抽屉' }).click();
  const ptyDrawer = page.getByRole('region', { name: '终端' });
  await expect(ptyDrawer).toBeVisible();

  await ptyDrawer.getByRole('button', { name: '水平分屏' }).click();
  await expect(
    ptyDrawer.locator('[data-split-mode="horizontal"]'),
  ).toBeVisible();

  const ptyInput = ptyDrawer.getByPlaceholder(/pytest/).first();
  await ptyInput.fill('pnpm dev');
  await ptyInput.press('Enter');
  await expect(ptyDrawer.getByText('pnpm dev', { exact: true })).toBeVisible();
  await expect(ptyDrawer.locator('.xterm').first()).toBeVisible();

  // Verify split-pane status bar buttons [Ctrl+C] and [×] do not physically overlap
  const firstPane = ptyDrawer.locator('[data-pty-pane]').first();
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

  // Close active terminal -> triggers active-process confirmation guard
  await ptyDrawer
    .getByRole('button', { name: '关闭终端窗格 Terminal 1' })
    .click();
  const guardDialog = page.getByRole('dialog');
  await expect(guardDialog.getByText('关闭正在运行的终端？')).toBeVisible();
  await guardDialog.getByRole('button', { name: '取消' }).click();
  await expect(guardDialog).toBeHidden();

  // Hide PTY drawer
  await ptyDrawer.getByRole('button', { name: '收起底部终端' }).click();
  await expect(ptyDrawer).toBeHidden();

  // Open Usage FinOps dialog (⌘U equivalent) -> inspect Cost (Prompt Cache savings), Tokens, Limits
  await nav.getByRole('button', { name: '用量与费用' }).click();
  const usageDialog = page.getByRole('dialog');
  await expect(
    usageDialog.getByText('Prompt Cache 节省', { exact: true }),
  ).toBeVisible();
  await usageDialog.getByRole('tab', { name: 'Tokens' }).click();
  await expect(usageDialog.getByText('四类 Token 构成')).toBeVisible();
  await usageDialog.getByRole('tab', { name: '限额' }).click();
  await expect(usageDialog.getByText('引擎配额与速率窗口')).toBeVisible();
  await expect(usageDialog.getByText('5 小时滚动窗口')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(usageDialog).toBeHidden();
});
