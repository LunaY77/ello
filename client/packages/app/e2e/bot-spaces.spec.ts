import { expect, test } from '@playwright/test';

import { connectToShell, openBotHistoryChat } from './connect-helper';
import {
  DEFAULT_WORKSPACE_FILES,
  seedStandardWorkspace,
  startGoServer,
  trackBrowserErrors,
  type GoServerHandle,
} from './go-server-launcher';

let server: GoServerHandle | null = null;

test.afterEach(async () => {
  await server?.stop();
  server = null;
});

test('Per-session Split Workbench: protected Home session, cross-Bot isolation, per-session split isolation, and right inspector 4 tabs', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const nav = page.getByRole('navigation', { name: 'Bots' });

  // 1. Open Dev Lead -> minimal single-pane workbench with Bot Home identity button and protected session leaf
  await nav.getByText('Dev Lead').first().click();
  const botHomeBtn = page.getByTestId('workbench-bot-home-btn');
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
  await nav.getByText('Researcher').first().click();
  await expect(page.getByTestId('workbench-bot-home-btn')).toContainText(
    'Researcher',
  );
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(0);
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(0);

  // Switch back to Dev Lead -> its Terminal & Browser split tabs are preserved!
  await nav.getByText('Dev Lead').first().click();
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

  // Returning to Dev Lead Home preserves Home's own Terminal & Browser split
  await page.getByTestId('workbench-bot-home-btn').click();
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(1);
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(1);

  // 4. Right inspector fixed 4 tabs (Home / Chats / Memory / Settings)
  const inspectorBar = page.getByTestId('inspector-tab-bar');
  await expect(inspectorBar.getByTestId('inspector-tab-home')).toBeVisible();
  await expect(inspectorBar.getByTestId('inspector-tab-chats')).toBeVisible();
  await expect(inspectorBar.getByTestId('inspector-tab-memory')).toBeVisible();
  await expect(
    inspectorBar.getByTestId('inspector-tab-settings'),
  ).toBeVisible();

  await inspectorBar.getByTestId('inspector-tab-chats').click();
  await expect(page.getByTestId('bot-chats-panel')).toBeVisible();
  await expect(page.getByTestId('bot-chat-row-home')).toBeVisible();

  await inspectorBar.getByTestId('inspector-tab-memory').click();
  await expect(page.getByTestId('bot-memory-inspector')).toBeVisible();
  await page.getByTestId('bot-memory-tab-topics').click();
  await expect(page.getByTestId('bot-memory-tab-topics')).toHaveAttribute(
    'aria-selected',
    'true',
  );

  await inspectorBar.getByTestId('inspector-tab-settings').click();
  await expect(page.getByTestId('bot-settings-view')).toBeVisible();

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

  const nav = page.getByRole('navigation', { name: 'Bots' });

  // 1. Open Bot A (Dev Lead) and open Terminal in right split pane
  await nav.getByText('Dev Lead').first().click();
  await expect(page.getByTestId('workbench-bot-home-btn')).toBeVisible();
  await page.getByTestId('workbench-open-terminal').click();

  const secPane = page.getByTestId('split-pane-g-2');
  await expect(secPane).toBeVisible();
  await expect(secPane.locator('[data-tab-kind="terminal"]')).toHaveCount(1);

  // 2. Switch to Bot B (Researcher) Home session -> then switch back to Bot A
  await nav.getByText('Researcher').first().click();
  await expect(page.getByTestId('workbench-bot-home-btn')).toContainText(
    'Researcher',
  );
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);

  await nav.getByText('Dev Lead').first().click();
  // Bot A's right split still holds ONLY its Terminal (zero foreign tabs from Bot B!)
  await expect(
    page.getByTestId('split-pane-g-2').locator('[data-tab-kind="terminal"]'),
  ).toHaveCount(1);
  await expect(
    page.getByTestId('split-pane-g-2').locator('[data-tab-kind="session"]'),
  ).toHaveCount(0);

  // 3. Open historical chat from right Chats -> starts clean in its own 1-pane layout,
  //    switching back to Home restores Home's terminal, and clicking the sidebar session restores the historical chat cleanly
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);
  await expect(
    page.getByTestId('workbench-active-session-title'),
  ).toContainText('AgentCatalog 权限审查');

  await page.getByTestId('workbench-bot-home-btn').click();
  await expect(
    page.getByTestId('split-pane-g-2').locator('[data-tab-kind="terminal"]'),
  ).toHaveCount(1);

  await nav.getByRole('link', { name: 'AgentCatalog 权限审查' }).click();
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);
  await expect(
    page.getByTestId('workbench-active-session-title'),
  ).toContainText('AgentCatalog 权限审查');

  expect(failures).toEqual([]);
});

test('left sidebar rules: opening a historical chat from right Chats surfaces it in left sidebar while keeping it accessible in right Chats', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const nav = page.getByRole('navigation', { name: 'Bots' });

  // Inactive historical chat stays in right-panel Chats initially (not cluttering left sidebar as an open session link)
  await nav.getByText('Dev Lead', { exact: true }).first().click();
  await expect(
    nav.getByRole('link', { name: 'AgentCatalog 权限审查' }),
  ).toHaveCount(0);

  // Open historical chat from right-panel Chats -> immediately appears in left sidebar and active workbench header
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查', {
    returnToHomeTab: false,
  });
  await expect(
    nav.getByRole('link', { name: 'AgentCatalog 权限审查' }),
  ).toBeVisible();
  await expect(
    page.getByTestId('workbench-active-session-title'),
  ).toContainText('AgentCatalog 权限审查');
  await expect(
    page
      .getByTestId('bot-chats-panel')
      .getByText('AgentCatalog 权限审查')
      .first(),
  ).toBeVisible();

  expect(failures).toEqual([]);
});
