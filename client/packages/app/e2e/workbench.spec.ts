import { expect, test } from '@playwright/test';

import {
  connectToShell,
  openBotHistoryChat,
  switchLocaleViaSettings,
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

  await expect(page.getByTestId('all-bots-canvas')).toBeVisible();
  await expect(page.getByTestId('chrome-sidebar')).toBeVisible();
  await expect(page.getByTestId('chrome-topbar')).toBeVisible();
  const botsSection = page.getByTestId('chrome-bots-section');
  await expect(botsSection.getByText('Dev Lead').first()).toBeVisible();

  // Open historical sessions from Bot overview -> active opened chat surfaces in left sidebar while idle history tucks back into Bot Overview
  await openBotHistoryChat(page, 'Dev Lead', 'wt-5-connectors');
  await expect(
    botsSection
      .locator('[data-testid^="chrome-bot-session-"]')
      .filter({ hasText: 'wt-5-connectors' })
      .first(),
  ).toBeVisible();

  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  await expect(
    botsSection
      .locator('[data-testid^="chrome-bot-session-"]')
      .filter({ hasText: 'AgentCatalog 权限审查' })
      .first(),
  ).toBeVisible();
  await expect(
    botsSection
      .locator('[data-testid^="chrome-bot-session-"]')
      .filter({ hasText: 'wt-5-connectors' }),
  ).toHaveCount(0);

  await expect(page.getByRole('log', { name: '对话' })).toBeVisible();
  await expect(page.getByText(/AgentCatalog\.resolve/).first()).toBeVisible();

  // Open TopBar session menu -> verify rename, handoff, and process noise items exist
  await page.getByTestId('chrome-session-menu-trigger').click();
  const menuPopover = page.getByTestId('chrome-session-menu-popover');
  await expect(menuPopover).toBeVisible();
  await expect(menuPopover.getByTestId('session-menu-rename')).toBeVisible();
  await expect(menuPopover.getByTestId('handoff-trigger')).toBeVisible();
  await expect(
    menuPopover.getByTestId('noise-level-option-show_all'),
  ).toBeVisible();
  await page.keyboard.press('Escape');

  // Verify fixed push sidebar has no drag resize separator for removed right inspector
  await expect(
    page.getByRole('separator', { name: '调整右侧栏宽度' }),
  ).toHaveCount(0);

  expect(failures).toEqual([]);
});

test('conversation actions, Composer model/context popovers, split terminal, and Bot config SOUL editor', async ({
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

  // Seed 1 real turn, 1 real code comment, and 1 real automation on Go ello-server.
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

  const autoResp = await server.apiJson('POST', '/v1/automations', {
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
  expect(autoResp.status).toBe(201);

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

  // Right inspector is completely removed
  await expect(page.getByTestId('inspector-collapse-button')).toHaveCount(0);
  await expect(page.getByTestId('space-expand-right-panel')).toHaveCount(0);

  // Click Fork -> opens btw side question pane in right split pane (without leaving main chat)
  await forkBtn.click();
  await expect(page.getByTestId('side-question-pane')).toBeVisible();

  // Typing '/' in session Composer opens slash command menu
  const primaryPane = page.getByTestId('split-pane-g-1');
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

  // Open real Go PTY Terminal tab in right split pane via split-pane '+' -> NewTabLauncher
  await page.getByTestId('pane-add-tab-g-2').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-action-terminal').click();
  const terminalPane = page.locator('[data-pty-pane]').first();
  const xtermCanvas = terminalPane.locator('.xterm');
  await expect(xtermCanvas).toBeVisible();
  // Wait for PTY WebSocket connection and initial shell prompt before typing commands
  await expect(terminalPane.getByText(/连接中|Connecting/)).toHaveCount(0);
  await expect(terminalPane.getByRole('log')).toHaveText(/\S/, {
    timeout: 15_000,
  });
  await xtermCanvas.click();
  await page.keyboard.type('echo "ELLO_PTY_42_PASSED"');
  await page.keyboard.press('Enter');
  await expect(page.getByText(/ELLO_PTY_42_PASSED/).last()).toBeVisible();

  // Zoom up to Bot overview -> Persona & Memory tab -> SOUL.md preview & source editor
  await page.getByTestId('chrome-zoom-bot-sessions').click();
  await expect(page.getByTestId('bot-overview-page')).toBeVisible();
  await page.getByTestId('bot-overview-tab-memory').click();
  await expect(page.getByTestId('bot-config-section-memory')).toBeVisible();
  await page.getByTestId('memory-file-soul').click();
  await page.getByTestId('soul-mode-source').click();
  await expect(page.getByTestId('soul-source-textarea')).toBeVisible();

  // Sidebar navigation: Automations & Connectors + Locale switch via Settings -> Appearance
  await page.getByTestId('chrome-nav-automations').click();
  const nonBotsMain = page.getByRole('main');
  await expect(
    nonBotsMain
      .getByRole('list', { name: '自动化' })
      .getByText('每日技术早报', { exact: true }),
  ).toBeVisible();
  await page.getByTestId('chrome-nav-connectors').click();
  await expect(nonBotsMain.getByText(/长连接/)).toBeVisible();
  await switchLocaleViaSettings(page, 'en');
  await expect(
    nonBotsMain.getByRole('button', { name: 'Add connector' }),
  ).toBeVisible();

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

  await page.getByTestId('chrome-open-settings').click();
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
  await page.getByTestId('chrome-settings-item-notifications').click();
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

test('Four viewport widths (720 / 960 / 1280 / 1600px): push sidebar, TopBar breadcrumbs, and embedded Settings usage render with zero overflow or clipping', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1280, height: 820 });
  await connectToShell(page, server.url, server.token);
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  const widths = [720, 960, 1280, 1600] as const;

  // 1. Session workbench + push sidebar + TopBar breadcrumbs across all 4 viewport widths
  for (const width of widths) {
    await page.setViewportSize({ width, height: 820 });
    const sidebar = page.getByTestId('chrome-sidebar');
    const topbar = page.getByTestId('chrome-topbar');
    await expect(sidebar).toBeVisible();
    await expect(topbar).toBeVisible();
    await expect(page.getByTestId('chrome-zoom-bot-sessions')).toBeVisible();
    await expect(page.getByTestId('chrome-zoom-session-title')).toBeVisible();

    const metrics = await page.evaluate(() => {
      const doc = document.documentElement;
      const bar = document.querySelector<HTMLElement>(
        '[data-testid="chrome-topbar"]',
      );
      const barRect = bar?.getBoundingClientRect();
      return {
        docOverflow: doc.scrollWidth - doc.clientWidth,
        barOverflow: bar ? bar.scrollWidth - bar.clientWidth : 0,
        barRight: barRect ? barRect.right : 0,
        innerWidth: window.innerWidth,
      };
    });
    expect(metrics.docOverflow).toBeLessThanOrEqual(1);
    expect(metrics.barOverflow).toBeLessThanOrEqual(1);
    expect(metrics.barRight).toBeLessThanOrEqual(metrics.innerWidth + 1);
  }

  // Toggle sidebar collapse <-> pin push transition cleanly at 1280px
  await page.setViewportSize({ width: 1280, height: 820 });
  await page.getByTestId('chrome-toggle-sidebar').first().click();
  await expect(page.getByTestId('chrome-sidebar')).toHaveAttribute(
    'data-visual-state',
    'collapsed',
  );
  await page.getByTestId('chrome-toggle-sidebar').first().click();
  await expect(page.getByTestId('chrome-sidebar')).toHaveAttribute(
    'data-visual-state',
    'pinned',
  );

  // 2. Embedded Settings (/settings/usage) across all 4 viewport widths
  await page.getByTestId('chrome-open-settings').click();
  await expect(page.getByTestId('settings-page')).toBeVisible();
  await page.getByTestId('chrome-settings-item-usage').click();
  await expect(page.getByTestId('usage-section')).toBeVisible();

  const settingsViewportCases = [
    { width: 720, expectedNavCount: 0 },
    { width: 960, expectedNavCount: 1 },
    { width: 1280, expectedNavCount: 1 },
    { width: 1600, expectedNavCount: 1 },
  ] as const;

  for (const { width, expectedNavCount } of settingsViewportCases) {
    await page.setViewportSize({ width, height: 820 });
    await expect(page.getByTestId('chrome-settings-nav')).toHaveCount(
      expectedNavCount,
    );
    await expect(page.getByTestId('usage-section')).toBeVisible();
    const metrics = await page.evaluate(() => {
      const doc = document.documentElement;
      const pageEl = document.querySelector<HTMLElement>(
        '[data-testid="settings-page"]',
      );
      return {
        docOverflow: doc.scrollWidth - doc.clientWidth,
        pageOverflow: pageEl ? pageEl.scrollWidth - pageEl.clientWidth : 0,
      };
    });
    expect(metrics.docOverflow).toBeLessThanOrEqual(1);
    expect(metrics.pageOverflow).toBeLessThanOrEqual(1);
  }

  await page.keyboard.press('Escape');
  await expect(page.getByTestId('settings-page')).toBeHidden();
  expect(failures).toEqual([]);
});
