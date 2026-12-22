import { expect, test } from '@playwright/test';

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

test('home inbox, @Bot dispatch, and synchronized Bot × Project sidebar', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content:
      '已审查 `python/ello/agents/__init__.py`：`AgentCatalog.resolve()` 已按 `PermissionMode` 过滤工具列表。',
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
    createWt5Session: true,
  });

  // Seed one real turn on AgentCatalog session so transcript renders real assistant content.
  const aclId = seeded.aclSessionId ?? '';
  const msgResp = await server.sendMessage(
    aclId,
    '审查 AgentCatalog.resolve 权限',
  );
  expect(msgResp.status).toBe(202);
  await server.waitForSessionIdle(aclId, { minSeq: 2 });

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await expect(page.getByTestId('home-bot-picker')).toBeVisible();
  await expect(page.getByTestId('top-chrome-left')).toContainText('Ello');
  const nav = page.getByRole('navigation', { name: 'Bots' });
  await expect(nav.getByText('Dev Lead').first()).toBeVisible();

  // Open historical sessions from right-panel Chats -> they appear in left sidebar as open workspace tabs
  await openBotHistoryChat(page, 'Dev Lead', 'wt-5-connectors');
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  await expect(nav.getByText('AgentCatalog 权限审查').first()).toBeVisible();
  await expect(nav.getByText('wt-5-connectors').first()).toBeVisible();

  await expect(page.getByRole('log', { name: '对话' })).toBeVisible();
  await expect(page.getByText(/AgentCatalog\.resolve/).first()).toBeVisible();

  // Right-click open conversation row -> verify context menu opens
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

  expect(failures).toEqual([]);
});

test('conversation actions, Composer model/context popovers, and hybrid right panel', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content: '已确认 `AgentCatalog.resolve()` 与权限白名单一致。',
  }));
  server = await startGoServer({
    extraEnv: {
      OPENAI_API_KEY: 'sk-local-go-e2e-mock',
      OPENAI_BASE_URL: mockOpenAI.url,
      ELLO_OPENAI_MODEL: 'gpt-5.2',
      GEMINI_API_KEY: 'gm-local-go-e2e-mock',
    },
    workspaceFiles: DEFAULT_WORKSPACE_FILES,
  });
  const seeded = await seedStandardWorkspace(server, {
    createAclSession: true,
    includeDailyBrief: true,
    devLeadModel: 'openai',
  });
  const aclId = seeded.aclSessionId ?? '';

  // Seed 1 real turn, 1 real code comment, and 1 real workflow on Go ello-server.
  const turnResp = await server.sendMessage(aclId, '核查 AgentCatalog 权限');
  expect(turnResp.status).toBe(202);
  await server.waitForSessionIdle(aclId, { minSeq: 2 });

  const cmtResp = await server.apiJson('POST', '/v1/code-comments', {
    project_id: seeded.projectId,
    worktree_id: seeded.worktreeId,
    session_id: aclId,
    file_path: 'python/ello/agents/permissions.py',
    start_line: 12,
    end_line: 16,
    body: '确认 ASK 模式仅放行只读工具',
  });
  expect(cmtResp.status).toBe(201);

  const wfResp = await server.apiJson('POST', '/v1/workflows', {
    name: '每日技术早报',
    bot_id: seeded.dailyBrief?.id ?? seeded.devLead.id,
    trigger_kind: 'cron',
    schedule_expr: '0 9 * * *',
    timezone: 'Asia/Shanghai',
    prompt: '汇总昨日研发进展与待处理 PR',
    delivery_policy: 'on_non_empty',
    overlap_policy: 'skip',
    enabled: true,
  });
  expect(wfResp.status).toBe(201);

  const connResp = await server.apiJson('POST', '/v1/connectors', {
    kind: 'feishu',
    name: '飞书',
    mark: 'feishu-e2e',
    transport_mode: 'websocket',
    default_bot_id: seeded.devLead.id,
    auto_start: false,
    enabled: true,
  });
  expect(connResp.status).toBe(201);

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // AI reply bottom actions & Composer pre-seeded comment chip
  await expect(
    page.getByRole('button', { name: '复制消息' }).first(),
  ).toBeVisible();
  const forkBtn = page.getByRole('button', { name: '从此回复分支' }).first();
  await expect(forkBtn).toBeVisible();
  await expect(page.getByRole('button', { name: /1 条批注/ })).toBeVisible();

  // Close right panel -> verify top-right expand button works cleanly!
  await page.getByTestId('inspector-collapse-button').click();
  const reopenBtn = page.getByTestId('space-expand-right-panel');
  await expect(reopenBtn).toBeVisible();
  await reopenBtn.click();
  await expect(page.getByTestId('inspector-collapse-button')).toBeVisible();

  // Click Fork -> opens btw side thread tab in right split pane (without leaving main chat)
  await forkBtn.click();
  await expect(page.getByText('btw', { exact: true }).first()).toBeVisible();

  // Typing '/' in session Composer opens slash command menu
  const primaryPane = page.getByTestId('space-pane-primary');
  const composer = primaryPane.getByRole('textbox', { name: '消息' });
  await composer.fill('/');
  await expect(page.getByRole('listbox', { name: '指令' })).toBeVisible();
  await expect(page.getByRole('option', { name: /\/compact/ })).toBeVisible();
  await composer.press('Escape');
  await composer.fill('');

  // Harness-scoped Model Picker on Dev Lead (Native)
  await primaryPane.getByTestId('model-picker-trigger').click();
  await expect(
    page.getByTestId('model-picker-menu').getByText('gemini'),
  ).toBeVisible();
  await page.keyboard.press('Escape');

  // Bot Spaces v2 top tab bar '+': open real Go PTY Terminal tab in right split pane
  await page.getByTestId('space-tab-add-primary').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-split-terminal').click();
  const xtermCanvas = page.locator('.xterm').first();
  await expect(xtermCanvas).toBeVisible();
  await xtermCanvas.click();
  await page.keyboard.type('echo "ELLO_PTY_42_PASSED"');
  await page.keyboard.press('Enter');
  await expect(page.getByText(/ELLO_PTY_42_PASSED/).last()).toBeVisible();

  // Slimmed right inspector: Memory tab -> Soul Read/Edit
  await page.getByTestId('inspector-tab-memory').click();
  await expect(page.getByTestId('bot-memory-inspector')).toBeVisible();
  await expect(page.getByRole('button', { name: '阅读' })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await page.getByRole('button', { name: '编辑', exact: true }).click();
  await expect(page.getByRole('textbox', { name: 'SOUL.md' })).toBeVisible();

  // AppRail pages: Automations & Connectors + Locale switch via account popover
  await page.getByTestId('rail-automations').click();
  const nonBotsMain = page.getByRole('main');
  await expect(
    nonBotsMain
      .getByRole('list', { name: '工作流' })
      .getByText('每日技术早报', { exact: true }),
  ).toBeVisible();
  await page.getByTestId('rail-connectors').click();
  await expect(nonBotsMain.getByText(/长连接/)).toBeVisible();
  await page.getByTestId('rail-account').click();
  await page.getByRole('radio', { name: 'EN', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Connectors' })).toBeVisible();

  expect(failures).toEqual([]);
});

test('Radix Select and DND TimePickerInput have zero horizontal shift under prefers-reduced-motion', async ({
  page,
}) => {
  server = await startGoServer();
  const failures = trackBrowserErrors(page, server.url);

  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 1280, height: 720 });
  await connectToShell(page, server.url, server.token);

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

  expect(failures).toEqual([]);
});
