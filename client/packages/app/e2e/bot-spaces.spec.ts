import { expect, test, type Page } from '@playwright/test';

import {
  connectToShell,
  openBotHistoryChat,
  openBotHomeSession,
  openBotOverview,
} from './connect-helper';
import {
  DEFAULT_WORKSPACE_FILES,
  seedStandardWorkspace,
  startGoServer,
  trackBrowserErrors,
  type GoServerHandle,
} from './go-server-launcher';

async function resolveShiftShortcut(page: Page, key: string): Promise<string> {
  return page.evaluate((k) => {
    const navObj = navigator as Navigator & {
      userAgentData?: { platform?: string };
    };
    const mac = /mac/i.test(navObj.userAgentData?.platform ?? navObj.userAgent);
    return mac ? `Meta+Shift+Key${k}` : `Control+Shift+Key${k}`;
  }, key);
}

let server: GoServerHandle | null = null;

test.afterEach(async () => {
  await server?.stop();
  server = null;
});

test('Three-level zoom routes, per-session split workbench, cross-Bot isolation, and Bot Overview 3 tabs', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  // Level 1 (/): All Bots canvas renders by default
  await expect(page.getByTestId('all-bots-canvas')).toBeVisible();

  // 1. Open Dev Lead Home session -> minimal single-pane workbench with Bot breadcrumb and protected session leaf
  await openBotHomeSession(page, 'Dev Lead');
  const botHomeBtn = page.getByTestId('chrome-zoom-bot-sessions');
  await expect(botHomeBtn).toBeVisible();
  await expect(botHomeBtn).toContainText('Dev Lead');
  await expect(page.getByTestId('split-workbench-canvas')).toBeVisible();
  await expect(
    page
      .getByTestId('split-pane-g-1')
      .locator('[data-testid^="pane-tab-close-"]'),
  ).toHaveCount(0);

  // 2. Open Terminal & Browser via top workbench bar, then verify cross-Bot Space isolation
  await page.getByTestId('workbench-open-terminal').click();
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(1);
  await expect(page.getByTestId('split-pane-g-2')).toBeVisible();

  await page.getByTestId('workbench-open-browser').click();
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(1);

  // Switch to another Bot (Researcher) -> isolated space has 0 terminal/browser tabs from Dev Lead
  await openBotHomeSession(page, 'Researcher');
  await expect(page.getByTestId('chrome-zoom-bot-sessions')).toContainText(
    'Researcher',
  );
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(0);
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(0);

  // Switch back to Dev Lead Home -> its Terminal & Browser split tabs are preserved!
  await openBotHomeSession(page, 'Dev Lead');
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(1);
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(1);

  // 3. Per-session isolation: open historical chat -> starts with its own clean single-pane layout,
  //    open a File tab in right split, verify left code tree, then close File tab -> auto-collapses back to single pane
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);

  await page.getByTestId('workbench-open-file').click();
  await expect(page.getByTestId('split-pane-g-2')).toBeVisible();
  await expect(page.getByTestId('code-tree-drawer')).toHaveAttribute(
    'data-drawer-side',
    'left',
  );

  const fileTab = page
    .getByTestId('split-pane-g-2')
    .locator('[data-tab-kind="file"]')
    .first();
  await expect(fileTab).toBeVisible();
  const fileTabId = await fileTab.getAttribute('data-tab-id');
  await page.getByTestId(`pane-tab-close-${fileTabId ?? ''}`).click();
  // Closing last side tab auto-collapses split back to single pane
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);

  // 4. Zoom up from session workbench to /b/:botId (Single Bot Overview) with 3 tabs & ?tab= sync
  await page.getByTestId('chrome-zoom-bot-sessions').click();
  const overview = page.getByTestId('bot-overview-page');
  await expect(overview).toBeVisible();
  await expect(overview.getByTestId('bot-overview-tab-chats')).toBeVisible();
  await expect(overview.getByTestId('bot-overview-tab-items')).toBeVisible();
  await expect(overview.getByTestId('bot-overview-tab-about')).toBeVisible();

  await overview.getByTestId('bot-overview-tab-items').click();
  await expect(page).toHaveURL(/tab=items/);

  await overview.getByTestId('bot-overview-tab-about').click();
  await expect(page).toHaveURL(/tab=about/);
  await expect(page.getByTestId('bot-config-view')).toBeVisible();
  await page.getByTestId('subnav-item-memory').click();
  await page.getByTestId('memory-tab-topics').click();
  await expect(page.getByTestId('memory-topics-panel')).toBeVisible();

  // 5. Global zoom shortcuts: Cmd/Ctrl+Shift+H -> / All Bots canvas, Cmd/Ctrl+Shift+L -> /b/:botId
  const allBotsShortcut = await resolveShiftShortcut(page, 'H');
  await page.keyboard.press(allBotsShortcut);
  await expect(page.getByTestId('all-bots-canvas')).toBeVisible();

  const botOverviewShortcut = await resolveShiftShortcut(page, 'L');
  await page.keyboard.press(botOverviewShortcut);
  await expect(page.getByTestId('bot-overview-page')).toBeVisible();

  // Re-entering Dev Lead Home session preserves Home's own Terminal & Browser split
  await overview
    .locator('[data-slot="session-thumbnail-card"][data-size="home"]')
    .first()
    .click();
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(1);
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(1);

  expect(failures).toEqual([]);
});

test('Per-session split regression: switching bots and sessions never leaks tool panes or foreign session tabs', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const botsSection = page.getByTestId('chrome-bots-section');

  // 1. Open Bot A (Dev Lead) Home session and open Terminal in right split pane
  await openBotHomeSession(page, 'Dev Lead');
  await expect(page.getByTestId('chrome-zoom-bot-sessions')).toBeVisible();
  await page.getByTestId('workbench-open-terminal').click();

  const secPane = page.getByTestId('split-pane-g-2');
  await expect(secPane).toBeVisible();
  await expect(secPane.locator('[data-tab-kind="terminal"]')).toHaveCount(1);

  // 2. Switch to Bot B (Researcher) Home session -> then switch back to Bot A Home
  await openBotHomeSession(page, 'Researcher');
  await expect(page.getByTestId('chrome-zoom-bot-sessions')).toContainText(
    'Researcher',
  );
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);

  await openBotHomeSession(page, 'Dev Lead');
  // Bot A's right split still holds ONLY its Terminal (zero foreign tabs from Bot B!)
  await expect(
    page.getByTestId('split-pane-g-2').locator('[data-tab-kind="terminal"]'),
  ).toHaveCount(1);
  await expect(
    page.getByTestId('split-pane-g-2').locator('[data-tab-kind="session"]'),
  ).toHaveCount(0);

  // 3. Open historical chat from Bot Overview -> starts clean in its own 1-pane layout,
  //    re-entering Home restores Home's terminal, and clicking sidebar session restores historical chat cleanly
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);
  await expect(page.getByTestId('chrome-zoom-session-title')).toContainText(
    'AgentCatalog 权限审查',
  );

  await openBotHomeSession(page, 'Dev Lead');
  await expect(
    page.getByTestId('split-pane-g-2').locator('[data-tab-kind="terminal"]'),
  ).toHaveCount(1);

  await botsSection
    .locator('[data-testid^="chrome-bot-session-"]')
    .filter({ hasText: 'AgentCatalog 权限审查' })
    .first()
    .click();
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);
  await expect(page.getByTestId('chrome-zoom-session-title')).toContainText(
    'AgentCatalog 权限审查',
  );

  expect(failures).toEqual([]);
});

test('left sidebar & Bot Overview: opening a historical chat from Bot Overview surfaces it in left sidebar while keeping it accessible in Bot Overview', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const botsSection = page.getByTestId('chrome-bots-section');

  // Inactive historical chat stays in Bot Overview initially (not cluttering left sidebar as an open session row)
  await openBotOverview(page, 'Dev Lead');
  await expect(
    botsSection
      .locator('[data-testid^="chrome-bot-session-"]')
      .filter({ hasText: 'AgentCatalog 权限审查' }),
  ).toHaveCount(0);

  // Open historical chat from Bot Overview -> immediately appears in left sidebar and TopBar breadcrumb
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  await expect(
    botsSection
      .locator('[data-testid^="chrome-bot-session-"]')
      .filter({ hasText: 'AgentCatalog 权限审查' })
      .first(),
  ).toBeVisible();
  await expect(page.getByTestId('chrome-zoom-session-title')).toContainText(
    'AgentCatalog 权限审查',
  );

  // Zooming up to Bot Overview still lists the historical chat
  await page.getByTestId('chrome-zoom-bot-sessions').click();
  await expect(
    page
      .getByTestId('bot-overview-page')
      .getByText('AgentCatalog 权限审查')
      .first(),
  ).toBeVisible();

  expect(failures).toEqual([]);
});
