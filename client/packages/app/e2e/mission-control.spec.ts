import { expect, test } from '@playwright/test';

import { connectToShell } from './connect-helper';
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

test('Mission Control + Global LiveDeckOverlay: centered list, multi-select Bot filter, 2-level delegation tree, real choice resolution, and Cmd+Shift+U', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (!ctx.hasToolOutput) {
      return {
        reasoning: 'Asking owner to confirm rollout strategy before cutover',
        toolCalls: [
          {
            id: 'call_mc_deck_choice',
            name: 'ask_user',
            arguments: {
              question: '确认发布基线切流策略？',
              options: [
                {
                  id: 'direct_cutover',
                  label: '立即全量切流',
                  recommended: true,
                },
                {
                  id: 'canary_10',
                  label: '先灰度 10%',
                  recommended: false,
                },
              ],
              allow_note: true,
            },
          },
        ],
      };
    }
    return {
      content: '已按你的决定执行全量切流验证并完成收尾。',
    };
  });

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
    devLeadPermissionMode: 'accept_edits',
  });
  const aclSessionId = seeded.aclSessionId;
  expect(aclSessionId).toBeTruthy();

  // Trigger a real Native `ask_user` tool call so Go ello-server auto-creates a real `needs_you` WorkItem + pending `choice` inbox item + session transcript.
  const msgResp = await server.sendMessage(
    aclSessionId ?? '',
    '请先向我确认发布切流策略',
  );
  expect(msgResp.status).toBe(202);
  await server.waitForPendingInbox(
    (item) => item.kind === 'choice' && item.session_id === aclSessionId,
  );

  // Create flat WorkItems and verify hierarchical parent_item_id is rejected with 422.
  const leadItemResp = await server.apiJson('POST', '/v1/items', {
    title: '交付全局一叠与任务控制面',
    owner_bot_id: seeded.devLead.id,
    project_id: seeded.projectId,
    status: 'in_progress',
    priority: 'p1',
  });
  expect(leadItemResp.status).toBe(201);
  const leadItemId = (leadItemResp.data as { id: string }).id;

  const rejectedNestedResp = await server.apiJson('POST', '/v1/items', {
    title: '拒绝层级子任务',
    parent_item_id: leadItemId,
    owner_bot_id: seeded.researcher.id,
    project_id: seeded.projectId,
    status: 'in_progress',
    priority: 'p1',
  });
  expect(rejectedNestedResp.status).toBe(422);

  const researcherItemResp = await server.apiJson('POST', '/v1/items', {
    title: '核对多选 Bot 筛选与扁平任务流',
    done_means: '双端视觉与键盘流全绿',
    owner_bot_id: seeded.researcher.id,
    origin_bot_id: seeded.devLead.id,
    project_id: seeded.projectId,
    session_id: aclSessionId,
    status: 'in_progress',
    priority: 'p1',
  });
  expect(researcherItemResp.status).toBe(201);

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await page.getByTestId('chrome-nav-tasks').click();

  // 1. Centered wide MissionControlPage renders with zero drawer and zero + New Item button
  await expect(page.getByTestId('mission-control-page')).toBeVisible();
  await expect(page.getByTestId('mc-list-surface')).toBeVisible();
  await expect(page.getByTestId('mc-new-item-btn')).toHaveCount(0);
  await expect(page.getByTestId('item-detail-view')).toHaveCount(0);

  const choiceRow = page
    .locator('[data-slot="mc-row"]')
    .filter({ hasText: '确认发布基线切流策略？' });
  await expect(choiceRow).toBeVisible();

  // 2. Multi-select Bot filter via B keyboard shortcut
  await page.keyboard.press('b');
  const botPopover = page.getByTestId('mc-bot-popover');
  await expect(botPopover).toBeVisible();
  await botPopover.getByTestId(`mc-bot-option-${seeded.researcher.id}`).click();
  await page.keyboard.press('Escape');
  await expect(botPopover).toBeHidden();
  await expect(page.getByTestId('mc-bot-clear')).toBeVisible();
  await page.getByTestId('mc-bot-clear').click();
  await expect(choiceRow).toBeVisible();

  // 3. Cross-route Cmd+Shift+U from Bots route jumps to Mission Control and auto-opens the most urgent Deck
  await page.getByTestId('chrome-zoom-all-bots').click();
  await expect(page.getByTestId('mission-control-page')).toHaveCount(0);
  const urgentShortcut = await page.evaluate(() => {
    const navObj = navigator as Navigator & {
      userAgentData?: { platform?: string };
    };
    const mac = /mac/i.test(navObj.userAgentData?.platform ?? navObj.userAgent);
    return mac ? 'Meta+Shift+KeyU' : 'Control+Shift+KeyU';
  });
  await page.keyboard.press(urgentShortcut);
  await expect(page.getByTestId('mission-control-page')).toBeVisible();

  const deckDialog = page.getByTestId('deck-dialog');
  await expect(deckDialog).toBeVisible();
  await expect(deckDialog.getByTestId('deck-item-title')).toHaveText(
    '确认发布基线切流策略？',
  );
  const hashDuringDeck = await page.evaluate(() => location.hash);
  expect(hashDuringDeck).toContain('/mission-control');

  // Right-pane readonly transcript loads real session context from Go ello-server
  const transcript = deckDialog.getByTestId('deck-readonly-transcript');
  await expect(transcript).toBeVisible();
  await expect(transcript).toContainText('请先向我确认发布切流策略');

  // 4. Resolve choice decision directly inside global Deck -> real POST /v1/inbox/{id}/resolve wakes Native run
  await expect(
    deckDialog.getByTestId('decision-option-direct_cutover'),
  ).toBeVisible();
  await deckDialog.getByTestId('decision-option-direct_cutover').click();
  await expect(deckDialog.getByTestId('deck-answered-receipt')).toContainText(
    '立即全量切流',
  );

  // Close Deck with Escape (URL remains on /mission-control)
  await page.keyboard.press('Escape');
  await expect(deckDialog).toBeHidden();
  expect(await page.evaluate(() => location.hash)).toBe(hashDuringDeck);

  // 5. Inspect flat WorkItems directly in global Deck without mutating status
  const leadRow = page
    .locator('[data-slot="mc-row"]')
    .filter({ hasText: '交付全局一叠与任务控制面' });
  await expect(leadRow).toBeVisible();

  const researcherRow = page
    .locator('[data-slot="mc-row"]')
    .filter({ hasText: '核对多选 Bot 筛选与扁平任务流' });
  await expect(researcherRow).toBeVisible();
  await researcherRow.click();

  await expect(deckDialog).toBeVisible();
  await expect(deckDialog.getByTestId('deck-item-title')).toHaveText(
    '核对多选 Bot 筛选与扁平任务流',
  );
  await expect(deckDialog.getByTestId('deck-done-means')).toHaveText(
    '双端视觉与键盘流全绿',
  );
  await expect(deckDialog.getByTestId('deck-followup-input')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(deckDialog).toBeHidden();

  await server.waitForSessionIdle(aclSessionId ?? '');
  expect(failures).toEqual([]);
});
