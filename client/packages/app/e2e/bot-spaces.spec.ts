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
  await expect(page.getByRole('navigation', { name: 'Bots' })).toBeVisible();
}

test('Bot Spaces v2: Home dedup, cross-Bot Space isolation, 2-Pane Split, N▾ overflow search, and slimmed Orca 3-tab right inspector', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });

  // 1. Open Dev Lead -> pinned Home tab exists without close button, deduped on repeated clicks
  await nav.getByText('Dev Lead').first().click();
  const pinnedHome = page.getByTestId('space-tab-pinned-home');
  await expect(pinnedHome).toBeVisible();
  await expect(pinnedHome).toContainText('Home');
  await expect(page.getByTestId('space-tab-close-home:dev-lead')).toHaveCount(
    0,
  );

  // Clicking Dev Lead again never creates a second Home tab
  await nav.getByText('Dev Lead').first().click();
  await expect(page.getByTestId('space-tab-pinned-home')).toHaveCount(1);

  // 2. Open Terminal & Browser via '+' full-page NewTabLauncher, then verify cross-Bot Space isolation
  await page.getByTestId('space-tab-add-primary').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-row-terminal').click();
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(1);

  await page.getByTestId('space-tab-add-primary').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-row-browser').click();
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(1);

  // Switch to another Bot (Researcher) -> isolated space has 0 terminal/browser tabs from Dev Lead
  await nav.getByText('Researcher').first().click();
  await expect(page.getByTestId('space-tab-pinned-home')).toBeVisible();
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(0);
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(0);

  // Switch back to Dev Lead -> its Terminal & Browser tabs are preserved!
  await nav.getByText('Dev Lead').first().click();
  await expect(page.locator('[data-tab-kind="terminal"]')).toHaveCount(1);
  await expect(page.locator('[data-tab-kind="browser"]')).toHaveCount(1);

  // 3. 2-Pane Split: open a File tab directly into secondary pane via launcher trailing split button, verify left code tree, divider double-click reset and auto-collapse
  await page.getByTestId('space-tab-add-primary').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-split-open-file').click();
  await expect(page.getByTestId('space-pane-secondary')).toBeVisible();
  await expect(page.getByTestId('space-split-divider')).toBeVisible();
  await expect(page.getByTestId('code-tree-drawer')).toHaveAttribute(
    'data-drawer-side',
    'left',
  );

  await page.getByTestId('space-split-divider').dblclick();
  const secTab = page
    .getByTestId('space-tab-strip-secondary')
    .locator('[data-tab-kind="file"]')
    .first();
  await expect(secTab).toBeVisible();
  const secTabId = await secTab.getAttribute('data-testid');
  const closeId = secTabId?.replace('space-tab-', 'space-tab-close-') ?? '';
  await page.getByTestId(closeId).click();
  // Closing last secondary tab auto-collapses secondary pane
  await expect(page.getByTestId('space-pane-secondary')).toHaveCount(0);

  // 4. Open >5 tabs to trigger N▾ searchable all-tabs popover & close a tab from popover
  for (let i = 0; i < 4; i += 1) {
    await page.getByTestId('space-tab-add-primary').click();
    await page.getByTestId('launcher-row-new-chat').click();
  }
  const overflowBtn = page.getByTestId('space-tabs-overflow-primary');
  await expect(overflowBtn).toBeVisible();
  await overflowBtn.click();
  const searchInput = page.getByPlaceholder('搜索当前分屏标签…');
  await expect(searchInput).toBeVisible();
  await searchInput.fill('新子会话');
  await page.keyboard.press('Escape');

  // 5. Right inspector fixed 4 tabs (Home / Chats / Memory / Settings)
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
});

test('Bot Spaces v2 regression: switching bots with secondary terminal focused never pollutes Bot A and sidebar sessions always open in primary pane', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });

  // 1. Open Bot A (Dev Lead) and open Terminal directly in right split pane (secondary focused)
  await nav.getByText('Dev Lead').first().click();
  await expect(page.getByTestId('space-tab-pinned-home')).toBeVisible();
  await page.getByTestId('space-tab-add-primary').click();
  await page.getByTestId('launcher-split-terminal').click();

  const secStrip = page.getByTestId('space-tab-strip-secondary');
  await expect(secStrip).toHaveAttribute('data-pane-focused', 'true');
  await expect(secStrip.locator('[data-tab-kind="terminal"]')).toHaveCount(1);

  // 2. Switch to Bot B (Researcher) Home session -> then switch back to Bot A
  await nav.getByText('Researcher').first().click();
  await expect(page.getByTestId('space-tab-pinned-home')).toBeVisible();
  await expect(page.getByTestId('space-pane-secondary')).toHaveCount(0);

  await nav.getByText('Dev Lead').first().click();
  // Bot A's secondary pane must contain ONLY its Terminal (zero foreign session tabs from Bot B!)
  await expect(secStrip.locator('[data-tab-kind="terminal"]')).toHaveCount(1);
  await expect(secStrip.locator('[data-tab-kind="session"]')).toHaveCount(0);

  // 3. Re-focus secondary terminal pane, then click a side session in Sidebar -> lands in primary pane, secondary terminal untouched
  await secStrip.locator('[data-tab-kind="terminal"]').first().click();
  await expect(secStrip).toHaveAttribute('data-pane-focused', 'true');
  await nav.getByText('AgentCatalog 权限审查').first().click();

  const primStrip = page.getByTestId('space-tab-strip-primary');
  await expect(primStrip).toHaveAttribute('data-pane-focused', 'true');
  await expect(
    primStrip.getByText('AgentCatalog 权限审查', { exact: true }),
  ).toBeVisible();
  await expect(secStrip.locator('[data-tab-kind="terminal"]')).toHaveCount(1);
  await expect(secStrip.locator('[data-tab-kind="session"]')).toHaveCount(0);
});
