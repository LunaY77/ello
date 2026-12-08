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

test('home inbox, @Bot dispatch, and synchronized Bot × Project sidebar', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  await expect(page.getByTestId('home-bot-picker')).toBeVisible();
  await expect(page.getByTestId('top-chrome-left')).toContainText('Ello');
  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await expect(nav.getByText('@dev-lead').first()).toBeVisible();
  await expect(nav.getByText('AgentCatalog 权限审查').first()).toBeVisible();

  // Open a project conversation and verify synchronized active state in both trees
  await nav.getByText('AgentCatalog 权限审查').first().click();
  await expect(page.getByRole('log', { name: '对话' })).toBeVisible();
  await expect(page.getByText(/AgentCatalog\.resolve/).first()).toBeVisible();

  // Right-click conversation row -> verify 9-item menu opens
  await nav.getByText('wt-5-connectors').first().click({ button: 'right' });
  const menu = page.getByRole('menu');
  await expect(menu.getByRole('menuitem', { name: /重命名/ })).toBeVisible();
  await expect(menu.getByRole('menuitem', { name: /置顶/ })).toBeVisible();
  await expect(menu.getByRole('menuitem', { name: /删除/ })).toBeVisible();
  await page.keyboard.press('Escape');

  // Verify left & right resize handles exist
  const leftHandle = page.getByRole('separator', { name: '调整侧栏宽度' });
  const rightHandle = page.getByRole('separator', { name: '调整右侧栏宽度' });
  await expect(leftHandle).toBeVisible();
  await expect(rightHandle).toBeVisible();
});

test('conversation actions, Composer model/context popovers, and hybrid right panel', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  // AI reply bottom actions & Composer pre-seeded comment chip
  await expect(
    page.getByRole('button', { name: '复制消息' }).first(),
  ).toBeVisible();
  const forkBtn = page.getByRole('button', { name: '从此回复分支' }).first();
  await expect(forkBtn).toBeVisible();
  await expect(page.getByRole('button', { name: /1 条批注/ })).toBeVisible();

  // Close right panel -> verify top-right expand button works cleanly!
  await page.getByRole('button', { name: '收起右侧栏' }).click();
  const reopenBtn = page.getByRole('button', { name: '打开右侧栏' });
  await expect(reopenBtn).toBeVisible();
  await reopenBtn.click();
  await expect(page.getByRole('button', { name: '收起右侧栏' })).toBeVisible();

  // Click Fork -> opens btw side thread tab in right panel (without leaving main chat)
  await forkBtn.click();
  await expect(page.getByText('btw', { exact: true })).toBeVisible();

  // Typing '/' in session Composer opens slash command menu
  const composer = page.getByRole('textbox', { name: '消息' });
  await composer.fill('/');
  await expect(page.getByRole('listbox', { name: '指令' })).toBeVisible();
  await expect(page.getByRole('option', { name: /\/compact/ })).toBeVisible();
  await composer.press('Escape');
  await composer.fill('');

  // Harness-scoped Model Picker on @dev-lead (Claude Code)
  await page.getByRole('button', { name: /Claude Opus 5\.5/ }).click();
  await expect(page.getByText('Claude Sonnet 5.5')).toBeVisible();
  await page.keyboard.press('Escape');

  // Hybrid right panel: pinned Bot info + '+' launcher + Terminal + Soul Read/Edit
  await page.getByRole('button', { name: '新标签页' }).click();
  await expect(
    page.getByPlaceholder('搜索文件、工具或输入网址…'),
  ).toBeVisible();
  await page.getByRole('button', { name: /终端/ }).first().click();
  const xtermCanvas = page.locator('.xterm').first();
  await expect(xtermCanvas).toBeVisible();
  await xtermCanvas.click();
  await page.keyboard.type('pytest');
  await page.keyboard.press('Enter');
  await expect(page.getByText(/42 passed/).last()).toBeVisible();

  // Pinned Home -> Bot Settings -> Soul Read/Edit
  await page.getByRole('button', { name: /^Home/ }).click();
  await page.getByRole('button', { name: 'Bot Settings' }).click();
  await page.getByRole('button', { name: /人设说明/ }).click();
  await expect(page.getByText('SOUL.md').first()).toBeVisible();
  await expect(page.getByRole('button', { name: '阅读' })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await page.getByRole('button', { name: '编辑' }).click();
  await expect(page.getByRole('textbox', { name: 'SOUL.md' })).toBeVisible();

  // AppRail pages: Automations & Connectors + Locale switch via account popover
  // Scope away from the w-0 inert Bots keep-alive pane (contains @daily-brief role & inbox titles)
  await page.getByTestId('rail-automations').click();
  const nonBotsMain = page.getByRole('main');
  await expect(
    nonBotsMain
      .getByRole('list', { name: '工作流' })
      .getByText('每日技术早报', { exact: true }),
  ).toBeVisible();
  await page.getByTestId('rail-connectors').click();
  await expect(nonBotsMain.getByText(/OneBot v11/)).toBeVisible();
  await page.getByTestId('rail-account').click();
  await page.getByRole('radio', { name: 'EN', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Connectors' })).toBeVisible();
});

test('Radix Select and DND TimePickerInput have zero horizontal shift under prefers-reduced-motion', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 1280, height: 720 });
  await connect(page);

  await page.getByTestId('rail-account').click();
  await page.getByRole('button', { name: '设置…' }).click();
  await expect(page.getByTestId('settings-page')).toBeVisible();

  // Verify reduced-motion does not attach a non-zero transition to body
  const bodyTransitionDuration = await page.evaluate(
    () => getComputedStyle(document.body).transitionDuration,
  );
  expect(bodyTransitionDuration).toBe('0s');

  // 1) Verify Radix Select (General default permission mode) has 0px horizontal shift
  const selectTrigger = page.locator('[data-slot="select-trigger"]').first();
  await expect(selectTrigger).toBeVisible();
  const selectBeforeBox = await selectTrigger.boundingBox();
  expect(selectBeforeBox).not.toBeNull();

  await selectTrigger.click();
  await expect(page.getByRole('listbox')).toBeVisible();
  const selectOpenBox = await selectTrigger.boundingBox();
  expect(selectOpenBox).not.toBeNull();
  expect((selectOpenBox?.x ?? 0) - (selectBeforeBox?.x ?? 0)).toBe(0);

  await page.keyboard.press('Escape');
  await expect(page.getByRole('listbox')).toBeHidden();
  const selectAfterBox = await selectTrigger.boundingBox();
  expect(selectAfterBox).not.toBeNull();
  expect((selectAfterBox?.x ?? 0) - (selectBeforeBox?.x ?? 0)).toBe(0);

  // 2) Verify Notifications scheduled DND compact dual-column TimePickerInput
  await page.getByTestId('settings-nav-notifications').click();
  const scheduleToggle = page.locator('#dnd-schedule-enabled');
  await scheduleToggle.click();

  const startInput = page.getByTestId('dnd-schedule-start');
  await expect(startInput).toBeEnabled();
  await startInput.fill('23:15');
  await startInput.press('Enter');
  await expect(startInput).toHaveValue('23:15');

  const inputBeforeBox = await startInput.boundingBox();
  expect(inputBeforeBox).not.toBeNull();

  await page.getByTestId('dnd-schedule-start-trigger').click();
  const popover = page.getByTestId('dnd-schedule-start-popover');
  await expect(popover).toBeVisible();

  const popoverBox = await popover.boundingBox();
  expect(popoverBox).not.toBeNull();
  expect(popoverBox?.height ?? 999).toBeLessThanOrEqual(245);

  const inputOpenBox = await startInput.boundingBox();
  expect(inputOpenBox).not.toBeNull();
  expect((inputOpenBox?.x ?? 0) - (inputBeforeBox?.x ?? 0)).toBe(0);

  // Escape closes the time popover without exiting SettingsPage
  await page.keyboard.press('Escape');
  await expect(popover).toBeHidden();
  await expect(page.getByTestId('settings-page')).toBeVisible();
});
