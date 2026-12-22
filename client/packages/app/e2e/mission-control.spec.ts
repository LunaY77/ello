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

test('Mission Control (C27 v3 Phase 1): zero-form 9+ bot multi-select, delegation tree with read-only Checklist, morphing approval, and Cmd+Shift+U', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (!ctx.hasToolOutput) {
      return {
        reasoning: 'Preparing to run git push check for PR #95',
        toolCalls: [
          {
            id: 'call_mc_pr95',
            name: 'bash',
            arguments: { command: 'printf "PR #95 pushed\\n"' },
          },
        ],
      };
    }
    return {
      content: 'PR #95 push verification completed.',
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
    devLeadPermissionMode: 'ask',
  });
  const aclSessionId = seeded.aclSessionId;
  expect(aclSessionId).toBeTruthy();

  // Trigger a real Native tool approval in `ask` mode so Go ello-server persists a real pending cmd inbox item.
  const msgResp = await server.sendMessage(
    aclSessionId ?? '',
    'Push branch and create PR #95',
  );
  expect(msgResp.status).toBe(202);
  const pendingInbox = await server.waitForPendingInbox(
    (item) => item.kind === 'cmd' && item.session_id === aclSessionId,
  );

  // Create in_progress WorkItem and link the real pending cmd inbox approval (auto-bubbles to Needs you).
  const prItemResp = await server.apiJson('POST', '/v1/items', {
    title: '推送分支并创建 PR #95',
    owner_bot_id: seeded.devLead.id,
    project_id: seeded.projectId,
    worktree_id: seeded.worktreeId,
    session_id: aclSessionId,
    status: 'in_progress',
    priority: 'p0',
  });
  expect(prItemResp.status).toBe(201);
  const prItemId = (prItemResp.data as { id: string }).id;
  const linkResp = await server.apiJson('POST', `/v1/items/${prItemId}/links`, {
    link_kind: 'inbox_item',
    target_ref: pendingInbox.id,
    inbox_item_id: pendingInbox.id,
    label: 'PR #95 approval',
  });
  expect(linkResp.status).toBe(201);

  // Create delegated parent-child WorkItems with a 3-step read-only Markdown checklist on the child.
  const parentResp = await server.apiJson('POST', '/v1/items', {
    title: '交付 C27 全局 Mission Control MVP',
    owner_bot_id: seeded.devLead.id,
    project_id: seeded.projectId,
    status: 'in_progress',
    priority: 'p1',
  });
  expect(parentResp.status).toBe(201);
  const parentId = (parentResp.data as { id: string }).id;

  const childResp = await server.apiJson('POST', '/v1/items', {
    title: '封装游标分页 API 与控制面路由',
    parent_item_id: parentId,
    owner_bot_id: seeded.researcher.id,
    origin_bot_id: seeded.devLead.id,
    project_id: seeded.projectId,
    session_id: aclSessionId,
    status: 'in_progress',
    priority: 'p1',
    description: [
      '完成游标分页接口与工作项列表投影。',
      '',
      '- [x] 定义游标分页查询参数与索引',
      '- [x] 打通真实 Go 控制面路由与测试',
      '- [ ] 校验前端抽屉无状态变更约束',
    ].join('\n'),
  });
  expect(childResp.status).toBe(201);

  const failures = trackBrowserErrors(page, server.url);
  await connectToShell(page, server.url, server.token);

  await page.getByTestId('rail-tasks').click();

  // 1. Page loads with single-layer header, ZERO + New Item button, and ZERO @ bot prefix
  await expect(page.getByTestId('mission-control-page')).toBeVisible();
  await expect(page.getByTestId('mc-new-item-btn')).toHaveCount(0);
  await expect(
    page
      .locator('[data-slot="mc-row"]')
      .filter({ hasText: '推送分支并创建 PR #95' }),
  ).toBeVisible();

  // 2. First Needs you item auto-focuses and opens same-layer shared Scheme A+ drawer
  const detailView = page.getByTestId('item-detail-view');
  await expect(detailView).toBeVisible();

  // 3. Morphing dual-capsule approval: [允许执行] -> [仅此次] -> real POST /v1/inbox/{id}/resolve
  await detailView.getByRole('button', { name: '允许执行' }).click();
  await expect(
    detailView.getByRole('button', { name: '本会话允许' }),
  ).toBeVisible();
  await detailView.getByRole('button', { name: '仅此次' }).click();

  // 4. Close drawer with Escape, open Bot multi-select via B key
  await page.keyboard.press('Escape');
  await page.keyboard.press('b');
  await expect(page.getByTestId('mc-bot-picker-popover')).toBeVisible();
  await page.keyboard.press('Escape');

  // 5. Expand parent-child tree & click delegated child row -> NEVER mutates status, shows parent breadcrumb & read-only Checklist
  const parentRow = page
    .locator('[data-slot="mc-row"]')
    .filter({ hasText: '交付 C27 全局 Mission Control MVP' });
  await parentRow.locator('[data-slot="mc-expand-btn"]').click();

  const childRow = page
    .locator('[data-row-variant="child"]')
    .filter({ hasText: '封装游标分页 API 与控制面路由' });
  await expect(childRow).toBeVisible();
  await childRow.click();

  // Scheme B: Parent & Chat live in metadata table (zero top-right "打开会话" button, zero top-left pill)
  await expect(detailView.getByTestId('item-open-session-btn')).toHaveCount(0);
  await expect(detailView.getByTestId('item-parent-row')).toBeVisible();
  await expect(detailView.getByTestId('item-chat-row')).toBeVisible();
  await expect(detailView.getByTestId('readonly-checklist-card')).toBeVisible();
  await expect(detailView.getByTestId('readonly-checklist-row')).toHaveCount(3);

  // Navigate back to parent via Scheme B Parent row -> shows 委派子项 & hides Parent row on root
  await detailView.getByTestId('item-parent-row').click();
  await expect(detailView.getByText('委派子项')).toBeVisible();
  await expect(detailView.getByTestId('item-parent-row')).toHaveCount(0);

  // 6. Navigate away and test global Cmd+Shift+U jump back to Mission Control
  await page.getByTestId('rail-bots').click();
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

  await server.waitForSessionIdle(aclSessionId ?? '');
  expect(failures).toEqual([]);
});
