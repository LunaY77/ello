import { expect, test, type Locator, type Page } from '@playwright/test';

import { connectToShell } from './connect-helper';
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

interface RectBox {
  x: number;
  y: number;
  width: number;
  height: number;
}

async function stableBoundingBox(locator: Locator): Promise<RectBox | null> {
  let prevY = Number.NaN;
  let stableBox: RectBox | null = null;
  await expect
    .poll(async () => {
      const box = await locator.boundingBox();
      if (!box) return false;
      const isStable = Math.abs(box.y - prevY) < 0.5;
      prevY = box.y;
      if (isStable) stableBox = box;
      return isStable;
    })
    .toBe(true);
  return stableBox;
}

async function pointerDrag(
  page: Page,
  from: Locator,
  to: Locator,
  options?: { waitForAutoExpand?: boolean; targetOffsetYRatio?: number },
) {
  const fromBox = await stableBoundingBox(from);
  const toBox = await stableBoundingBox(to);
  if (!fromBox || !toBox) {
    throw new Error('Unable to resolve drag bounding boxes');
  }
  const startX = fromBox.x + fromBox.width * 0.45;
  const startY = fromBox.y + fromBox.height * 0.5;
  const endX = toBox.x + toBox.width * 0.45;
  const endY = toBox.y + toBox.height * (options?.targetOffsetYRatio ?? 0.5);

  await page.mouse.move(startX, startY);
  await page.mouse.down();
  // Cross 4px activation threshold smoothly
  await page.mouse.move(startX, startY + 8, { steps: 3 });
  await page.mouse.move(endX, endY, { steps: 10 });
  if (options?.waitForAutoExpand) {
    await expect(to).toHaveAttribute('data-folder-expanded', 'true', {
      timeout: 2500,
    });
  }
  await page.mouse.up();
}

test('Bot folders end-to-end: inline create/rename, Move to folder, Pointer drag + 500ms auto-expand, collapsed rollup, pinned single-copy rules, safe ungroup with undo, and SQLite reload persistence', async ({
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

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await expect(nav.getByText('Dev Lead').first()).toBeVisible();
  await expect(nav.getByText('Researcher').first()).toBeVisible();

  // 1. Inline create folder #1 via '+' dropdown (zero modal dialog)
  await page.getByTestId('sidebar-add-menu').click();
  await expect(page.getByTestId('sidebar-menu-new-bot')).toBeVisible();
  await expect(page.getByTestId('sidebar-menu-new-folder')).toBeVisible();
  await page.getByTestId('sidebar-menu-new-folder').click();

  await expect(page.getByRole('dialog')).toHaveCount(0);
  const createInput = page.getByTestId('folder-inline-create-input');
  await expect(createInput).toBeVisible();
  await createInput.fill('工程研发');
  await createInput.press('Enter');

  const engRow = nav
    .locator('[data-slot="bot-folder-row"][data-folder-name="工程研发"]')
    .first();
  await expect(engRow).toBeVisible();
  const engId = (await engRow.getAttribute('data-folder-id')) ?? '';
  expect(engId).not.toBe('');

  // 2. Inline create folder #2 and double-click inline rename it
  await page.getByTestId('sidebar-add-menu').click();
  await page.getByTestId('sidebar-menu-new-folder').click();
  const createInput2 = page.getByTestId('folder-inline-create-input');
  await createInput2.fill('临时目录');
  await createInput2.press('Enter');

  const tempRow = nav
    .locator('[data-slot="bot-folder-row"][data-folder-name="临时目录"]')
    .first();
  await expect(tempRow).toBeVisible();
  const tempId = (await tempRow.getAttribute('data-folder-id')) ?? '';
  expect(tempId).not.toBe('');

  await tempRow.getByText('临时目录').dblclick();
  const renameInput = page.getByTestId(`folder-rename-input-${tempId}`);
  await expect(renameInput).toBeVisible();
  await renameInput.fill('日常运营');
  await renameInput.press('Enter');

  const opsRow = nav
    .locator('[data-slot="bot-folder-row"][data-folder-name="日常运营"]')
    .first();
  await expect(opsRow).toBeVisible();

  // 3. Right-click BotRow -> Move to folder submenu -> move Dev Lead into 工程研发
  await nav.getByText('Dev Lead').first().click({ button: 'right' });
  await page.getByRole('menuitem', { name: '移至文件夹' }).hover();
  const moveToEng = page.getByTestId(`bot-move-to-folder-${engId}`);
  await expect(moveToEng).toBeVisible();
  await moveToEng.click();

  const engBlock = nav.locator(
    `[data-slot="bot-folder-block"][data-folder-block-id="${engId}"]`,
  );
  await expect(
    engBlock
      .locator('[data-slot="bot-folder-children"] [data-slot="bot-row"]')
      .getByText('Dev Lead')
      .first(),
  ).toBeVisible();

  // 4. Collapse 工程研发 -> move mouse away to resting state -> verify rollup indicator visible when collapsed, hidden when expanded
  await engRow.click();
  await expect(engRow).toHaveAttribute('data-folder-expanded', 'false');
  await page.mouse.move(600, 300);
  await expect(engRow.locator('[data-slot="folder-rollup"]')).toBeVisible();

  // 5. Pointer drag Researcher onto collapsed 工程研发 and hold -> 500ms auto-expands & drops inside
  const researcherRow = nav
    .locator('[data-slot="bot-row"]', { hasText: 'Researcher' })
    .first();
  await pointerDrag(page, researcherRow, engRow, { waitForAutoExpand: true });

  await expect(engRow).toHaveAttribute('data-folder-expanded', 'true');
  await expect(engRow.locator('[data-slot="folder-rollup"]')).toHaveCount(0);
  await expect(
    engBlock
      .locator('[data-slot="bot-folder-children"] [data-slot="bot-row"]')
      .getByText('Researcher', { exact: true }),
  ).toBeVisible();

  // 6. Owner pinned rules:
  //    Move Daily Brief into 日常运营, pin it -> renders once in top Pinned only,
  //    expanded 日常运营 shows subtle "已置顶", unpinning automatically returns it to 日常运营.
  await nav.getByText('Daily Brief').first().click({ button: 'right' });
  await page.getByRole('menuitem', { name: '移至文件夹' }).hover();
  await page.getByTestId(`bot-move-to-folder-${tempId}`).click();

  const opsBlock = nav.locator(
    `[data-slot="bot-folder-block"][data-folder-block-id="${tempId}"]`,
  );
  await expect(
    opsBlock
      .locator('[data-slot="bot-folder-children"] [data-slot="bot-row"]')
      .getByText('Daily Brief', { exact: true }),
  ).toBeVisible();

  // Pin Daily Brief
  await opsBlock
    .locator('[data-slot="bot-folder-children"] [data-slot="bot-row"]')
    .getByText('Daily Brief', { exact: true })
    .click({ button: 'right' });
  await page.getByRole('menuitem', { name: '置顶' }).click();

  // Daily Brief renders exactly once (in Pinned), and 日常运营 shows subtle "已置顶"
  await expect(nav.getByText('Daily Brief', { exact: true })).toHaveCount(1);
  await expect(
    opsBlock.locator('[data-slot="folder-pinned-above-hint"]'),
  ).toHaveText('已置顶');

  // Unpin Daily Brief -> automatically restored inside 日常运营
  await nav
    .getByText('Daily Brief', { exact: true })
    .first()
    .click({ button: 'right' });
  await page.getByRole('menuitem', { name: '取消置顶' }).click();
  await expect(
    opsBlock.locator('[data-slot="folder-pinned-above-hint"]'),
  ).toHaveCount(0);
  await expect(
    opsBlock
      .locator('[data-slot="bot-folder-children"] [data-slot="bot-row"]')
      .getByText('Daily Brief', { exact: true }),
  ).toBeVisible();

  // Pin Daily Brief again, then drag into 工程研发 -> automatically unpins!
  await nav
    .getByText('Daily Brief', { exact: true })
    .first()
    .click({ button: 'right' });
  await page.getByRole('menuitem', { name: '置顶' }).click();
  await expect(
    opsBlock.locator('[data-slot="folder-pinned-above-hint"]'),
  ).toBeVisible();

  const pinnedDailyBrief = nav
    .locator('[data-slot="bot-row"]', { hasText: 'Daily Brief' })
    .first();
  await pointerDrag(page, pinnedDailyBrief, engRow);
  await expect(
    engBlock
      .locator('[data-slot="bot-folder-children"] [data-slot="bot-row"]')
      .getByText('Daily Brief', { exact: true }),
  ).toBeVisible();
  await expect(nav.getByText('Daily Brief', { exact: true })).toHaveCount(1);

  // 7. Pointer drag folder reorder: drag 日常运营 above 工程研发
  await pointerDrag(page, opsRow, engRow, { targetOffsetYRatio: 0.2 });
  await expect
    .poll(async () =>
      nav
        .locator('[data-slot="bot-folder-row"]')
        .evaluateAll((els) =>
          els.map((el) => el.getAttribute('data-folder-name')),
        ),
    )
    .toEqual(['日常运营', '工程研发']);

  // 8. Safe ungroup 工程研发 -> releases all 3 member bots intact (0 deleted) + Undo toast restores folder
  await engRow.click({ button: 'right' });
  await page.getByTestId(`folder-menu-ungroup-${engId}`).click();

  await expect(
    nav.locator('[data-slot="bot-folder-row"][data-folder-name="工程研发"]'),
  ).toHaveCount(0);
  await expect(nav.getByText('Dev Lead').first()).toBeVisible();
  await expect(nav.getByText('Researcher').first()).toBeVisible();
  await expect(nav.getByText('Daily Brief').first()).toBeVisible();

  const undoToast = page.getByTestId('folder-ungroup-undo-toast');
  await expect(undoToast).toBeVisible();
  await page.getByTestId('folder-ungroup-undo-btn').click();

  // Restored folder reappears with its members intact
  const restoredEngRow = nav
    .locator('[data-slot="bot-folder-row"][data-folder-name="工程研发"]')
    .first();
  await expect(restoredEngRow).toBeVisible();
  const restoredEngId =
    (await restoredEngRow.getAttribute('data-folder-id')) ?? '';
  expect(restoredEngId).not.toBe('');
  const restoredEngBlock = nav.locator(
    `[data-slot="bot-folder-block"][data-folder-block-id="${restoredEngId}"]`,
  );
  await expect(
    restoredEngBlock
      .locator('[data-slot="bot-folder-children"] [data-slot="bot-row"]')
      .getByText('Dev Lead')
      .first(),
  ).toBeVisible();

  // 9. Verify real Go SQLite persistence across full page reload
  await page.reload();
  const reloadedNav = page.getByRole('navigation', { name: 'Bots' });
  await expect(reloadedNav).toBeVisible();
  await expect(
    reloadedNav
      .locator('[data-slot="bot-folder-row"][data-folder-name="日常运营"]')
      .first(),
  ).toBeVisible();
  await expect(
    reloadedNav
      .locator('[data-slot="bot-folder-row"][data-folder-name="工程研发"]')
      .first(),
  ).toBeVisible();

  expect(failures).toEqual([]);
});
