import { expect, test } from '@playwright/test';

import {
  connectToShell,
  openBotHistoryChat,
  openBotHomeSession,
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

async function seedAclTurnWithTrace(
  srv: GoServerHandle,
  sessionId: string,
): Promise<void> {
  const resp = await srv.sendMessage(
    sessionId,
    'AgentCatalog 现在任何 Bot 都能读到别人的工具配置，帮我审查 python/ello/agents/__init__.py 和权限白名单实现。',
  );
  expect(resp.status).toBe(202);
  await srv.waitForSessionIdle(sessionId, { minSeq: 4 });
}

async function seedMemoryTidyRun(
  srv: GoServerHandle,
  botId: string,
  homeSessionId: string,
  promptText = '请记住：提交代码严禁加 Co-Authored-By\n我平时习惯用简洁中文汇报',
): Promise<void> {
  // 1. Seed a manual-protected topic so Memory Tidy records a real `manual_maintenance` skip.
  const putManual = await srv.apiJson(
    'PUT',
    `/v1/bots/${botId}/memory/manual-rules`,
    {
      description: 'Hand-curated delivery guardrails',
      type: 'project',
      body: 'Never overwrite manual guardrails.',
      maintenance: 'manual',
    },
  );
  expect(putManual.status).toBe(200);

  // 2. Seed an auto-managed topic with duplicate lines so DefaultDeterministicTidyPlanner
  //    produces a real deduplication update and MEMORY.md diff.
  const putAuto = await srv.apiJson(
    'PUT',
    `/v1/bots/${botId}/memory/delivery-prefs`,
    {
      description: 'Commit and reporting preferences',
      type: 'feedback',
      body: [
        '- Never add Co-Authored-By trailers to commits.',
        '- Never add Co-Authored-By trailers to commits.',
        '- Keep status updates concise.',
      ].join('\n'),
      maintenance: 'auto',
    },
  );
  expect(putAuto.status).toBe(200);

  // 3. Run one real Home Chat turn so sessions_scanned >= 1.
  const msgResp = await srv.sendMessage(homeSessionId, promptText);
  expect(msgResp.status).toBe(202);
  await srv.waitForSessionIdle(homeSessionId, { minSeq: 2 });

  // 4. Trigger real Go Memory Tidy and poll until completed with real changes.
  const triggerResp = await srv.apiJson(
    'POST',
    `/v1/bots/${botId}/memory/tidy`,
    {},
  );
  expect(triggerResp.status).toBe(202);
  const tidyRunId = (triggerResp.data as { tidy_run_id: string }).tidy_run_id;

  const deadline = Date.now() + 15_000;
  while (Date.now() < deadline) {
    const runResp = await srv.apiJson(
      'GET',
      `/v1/bots/${botId}/memory/tidy-runs/${tidyRunId}`,
    );
    const runData = runResp.data as {
      status?: string;
      changes_count?: number;
    };
    if (runResp.status === 200 && runData.status === 'completed') {
      expect(runData.changes_count ?? 0).toBeGreaterThanOrEqual(1);
      return;
    }
    await new Promise<void>((resolveWait) => {
      setTimeout(resolveWait, 80);
    });
  }
  throw new Error(`Timed out waiting for memory tidy run ${tidyRunId}`);
}

test('frameless 3-level trace, 3-tier noise filter, turn rail, Reply quote bar, and safe dual-mode Rewind/Restore', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (
      ctx.lastUserText.includes('AgentCatalog 现在任何 Bot') &&
      !ctx.hasToolOutput
    ) {
      return {
        reasoning: '核对 AgentCatalog.resolve() 与 PermissionMode 白名单。',
        toolCalls: [
          {
            id: 'call_acl_read',
            name: 'read',
            arguments: { file_path: 'python/ello/agents/__init__.py' },
          },
          {
            id: 'call_acl_bash',
            name: 'bash',
            arguments: { command: 'printf "42 passed in 2.94s\\n"' },
          },
        ],
      };
    }
    if (ctx.hasToolOutput) {
      return {
        content:
          '已审查 `python/ello/agents/__init__.py`：`AgentCatalog.resolve()` 已按 `PermissionMode` 过滤工具列表。',
      };
    }
    return {
      content: `第 2 轮核查完成：${ctx.lastUserText}`,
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
    devLeadPermissionMode: 'full_access',
  });
  await seedAclTurnWithTrace(server, seeded.aclSessionId ?? '');

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByText(/AgentCatalog\.resolve/).first()).toBeVisible();

  // 1. Default process noise hides successful tool steps; switch to show_all for frameless ProcessTimeline progressive disclosure
  await expect(log.getByTestId('process-trace-hidden-note')).toBeVisible();
  await page.getByTestId('chrome-session-menu-trigger').click();
  await page.getByTestId('noise-level-option-show_all').click();

  const l1Trigger = log
    .getByTestId('process-trace')
    .first()
    .getByRole('button')
    .first();
  await expect(l1Trigger).toHaveAttribute('aria-expanded', 'false');
  await l1Trigger.click();
  await expect(l1Trigger).toHaveAttribute('aria-expanded', 'true');
  const bashRow = log.getByRole('button', {
    name: /42 passed in 2\.94s/,
  });
  await expect(bashRow).toBeVisible();
  await bashRow.click();
  await expect(log.getByText(/42 passed in 2\.94s/).last()).toBeVisible();

  // 2. 3-tier process noise toggle (Show all / Hide successful / Zen) inside TopBar session menu
  await page.getByTestId('chrome-session-menu-trigger').click();
  await page.getByTestId('noise-level-option-hide_successful').click();
  await expect(log.getByTestId('process-trace-hidden-note')).toBeVisible();
  await page.getByTestId('chrome-session-menu-trigger').click();
  await page.getByTestId('noise-level-option-zen').click();
  await expect(log.getByTestId('process-trace')).toBeHidden();
  await page.getByTestId('chrome-session-menu-trigger').click();
  await page.getByTestId('noise-level-option-show_all').click();
  await expect(log.getByTestId('process-trace')).toBeVisible();

  // 3. Minimal vertical turn quick-jump rail stays hidden on single-turn sessions (>= 2 turns)
  await expect(page.getByTestId('turn-rail')).toBeHidden();

  // 4. Reply quote bar above Composer with reply_to_node_id & clear
  await log.getByRole('button', { name: '引用回复' }).first().click();
  const quoteBar = page.getByTestId('reply-quote-bar');
  await expect(quoteBar).toBeVisible();
  await expect(quoteBar).toHaveAttribute('data-reply-node-id', /^nd_/);
  await quoteBar.getByRole('button', { name: '取消引用' }).click();
  await expect(quoteBar).toBeHidden();

  // 5. Dual-mode safe Rewind dialog (Cancel focused by default, Revert files disabled without file edits) & top Restore banner
  await log.getByRole('button', { name: '回退到此处' }).first().click();
  const rewindDialog = page.getByRole('dialog');
  await expect(rewindDialog).toBeVisible();
  await expect(
    rewindDialog.getByRole('button', { name: '取消' }),
  ).toBeFocused();
  await expect(
    rewindDialog.getByRole('button', { name: '同时还原文件' }),
  ).toBeDisabled();
  await expect(
    rewindDialog.getByText('此节点之后没有磁盘文件改动，无需还原文件。'),
  ).toBeVisible();

  await rewindDialog
    .getByRole('button', { name: '回退并保留文件改动' })
    .click();
  await expect(rewindDialog).toBeHidden();
  await expect(page.getByRole('textbox', { name: '消息' })).toContainText(
    /AgentCatalog 现在任何 Bot 都能读到别人的工具配置/,
  );

  // Server-backed Restore banner at top of transcript
  const restoreBanner = page.getByRole('region', { name: '恢复' });
  await expect(restoreBanner).toBeVisible();
  await expect(restoreBanner).toHaveAttribute('data-rewind-id', /^rw_/);
  await restoreBanner.getByTestId('rewind-restore-btn').click();
  await expect(restoreBanner).toBeHidden();
  await expect(log.getByText(/AgentCatalog\.resolve/).first()).toBeVisible();

  // 6. Adding a second turn reveals TurnRail with 2 ticks and no vertical "第 X / Y 轮" counter
  const mainComposer = page
    .getByTestId('split-pane-g-1')
    .getByRole('textbox', { name: '消息' });
  await mainComposer.click();
  await mainComposer.fill('继续核查第 2 轮权限边界');
  await mainComposer.press('Enter');
  await expect(
    log.getByTestId('user-message-body').filter({
      hasText: '继续核查第 2 轮权限边界',
    }),
  ).toBeVisible();
  const rail = page.getByTestId('turn-rail');
  await expect(rail).toBeVisible();
  await expect(rail).not.toContainText(/第 \d+ \/ \d+ 轮/);

  await server.waitForSessionIdle(seeded.aclSessionId ?? '');
  expect(failures).toEqual([]);
});

test('btw side chat streaming, real inb_* approval, Add to chat merge, lossless Promote, and SideQuestionFoldRow', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (ctx.lastUserText.includes('pytest') && !ctx.hasToolOutput) {
      return {
        reasoning: '准备在旁路会话中运行检查命令',
        toolCalls: [
          {
            id: 'call_btw_bash',
            name: 'bash',
            arguments: { command: 'printf "42 passed in 0.84s\\n"' },
          },
        ],
      };
    }
    if (ctx.hasToolOutput) {
      return {
        content:
          '已执行你批准的检查命令：tests/test_agents.py 42 passed in 0.84s。',
      };
    }
    if (ctx.lastUserText.includes('指数退避')) {
      return {
        content:
          '主对话历史与前缀 KV Cache 保持纯净，指数退避方案可直接转正为独立会话。',
      };
    }
    return {
      content: '已确认当前会话基准状态。',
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
    createWt5Session: true,
    devLeadPermissionMode: 'ask',
  });

  // Seed one initial turn on both sessions so each has an assistant message with Fork button.
  for (const sid of [seeded.aclSessionId ?? '', seeded.wt5SessionId ?? '']) {
    const r = await server.sendMessage(sid, '初始化基准状态');
    expect(r.status).toBe(202);
    await server.waitForSessionIdle(sid, { minSeq: 2 });
  }

  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // Open btw side chat from assistant message -> SideQuestionPane opens in right split pane
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  const sidePane = page.getByTestId('side-question-pane');
  await expect(sidePane).toBeVisible();

  // Main transcript renders a reopenable SideQuestionFoldRow
  await expect(
    page.locator('[data-testid^="side-question-fold-row-"]').first(),
  ).toBeVisible();

  // Trigger real Native inline approval inside btw side chat (real inb_* ID, zero apr-* shim) and allow it
  const sideInput = sidePane.getByTestId('side-question-input');
  await sideInput.click();
  await sideInput.fill('帮我运行测试 pytest 验证一下');
  await sideInput.press('Enter');
  const approvalCard = sidePane.getByTestId('side-chat-approval');
  await expect(approvalCard).toBeVisible({ timeout: 20_000 });
  await expect(approvalCard).toHaveAttribute('data-approval-id', /^inb_/);
  await approvalCard.getByRole('button', { name: '允许执行' }).click();
  await expect(sidePane.getByText(/已执行你批准的检查命令/)).toBeVisible({
    timeout: 20_000,
  });

  // Exit 1: 带回结论 (editable preview modal -> KV-cache preserving tail append in main transcript via SideQuestionFoldRow)
  await sidePane.getByTestId('side-question-merge-btn').click();
  const mergeModal = page.getByTestId('side-question-merge-modal');
  await expect(mergeModal).toBeVisible();
  const mergeEditor = mergeModal.getByTestId('side-question-merge-editor');
  await expect(mergeEditor).not.toHaveValue('', { timeout: 15_000 });
  const confirmMergeBtn = mergeModal.getByTestId(
    'side-question-merge-confirm-btn',
  );
  await expect(confirmMergeBtn).toBeEnabled({ timeout: 15_000 });
  await confirmMergeBtn.click();
  await expect(mergeModal).toBeHidden();
  await expect(
    sidePane.getByTestId('side-question-merged-notice'),
  ).toBeVisible();
  const conclusionCard = page
    .locator('[data-testid^="side-question-conclusion-"]')
    .first();
  await expect(conclusionCard).toBeVisible();
  await expect(conclusionCard).not.toContainText('<side_chat_conclusion');

  // Open a second btw on wt-5-connectors and test Exit 2: lossless 转成会话
  await openBotHistoryChat(page, 'Dev Lead', 'wt-5-connectors');
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  const promotePane = page.getByTestId('side-question-pane');
  const promoteInput = promotePane.getByTestId('side-question-input');
  await promoteInput.click();
  await promoteInput.fill('将连接器重连退避改为指数退避是否更稳妥？');
  await promoteInput.press('Enter');
  await expect(
    promotePane.getByText(/主对话历史与前缀 KV Cache 保持纯净/),
  ).toBeVisible({ timeout: 20_000 });

  await promotePane.getByTestId('side-question-promote-btn').click();
  const promotedBlock = page.getByTestId('promoted-side-chat-turns');
  await expect(promotedBlock).toBeVisible();
  await expect(
    promotedBlock.getByText('将连接器重连退避改为指数退避是否更稳妥？', {
      exact: true,
    }),
  ).toBeVisible();

  expect(failures).toEqual([]);
});

test('Bot Home Chat Tidied memory audit & Undo, Hand off dialog (3 strategies), and Continue in terminal', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content: '已记录你的偏好与仓库规范。',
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
  });

  await seedMemoryTidyRun(
    server,
    seeded.devLead.id,
    seeded.devLead.homeSessionId,
  );

  // Seed one turn on AgentCatalog session so handover has active context.
  const aclId = seeded.aclSessionId ?? '';
  const aclMsg = await server.sendMessage(aclId, '准备移交权限审查会话');
  expect(aclMsg.status).toBe(202);
  await server.waitForSessionIdle(aclId, { minSeq: 2 });

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await openBotHomeSession(page, 'Dev Lead');

  // Frameless Tidied memory receipt in Bot Home Chat -> audit modal -> Undo tidy-up
  const receipt = page.getByTestId('memory-tidy-receipt');
  await expect(receipt).toBeVisible();
  await receipt
    .getByRole('button', { name: /已整理记忆 · 查看 \d+ 项变更/ })
    .click();

  const auditModal = page.getByRole('dialog');
  await expect(auditModal).toBeVisible();
  await expect(
    auditModal.getByRole('region', { name: '更新主题' }),
  ).toBeVisible();
  await expect(
    auditModal.getByRole('region', { name: '已跳过（受保护）' }),
  ).toBeVisible();

  await auditModal.getByRole('button', { name: '撤回整理' }).click();
  await auditModal.getByRole('button', { name: '关闭', exact: true }).click();
  await expect(receipt).toContainText('已撤回上次记忆整理');

  // Switch to project session: Continue in terminal + Hand off dialog (3 strategies) via TopBar session menu
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  await page.getByTestId('chrome-session-menu-trigger').click();
  const termBtn = page.getByTestId('continue-in-terminal-btn');
  await expect(termBtn).toBeVisible();
  await termBtn.click();
  await expect(page.locator('[data-pty-pane]').first()).toBeVisible();
  await expect(page.locator('.xterm').first()).toBeVisible();

  await page.getByTestId('chrome-session-menu-trigger').click();
  await page.getByTestId('handoff-trigger').click();
  const handoffModal = page.getByRole('dialog');
  await expect(handoffModal).toBeVisible();
  await expect(handoffModal.getByText('最新状态摘要（推荐）')).toBeVisible();
  await expect(handoffModal.getByText('摘要 + 最近轮次原文')).toBeVisible();
  await expect(handoffModal.getByText('完整对话投影')).toBeVisible();

  await handoffModal.getByTestId('handover-confirm-btn').click();
  await expect(page.getByTestId('handoff-receipt-received')).toBeVisible();

  expect(failures).toEqual([]);
});

test('narrow 1024x720 3-pane header non-overlap, TurnRail gutter separation, modal overflow guard, and EN locale labels', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (
      ctx.lastUserText.includes('AgentCatalog 现在任何 Bot') &&
      !ctx.hasToolOutput
    ) {
      return {
        reasoning: 'Inspecting AgentCatalog permission whitelist',
        toolCalls: [
          {
            id: 'call_narrow_read',
            name: 'read',
            arguments: { file_path: 'python/ello/agents/__init__.py' },
          },
        ],
      };
    }
    if (ctx.hasToolOutput) {
      return {
        content: 'Reviewed AgentCatalog.resolve() permission boundary.',
      };
    }
    return {
      content: 'Noted preference for tidy audit.',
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
    devLeadPermissionMode: 'full_access',
  });
  await seedAclTurnWithTrace(server, seeded.aclSessionId ?? '');
  await seedMemoryTidyRun(
    server,
    seeded.devLead.id,
    seeded.devLead.homeSessionId,
    'Remember: never add Co-Authored-By trailers to commits\nI prefer concise English status updates',
  );

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1024, height: 720 });
  await connectToShell(page, server.url, server.token);

  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // Send a second turn so TurnRail is active (>= 2 turns) when wide, while hidden below 440px center pane
  const primaryComposer = page
    .getByRole('main')
    .getByRole('textbox', { name: '消息' })
    .first();
  await primaryComposer.click();
  await primaryComposer.fill('补充第 2 轮窄屏布局校验');
  await primaryComposer.press('Enter');
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByTestId('user-message-body')
      .filter({ hasText: '补充第 2 轮窄屏布局校验' }),
  ).toBeVisible();
  await server.waitForSessionIdle(seeded.aclSessionId ?? '');

  // Verify 1024x720 TopBar breadcrumb and permanent '+' action non-overlap before opening narrow side-question overlay
  const topbar = page.getByTestId('chrome-topbar');
  const botCrumb = topbar.getByTestId('chrome-zoom-bot-sessions');
  const sessionTitleCrumb = topbar.getByTestId('chrome-zoom-session-title');
  const sessionMenuTrigger = topbar.getByTestId('chrome-session-menu-trigger');
  const newTabBtn = topbar.getByTestId('chrome-new-session');

  const [botBox, titleBox, menuBox, newTabBox] = await Promise.all([
    botCrumb.boundingBox(),
    sessionTitleCrumb.boundingBox(),
    sessionMenuTrigger.boundingBox(),
    newTabBtn.boundingBox(),
  ]);

  expect(botBox).not.toBeNull();
  expect(titleBox).not.toBeNull();
  expect(menuBox).not.toBeNull();
  expect(newTabBox).not.toBeNull();
  expect(titleBox?.width ?? 0).toBeGreaterThan(32);
  expect((botBox?.x ?? 0) + (botBox?.width ?? 0)).toBeLessThanOrEqual(
    (titleBox?.x ?? 0) + 24,
  );
  expect((menuBox?.x ?? 0) + (menuBox?.width ?? 0)).toBeLessThanOrEqual(
    (newTabBox?.x ?? 0) + 1,
  );
  expect((newTabBox?.x ?? 0) + (newTabBox?.width ?? 0)).toBeLessThanOrEqual(
    1024,
  );

  // Open btw side question at 1024x720 -> SideQuestionPane renders cleanly without clipping
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  await expect(page.getByTestId('side-question-pane')).toBeVisible();

  // TurnRail hides cleanly below 440px center pane width (zero overlap at 1024x720 3-pane)
  await expect(page.getByTestId('turn-rail')).toBeHidden();

  // At 1440x900 wide layout (with right panel still open), TurnRail is visible and strictly separated from message content
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByTestId('chrome-session-menu-trigger').click();
  await page.getByTestId('noise-level-option-show_all').click();
  const turnRail = page.getByTestId('turn-rail');
  await expect(turnRail).toBeVisible();
  const railBox = await turnRail.boundingBox();
  const traceBox = await page
    .getByTestId('process-trace')
    .first()
    .boundingBox();
  const userMsgBox = await page
    .getByRole('log', { name: '对话' })
    .getByText(/AgentCatalog 现在任何 Bot 都能读到别人的工具配置/)
    .first()
    .boundingBox();
  expect(railBox).not.toBeNull();
  expect(traceBox).not.toBeNull();
  expect(userMsgBox).not.toBeNull();
  expect(railBox?.x ?? 0).toBeGreaterThanOrEqual(
    (traceBox?.x ?? 0) + (traceBox?.width ?? 0) - 1,
  );
  expect(railBox?.x ?? 0).toBeGreaterThanOrEqual(
    (userMsgBox?.x ?? 0) + (userMsgBox?.width ?? 0) - 1,
  );

  // Switch locale to EN and verify ProcessTimeline & MemoryTidy audit modal have zero Chinese leakage and zero horizontal overflow
  await switchLocaleViaSettings(page, 'en');
  const log = page.getByRole('log', { name: 'Transcript' });
  await log
    .getByTestId('process-trace')
    .first()
    .getByRole('button')
    .first()
    .click();
  await expect(log.getByLabel('Done').first()).toBeVisible();

  await openBotHomeSession(page, 'Dev Lead');
  const receipt = page.getByTestId('memory-tidy-receipt');
  await expect(receipt).toContainText('Tidied memory');
  await receipt.getByRole('button').click();

  const auditModal = page.getByRole('dialog');
  await expect(auditModal).toBeVisible();
  await expect(auditModal.getByText('Memory tidy-up audit')).toBeVisible();
  const auditMetrics = await auditModal.evaluate((el) => ({
    scrollWidth: el.scrollWidth,
    clientWidth: el.clientWidth,
    text: el.textContent,
  }));
  expect(auditMetrics.scrollWidth).toBeLessThanOrEqual(
    auditMetrics.clientWidth + 1,
  );
  expect(auditMetrics.text).not.toMatch(/[\u4e00-\u9fff]/);

  expect(failures).toEqual([]);
});

test('sent UserMessage renders leading-symbol-free inline atomic chips without false positives and copies raw canonical text', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content: '已解析全部引用与原样文本。',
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
  });

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  await page.evaluate(() => {
    const win = window as unknown as { __copiedText?: string };
    win.__copiedText = '';
    Object.defineProperty(navigator, 'clipboard', {
      value: {
        writeText: (value: string) => {
          win.__copiedText = value;
          return Promise.resolve();
        },
      },
      configurable: true,
    });
  });

  const payload =
    '请 @Dev Lead 用 $code-review 和 /skill:frontend-design 检查 @src/app.tsx，再运行 /compact 并关联 #design-review；保持 alice@example.com https://example.com/a/b $100 #ffffff 原样。';
  const composer = page.getByRole('textbox', { name: '消息' });
  await composer.fill(payload);
  await page.getByRole('button', { name: '发送' }).click();

  const log = page.getByRole('log', { name: '对话' });
  const chips = log.locator('[data-transcript-token="true"]');
  await expect(chips).toHaveCount(6);

  const rendered = await chips.evaluateAll((els) =>
    els.map((el) => ({
      kind: el.getAttribute('data-token-kind'),
      text: el.textContent,
      title: el.getAttribute('title'),
    })),
  );
  expect(rendered[0]).toMatchObject({
    kind: 'bot_mention',
    text: 'Dev Lead',
  });
  expect(rendered.slice(1)).toEqual([
    { kind: 'skill_ref', text: 'code-review', title: '$code-review' },
    {
      kind: 'skill_ref',
      text: 'frontend-design',
      title: '/skill:frontend-design',
    },
    { kind: 'file_mention', text: 'app.tsx', title: 'src/app.tsx' },
    { kind: 'slash_command', text: 'compact', title: '/compact' },
    { kind: 'chat_mention', text: 'design-review', title: '#design-review' },
  ]);

  const sentUserMsg = log.getByTestId('user-message').last();
  await expect(sentUserMsg.getByText(/alice@example\.com/)).toBeVisible();
  await expect(sentUserMsg.getByText(/\$100/)).toBeVisible();
  await expect(sentUserMsg.getByText(/#ffffff/)).toBeVisible();

  const copyBtn = sentUserMsg.getByRole('button', { name: '复制消息' });
  await expect(copyBtn).toBeVisible();
  await copyBtn.click();
  const copied = await page.evaluate(
    () => (window as unknown as { __copiedText?: string }).__copiedText ?? '',
  );
  expect(copied).toBe(payload);

  await server.waitForSessionIdle(seeded.aclSessionId ?? '');
  expect(failures).toEqual([]);
});

test('clicking interactive file and Bot chips in Assistant Markdown opens CodeBrowserPanel and Bot context', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content:
      '已核对 `python/ello/agents/permissions.py:18-24` 与目录 `python/ello/agents/`，建议同步通知 @Researcher 复核。',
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
  });

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectToShell(page, server.url, server.token);

  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // Session starts in clean single-pane layout; clicking a file chip auto-opens the split CodeBrowser pane
  await expect(page.getByTestId('split-pane-g-2')).toHaveCount(0);

  // Send a prompt whose real Go Native assistant reply includes file, dir, and @bot references
  const composer = page.getByRole('textbox', { name: '消息' });
  await composer.fill(
    '请查看 `python/ello/agents/permissions.py:18-24` 和 `python/ello/agents/` 并通知 @Researcher',
  );
  await page.getByRole('button', { name: '发送' }).click();

  const log = page.getByRole('log', { name: '对话' });
  const assistantFileChip = log
    .locator(
      '[data-assistant-ref="file"][data-ref-path="python/ello/agents/permissions.py"]',
    )
    .first();
  await expect(assistantFileChip).toBeVisible({ timeout: 20_000 });
  await expect(assistantFileChip).toHaveText('permissions.py:18-24');

  const assistantDirChip = log
    .locator(
      '[data-assistant-ref="file"][data-ref-dir="true"][data-ref-path="python/ello/agents"]',
    )
    .first();
  await expect(assistantDirChip).toBeVisible();

  const assistantBotChip = log
    .locator('[data-assistant-ref="bot"][data-ref-bot="Researcher"]')
    .first();
  await expect(assistantBotChip).toBeVisible();
  await expect(assistantBotChip).toHaveText('Researcher');

  // Click the file chip in the AI reply -> right split opens real permissions.py from Go server!
  await assistantFileChip.click();
  await expect(page.getByTestId('split-pane-g-2')).toBeVisible();
  await expect(page.getByText('SAFE_READ_TOOLS').first()).toBeVisible();
  await expect(page.getByText('PermissionMode').first()).toBeVisible();

  // Click the Researcher Bot chip in the AI reply -> navigates to Researcher Bot Overview (/b/:botId)
  await assistantBotChip.click();
  await expect(page.getByTestId('bot-overview-page')).toBeVisible();
  await expect(page.getByTestId('bot-overview-page')).toContainText(
    'Researcher',
  );

  await server.waitForSessionIdle(seeded.aclSessionId ?? '');
  expect(failures).toEqual([]);
});
