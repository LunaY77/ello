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

test('frameless 3-level trace, 3-tier noise filter, turn rail, Reply quote bar, and safe dual-mode Rewind/Restore', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByText(/AgentCatalog\.resolve/).first()).toBeVisible();

  // 1. Frameless L1 -> L2 -> L3 progressive disclosure
  const l1Trigger = log.getByRole('button', { name: /工作了/ }).first();
  await expect(l1Trigger).toHaveAttribute('aria-expanded', 'false');
  await l1Trigger.click();
  await expect(l1Trigger).toHaveAttribute('aria-expanded', 'true');
  const bashRow = log.getByRole('button', {
    name: /pytest tests\/test_agents\.py/,
  });
  await expect(bashRow).toBeVisible();
  await bashRow.click();
  await expect(log.getByText(/42 passed in 2\.94s/)).toBeVisible();

  // 2. 3-tier process noise toggle (Show all / Hide successful / Zen)
  await page.getByTestId('noise-level-trigger').click();
  await page.getByRole('radio', { name: /隐藏成功步骤/ }).click();
  await expect(log.getByTestId('process-trace-hidden-note')).toBeVisible();
  await page.getByTestId('noise-level-trigger').click();
  await page.getByRole('radio', { name: /专注模式/ }).click();
  await expect(log.getByTestId('process-trace')).toBeHidden();
  await page.getByTestId('noise-level-trigger').click();
  await page.getByRole('radio', { name: /显示全部/ }).click();
  await expect(log.getByTestId('process-trace')).toBeVisible();

  // 3. Minimal vertical turn quick-jump rail stays hidden on single-turn sessions (UAT #5: >= 2 turns)
  await expect(page.getByTestId('turn-rail')).toBeHidden();

  // 4. Reply quote bar above Composer with reply_to_node_id & clear
  await log.getByRole('button', { name: '引用回复' }).first().click();
  const quoteBar = page.getByTestId('reply-quote-bar');
  await expect(quoteBar).toBeVisible();
  await expect(quoteBar).toHaveAttribute('data-reply-node-id', /^nd_seq_/);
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
  await restoreBanner
    .getByRole('button', { name: '恢复', exact: true })
    .click();
  await expect(restoreBanner).toBeHidden();
  await expect(log.getByText(/AgentCatalog\.resolve/).first()).toBeVisible();

  // 6. Adding a second turn reveals TurnRail with 2 ticks and no vertical "第 X / Y 轮" counter
  const mainComposer = page
    .getByTestId('space-pane-primary')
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
});

test('btw side chat streaming, approval, Add to chat merge, lossless Promote, and side_chats strip', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  // Open btw side chat from assistant message
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  const forkTab = page.getByTestId('fork-thread-tab');
  await expect(forkTab).toBeVisible();

  // Session header side_chats strip reflects the active side chat
  const sideChatsTrigger = page.getByTestId('side-chats-trigger');
  await expect(sideChatsTrigger).toBeVisible();
  await expect(sideChatsTrigger).toContainText('1');

  // Trigger inline approval inside btw side chat and allow it
  const sideInput = forkTab.getByTestId('composer-editor');
  await sideInput.click();
  await sideInput.fill('帮我运行测试 pytest 验证一下');
  await sideInput.press('Enter');
  const approvalCard = forkTab.getByTestId('side-chat-approval');
  await expect(approvalCard).toBeVisible();
  await approvalCard.getByRole('button', { name: '允许执行' }).click();
  await expect(forkTab.getByText(/已执行你批准的检查命令/)).toBeVisible();

  // Exit 1: Add to chat (KV-cache preserving tail append in main transcript)
  await forkTab.getByRole('button', { name: '回并主对话' }).click();
  await expect(page.getByTestId('merged-side-chat-notice')).toBeVisible();
  await expect(forkTab.getByText(/结论已回并主对话尾部/).first()).toBeVisible();

  // Open a second btw via /btw or another fork and test Exit 2: lossless Promote
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  await page
    .getByTestId('space-tab-strip-secondary')
    .getByRole('button', { name: '关闭 AgentCatalog 权限审查' })
    .click();
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  await nav.getByText('wt-5-connectors').first().click();
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  const promoteTab = page.getByTestId('fork-thread-tab');
  const promoteInput = promoteTab.getByTestId('composer-editor');
  await promoteInput.click();
  await promoteInput.fill('将连接器重连退避改为指数退避是否更稳妥？');
  await promoteInput.press('Enter');
  await expect(
    promoteTab.getByText(/主对话历史与前缀 KV Cache 保持纯净/),
  ).toBeVisible();

  await promoteTab.getByRole('button', { name: '转正会话' }).click();
  const promotedBlock = page.getByTestId('promoted-side-chat-turns');
  await expect(promotedBlock).toBeVisible();
  await expect(
    promotedBlock.getByText('将连接器重连退避改为指数退避是否更稳妥？', {
      exact: true,
    }),
  ).toBeVisible();
});

test('Bot Home Chat Tidied memory audit & Undo, Hand off dialog (3 strategies), and Continue in terminal', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav
    .getByRole('region', { name: 'Bots' })
    .getByText('Dev Lead', { exact: true })
    .first()
    .click();

  // Frameless Tidied memory receipt in Bot Home Chat -> audit modal -> Undo tidy-up
  const receipt = page.getByTestId('memory-tidy-receipt');
  await expect(receipt).toBeVisible();
  await receipt
    .getByRole('button', { name: /已整理记忆 · 查看 3 项变更/ })
    .click();

  const auditModal = page.getByRole('dialog');
  await expect(auditModal).toBeVisible();
  await expect(auditModal.getByText('9', { exact: true })).toBeVisible();
  await expect(auditModal.getByText('3.8s')).toBeVisible();
  await expect(
    auditModal.getByRole('region', { name: '新增条目' }),
  ).toBeVisible();
  await expect(
    auditModal.getByRole('region', { name: '已跳过（受保护）' }),
  ).toBeVisible();

  await auditModal.getByRole('button', { name: '撤回整理' }).click();
  await auditModal.getByRole('button', { name: '关闭', exact: true }).click();
  await expect(receipt).toContainText('已撤回上次记忆整理');

  // Switch to project session: Continue in terminal + Hand off dialog (3 strategies)
  await nav.getByText('AgentCatalog 权限审查').first().click();
  const termBtn = page.getByTestId('continue-in-terminal-btn');
  await expect(termBtn).toBeVisible();
  await termBtn.click();
  await expect(page.getByTestId('terminal-microbar')).toBeVisible();
  await expect(page.locator('.xterm').first()).toBeVisible();

  await page.getByTestId('handoff-trigger').click();
  const handoffModal = page.getByRole('dialog');
  await expect(handoffModal).toBeVisible();
  await expect(handoffModal.getByText('最新状态摘要（推荐）')).toBeVisible();
  await expect(handoffModal.getByText('摘要 + 最近轮次原文')).toBeVisible();
  await expect(handoffModal.getByText('完整对话投影')).toBeVisible();

  await handoffModal.getByTestId('handover-confirm-btn').click();
  await expect(page.getByTestId('handoff-receipt-received')).toBeVisible();
});

test('narrow 1024x720 3-pane header non-overlap, TurnRail gutter separation, modal overflow guard, and EN locale parity', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1024, height: 720 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  // Send a second turn so TurnRail is active (>= 2 turns) when wide, while hidden below 440px center pane
  const primaryComposer = page
    .getByTestId('space-pane-primary')
    .getByRole('textbox', { name: '消息' });
  await primaryComposer.click();
  await primaryComposer.fill('补充第 2 轮窄屏布局校验');
  await primaryComposer.press('Enter');
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByText('补充第 2 轮窄屏布局校验'),
  ).toBeVisible();

  // Open btw side chat so all 3 panes + SideChatsPopover are active simultaneously at 1024x720
  await page.getByRole('button', { name: '从此回复分支' }).first().click();
  await expect(page.getByTestId('fork-thread-tab')).toBeVisible();

  const header = page.getByRole('main').locator('header').first();
  const titleHeading = header.getByRole('heading', { level: 1 });
  const ownerPill = header.getByTestId('session-owner-pill');
  const sideChatsTrigger = header.getByTestId('side-chats-trigger');
  const handoffTrigger = header.getByTestId('handoff-trigger');

  const [titleBox, ownerBox, sideBox, handoffBox] = await Promise.all([
    titleHeading.boundingBox(),
    ownerPill.boundingBox(),
    sideChatsTrigger.boundingBox(),
    handoffTrigger.boundingBox(),
  ]);

  expect(titleBox).not.toBeNull();
  expect(ownerBox).not.toBeNull();
  expect(sideBox).not.toBeNull();
  expect(handoffBox).not.toBeNull();
  // Session title must remain clearly readable (not collapsed to 0px)
  expect(titleBox?.width ?? 0).toBeGreaterThan(40);
  // Owner pill and side chats trigger must NEVER overlap
  expect((ownerBox?.x ?? 0) + (ownerBox?.width ?? 0)).toBeLessThanOrEqual(
    (sideBox?.x ?? 0) + 1,
  );
  // Rightmost header control stays inside the center pane without clipping off-viewport
  expect((handoffBox?.x ?? 0) + (handoffBox?.width ?? 0)).toBeLessThanOrEqual(
    1024,
  );

  // TurnRail hides cleanly below 440px center pane width (zero overlap at 1024x720 3-pane)
  await expect(page.getByTestId('turn-rail')).toBeHidden();

  // At 1440x900 wide layout (with right panel still open), TurnRail is visible and strictly separated from message content
  await page.setViewportSize({ width: 1440, height: 900 });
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

  // Switch locale to EN and verify ProcessTrace & MemoryTidy audit modal have zero Chinese leakage and zero horizontal overflow
  await page.getByTestId('rail-account').click();
  await page.getByRole('radio', { name: 'EN', exact: true }).click();
  await page.keyboard.press('Escape');
  const log = page.getByRole('log', { name: 'Transcript' });
  await log
    .getByRole('button', { name: /Worked/ })
    .first()
    .click();
  await expect(log.getByLabel('Done').first()).toBeVisible();

  const enNav = page.getByRole('navigation', { name: 'Bots' });
  await enNav
    .getByRole('region', { name: 'Bots' })
    .getByText('Dev Lead', { exact: true })
    .first()
    .click();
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
});

test('sent UserMessage renders leading-symbol-free inline atomic chips without false positives and copies raw canonical text', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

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
  expect(rendered).toEqual([
    {
      kind: 'bot_mention',
      text: 'Dev Lead',
      title: 'Dev Lead · Claude Code',
    },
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

  await expect(log.getByText(/alice@example\.com/).last()).toBeVisible();
  await expect(log.getByText(/\$100/).last()).toBeVisible();
  await expect(log.getByText(/#ffffff/).last()).toBeVisible();

  const sentUserMsg = log.getByTestId('user-message').last();
  const copyBtn = sentUserMsg.getByRole('button', { name: '复制消息' });
  await expect(copyBtn).toBeVisible();
  await copyBtn.click();
  const copied = await page.evaluate(
    () => (window as unknown as { __copiedText?: string }).__copiedText ?? '',
  );
  expect(copied).toBe(payload);
});

test('clicking interactive file and Bot chips in Assistant Markdown opens CodeBrowserPanel and Bot context', async ({
  page,
}) => {
  shell = await startFakeShell({
    FAKE_BACKEND_STEP_MS: '80',
    FAKE_BACKEND_CHAR_MS: '5',
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: 'Bots' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  // Close right workspace panel first to verify clicking a chip auto-expands it
  await page.getByRole('button', { name: '收起右侧栏' }).click();
  await expect(page.getByRole('button', { name: '打开右侧栏' })).toBeVisible();

  // Send a prompt whose fake-backend assistant reply echoes file, dir, and @bot references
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
  await expect(assistantFileChip).toBeVisible({ timeout: 15_000 });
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

  // Click the file chip in the AI reply -> Bot Spaces v2 right split opens permissions.py in CodeBrowserPanel!
  await assistantFileChip.click();
  await expect(page.getByText('SAFE_READ_TOOLS').first()).toBeVisible();
  await expect(page.getByText('PermissionMode').first()).toBeVisible();

  // Click the Researcher Bot chip in the AI reply -> navigates to Researcher Home Chat & shows Bot info
  await assistantBotChip.click();
  await expect(
    page.getByRole('main').getByRole('heading', { name: 'Researcher' }),
  ).toBeVisible();
});
