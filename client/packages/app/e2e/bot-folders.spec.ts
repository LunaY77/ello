import { expect, test } from '@playwright/test';

import { connectToShell, openBotOverview } from './connect-helper';
import {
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

test('Bot groups end-to-end: home canvas folder dialog create, Bot Config folder assignment, collapsed avatar/pending rollup, and SQLite reload persistence', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (!ctx.hasToolOutput) {
      return {
        reasoning: 'Requesting approval before deployment check',
        toolCalls: [
          {
            id: 'call_folder_rollup_1',
            name: 'bash',
            arguments: { command: 'printf "deploy check\\n"' },
          },
        ],
      };
    }
    return { content: 'Done.' };
  });
  server = await startGoServer({
    extraEnv: {
      OPENAI_API_KEY: 'sk-local-go-e2e-mock',
      OPENAI_BASE_URL: mockOpenAI.url,
      ELLO_OPENAI_MODEL: 'gpt-5.2',
    },
  });
  const seeded = await seedStandardWorkspace(server, {
    includeDailyBrief: true,
    devLeadPermissionMode: 'ask',
  });

  // Trigger one real pending approval on Dev Lead and link it to a WorkItem so collapsed folder rollup renders.
  const triggerResp = await server.sendMessage(
    seeded.devLead.homeSessionId,
    'Check deployment window',
  );
  expect(triggerResp.status).toBe(202);
  const pendingInbox = await server.waitForPendingInbox(
    (item) => item.kind === 'cmd' && item.bot_id === seeded.devLead.id,
  );
  const itemResp = await server.apiJson('POST', '/v1/items', {
    title: 'Confirm deployment window',
    owner_bot_id: seeded.devLead.id,
    status: 'in_progress',
    priority: 'p1',
  });
  expect(itemResp.status).toBe(201);
  const itemId = (itemResp.data as { id: string }).id;
  const linkResp = await server.apiJson('POST', `/v1/items/${itemId}/links`, {
    link_kind: 'inbox_item',
    target_ref: pendingInbox.id,
    inbox_item_id: pendingInbox.id,
    label: 'Approval',
  });
  expect(linkResp.status).toBe(201);

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  const botsSection = page.getByTestId('chrome-bots-section');
  await expect(botsSection.getByText('Dev Lead').first()).toBeVisible();
  await expect(botsSection.getByText('Researcher').first()).toBeVisible();

  // 1. Create group #1 via home canvas "New folder" dialog
  await page.getByTestId('live-all-bots-new-folder-btn').click();
  const createDialog = page.getByTestId('live-all-bots-create-folder-dialog');
  await expect(createDialog).toBeVisible();
  await createDialog
    .getByTestId('live-all-bots-folder-name-input')
    .fill('工程研发');
  await createDialog.getByTestId('live-all-bots-folder-name-submit').click();
  await expect(createDialog).toBeHidden();

  const engGroup = botsSection
    .locator('[data-testid^="chrome-bot-group-"]')
    .filter({ hasText: '工程研发' })
    .first();
  await expect(engGroup).toBeVisible();
  const engTestId = (await engGroup.getAttribute('data-testid')) ?? '';
  const engId = engTestId.replace(/^chrome-bot-group-/, '');
  expect(engId).not.toBe('');

  // 2. Create group #2 via home canvas "New folder" dialog
  await page.getByTestId('live-all-bots-new-folder-btn').click();
  const createDialog2 = page.getByTestId('live-all-bots-create-folder-dialog');
  await expect(createDialog2).toBeVisible();
  await createDialog2
    .getByTestId('live-all-bots-folder-name-input')
    .fill('日常运营');
  await createDialog2.getByTestId('live-all-bots-folder-name-submit').click();
  await expect(createDialog2).toBeHidden();

  const opsGroup = botsSection
    .locator('[data-testid^="chrome-bot-group-"]')
    .filter({ hasText: '日常运营' })
    .first();
  await expect(opsGroup).toBeVisible();

  // 3. Assign Dev Lead & Researcher to 工程研发 via Bot Overview -> About (General folder picker)
  await openBotOverview(page, 'Dev Lead');
  await page.getByTestId('bot-overview-tab-about').click();
  await expect(page.getByTestId('bot-config-view')).toBeVisible();
  await page.getByTestId('general-folder-trigger').click();
  await page
    .getByTestId('general-folder-popover')
    .getByRole('option', { name: '工程研发' })
    .click();
  await expect(page.getByTestId('general-folder-trigger')).toContainText(
    '工程研发',
  );
  await expect(
    engGroup.getByTestId(`chrome-bot-row-${seeded.devLead.id}`),
  ).toBeVisible();

  await openBotOverview(page, 'Researcher');
  await page.getByTestId('bot-overview-tab-about').click();
  await page.getByTestId('general-folder-trigger').click();
  await page
    .getByTestId('general-folder-popover')
    .getByRole('option', { name: '工程研发' })
    .click();
  await expect(
    engGroup.getByTestId(`chrome-bot-row-${seeded.researcher.id}`),
  ).toBeVisible();

  // 4. Assign Daily Brief to 日常运营
  const dailyBriefId = seeded.dailyBrief?.id ?? '';
  expect(dailyBriefId).not.toBe('');
  await openBotOverview(page, 'Daily Brief');
  await page.getByTestId('bot-overview-tab-about').click();
  await page.getByTestId('general-folder-trigger').click();
  await page
    .getByTestId('general-folder-popover')
    .getByRole('option', { name: '日常运营' })
    .click();
  await expect(
    opsGroup.getByTestId(`chrome-bot-row-${dailyBriefId}`),
  ).toBeVisible();

  // 5. Collapse 工程研发 -> collapsed avatar stack + pending rollup count appear; expand hides rollup
  const engToggle = page.getByTestId(`chrome-bot-group-toggle-${engId}`);
  await engToggle.click();
  await expect(engToggle).toHaveAttribute('aria-expanded', 'false');
  await expect(
    page.getByTestId(`chrome-group-collapsed-meta-${engId}`),
  ).toBeVisible();
  await expect(page.getByTestId(`chrome-group-pending-${engId}`)).toBeVisible();

  await engToggle.click();
  await expect(engToggle).toHaveAttribute('aria-expanded', 'true');
  await expect(
    page.getByTestId(`chrome-group-collapsed-meta-${engId}`),
  ).toHaveCount(0);

  // 6. Verify real Go SQLite persistence across full page reload
  await page.reload();
  await expect(page.getByTestId('chrome-sidebar')).toBeVisible();
  const reloadedBots = page.getByTestId('chrome-bots-section');
  const reloadedEng = reloadedBots.getByTestId(`chrome-bot-group-${engId}`);
  await expect(reloadedEng).toBeVisible();
  await expect(
    reloadedEng.getByTestId(`chrome-bot-row-${seeded.devLead.id}`),
  ).toBeVisible();
  await expect(
    reloadedEng.getByTestId(`chrome-bot-row-${seeded.researcher.id}`),
  ).toBeVisible();
  await expect(
    reloadedBots
      .locator('[data-testid^="chrome-bot-group-"]')
      .filter({ hasText: '日常运营' })
      .first(),
  ).toBeVisible();

  expect(failures).toEqual([]);
});
