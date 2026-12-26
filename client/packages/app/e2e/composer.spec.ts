import { expect, test, type Locator, type Page } from '@playwright/test';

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

async function connectAndOpenSession(page: Page, url: string, token: string) {
  await connectToShell(page, url, token);
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');
  const composer = page.getByRole('textbox', { name: '消息' });
  await expect(composer).toBeVisible();
  return composer;
}

async function clearComposer(page: Page, composer: Locator) {
  await composer.focus();
  await expect(composer).toBeFocused();
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('Backspace');
  await expect(composer.locator('[data-composer-token="true"]')).toHaveCount(0);
}

test('inline @bot, /skill (with conditional description bar), /cmd atomic chips and single-keystroke Backspace delete', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content: '已审查 `python/ello/agents/__init__.py` 权限白名单实现。',
    usage: {
      prompt_tokens: 18_400,
      completion_tokens: 320,
      total_tokens: 18_720,
    },
  }));

  // Expose two available models (`openai`, `gemini`) and unavailable models (`anthropic`, etc.)
  // directly from real Go ello-server's DefaultModelCatalog.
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
    createWt5Session: true,
    devLeadModel: 'openai',
  });
  const aclSessionId = seeded.aclSessionId ?? '';

  // Run one real turn so Go ello-server records non-zero context tokens and breakdown.
  const seedTurn = await server.sendMessage(
    aclSessionId,
    'Inspect AgentCatalog permissions',
  );
  expect(seedTurn.status).toBe(202);
  await server.waitForSessionIdle(aclSessionId, { minSeq: 2 });

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1024, height: 720 });
  const composer = await connectAndOpenSession(page, server.url, server.token);

  // 0. 验证 1024×720 三栏窄视口下工具栏控件零重叠、模型按钮可读、空占位符不裁切
  const modelBtn = page.getByTestId('model-picker-trigger');
  const ctxBtn = page.getByTestId('context-popover-trigger');
  await expect(modelBtn).toContainText('openai');
  const modelBox = await modelBtn.boundingBox();
  const ctxBox = await ctxBtn.boundingBox();
  expect(modelBox).not.toBeNull();
  expect(ctxBox).not.toBeNull();
  expect(modelBox?.width ?? 0).toBeGreaterThanOrEqual(60);
  expect((modelBox?.x ?? 0) + (modelBox?.width ?? 0)).toBeLessThanOrEqual(
    (ctxBox?.x ?? 0) + 1,
  );
  const emptyScrollDelta = await composer.evaluate(
    (el) => el.scrollHeight - el.clientHeight,
  );
  expect(emptyScrollDelta).toBeLessThanOrEqual(2);

  // 1. 插入 /plan 原子块（渲染为无 `/` 前缀的 `plan`）并验证单次 Backspace 整块原子删除
  await composer.click();
  await page.keyboard.type('/plan');
  await expect(page.getByRole('listbox', { name: '指令' })).toBeVisible();
  await page.keyboard.press('Enter');
  const planToken = composer.locator(
    '[data-token-kind="slash_command"][data-token-id="/plan"]',
  );
  await expect(planToken).toBeVisible();
  await expect(planToken).toHaveText('plan');
  await page.keyboard.press('Backspace');
  await expect(planToken).toHaveCount(0);

  // 2. C15: `$` 彻底静默不弹窗；句中 `/` 仅展示 Skills + 底部条件描述条 + 选中为 `skill_ref` 原子块 + 单次 Backspace 整删
  await page.keyboard.type('$100 ');
  await expect(page.getByRole('listbox')).toHaveCount(0);
  await page.keyboard.type('/pr-sum');
  const descBar = page.getByTestId('suggest-description-bar');
  await expect(descBar).toBeVisible();
  await page.keyboard.press('Enter');
  const skillToken = composer.locator('[data-token-kind="skill_ref"]').first();
  await expect(skillToken).toBeVisible();
  await expect(skillToken).toHaveText('pr-sum');
  await page.keyboard.press('Backspace');
  await expect(composer.locator('[data-token-kind="skill_ref"]')).toHaveCount(
    0,
  );
  await clearComposer(page, composer);

  // 3. 多 @bot + @file 内联保序混排：芯片后自动补单空格（无需手动敲空格），且支持行右侧 `会话 ▸` 渐进钻取
  await page.keyboard.type('Ask @dev');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await expect(
    page.getByTestId(`mention-chats-drill-${seeded.devLead.id}`),
  ).toBeVisible();
  await page.keyboard.press('Enter');
  const devToken = composer.locator(
    `[data-token-kind="bot_mention"][data-token-id="${seeded.devLead.id}"]`,
  );
  await expect(devToken).toBeVisible();
  await expect(devToken).toHaveText('Dev Lead');

  // 不手动输入前导空格，验证自动补空格让 `check` 清晰分离
  await page.keyboard.type('check @__init__');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await expect(
    page.getByRole('option', { name: /__init__\.py/ }).first(),
  ).toBeVisible();
  await page.keyboard.press('Enter');
  const fileToken = composer.locator('[data-token-kind="file_mention"]');
  await expect(fileToken).toBeVisible();
  await expect(fileToken).toHaveText('__init__.py');

  // 钻取 `会话 ▸` 选择特定会话，生成带克制次级会话标签的精准 bot_mention
  await page.keyboard.type('then @dev');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.getByTestId(`mention-chats-drill-${seeded.devLead.id}`).click();
  await expect(
    page.getByRole('listbox', { name: /Dev Lead 其他对话/ }),
  ).toBeVisible();
  await page.keyboard.press('Enter');
  const scopedBotToken = composer.locator(
    '[data-token-kind="bot_mention"][data-token-session-id]',
  );
  await expect(scopedBotToken).toBeVisible();
  await expect(scopedBotToken).toContainText('Dev Lead');
  await expect(scopedBotToken.getByTestId('token-session-scope')).toBeVisible();

  // 4. Orca 风格单图标权限弹窗（严格位于 Context 占比环右侧），点击展开四级菜单并切至完全放行琥珀警示态
  const permTrigger = page.getByTestId('permission-trigger');
  await expect(permTrigger).toBeVisible();
  const permTriggerBox = await permTrigger.boundingBox();
  expect(permTriggerBox).not.toBeNull();
  expect(permTriggerBox?.x ?? 0).toBeGreaterThanOrEqual(
    (ctxBox?.x ?? 0) + (ctxBox?.width ?? 0) - 1,
  );
  expect(
    (permTriggerBox?.x ?? 0) + (permTriggerBox?.width ?? 0),
  ).toBeLessThanOrEqual(1024);

  await permTrigger.click();
  const permMenu = page.getByTestId('permission-menu');
  await expect(permMenu).toBeVisible();
  await expect(permMenu.getByRole('menuitemradio')).toHaveCount(4);
  await permMenu.getByRole('menuitemradio', { name: /完全放行/ }).click();
  await expect(permTrigger).toHaveAttribute('data-perm-mode', 'full_access');
  await expect(permTrigger).toHaveClass(/text-\[var\(--warning\)\]/);

  const modelBoxAfterPerm = await modelBtn.boundingBox();
  const ctxBoxAfterPerm = await ctxBtn.boundingBox();
  expect(modelBoxAfterPerm?.width ?? 0).toBeGreaterThanOrEqual(60);
  expect(
    (modelBoxAfterPerm?.x ?? 0) + (modelBoxAfterPerm?.width ?? 0),
  ).toBeLessThanOrEqual((ctxBoxAfterPerm?.x ?? 0) + 1);

  // 5. Antigravity 风格极简模型列表（无 Harness 切换）+ 右侧悬浮思考强度浮层 + 独立档位记忆 + 不可用备选切换
  await modelBtn.click();
  const modelMenu = page.getByTestId('model-picker-menu');
  await expect(modelMenu).toBeVisible();
  await expect(modelMenu.getByRole('tablist')).toHaveCount(0);
  await expect(
    modelMenu.getByRole('menuitemradio', { name: /gemini/ }),
  ).toBeVisible();

  // 悬浮到 gemini：右侧展开思考强度二级浮层，非当前选中模型自身当前档位（「中」）必须清晰打勾
  await modelMenu.getByRole('menuitemradio', { name: /gemini/ }).hover();
  const effortFlyout = page.getByTestId('thinking-effort-flyout');
  await expect(effortFlyout).toBeVisible();
  await expect(effortFlyout).toContainText('思考强度');
  await expect(
    effortFlyout.getByRole('menuitemradio', { name: '中', exact: true }),
  ).toHaveAttribute('aria-checked', 'true');
  const flyoutBox = await effortFlyout.boundingBox();
  expect(flyoutBox).not.toBeNull();
  expect((flyoutBox?.y ?? 0) + (flyoutBox?.height ?? 0)).toBeLessThanOrEqual(
    720,
  );
  expect((flyoutBox?.x ?? 0) + (flyoutBox?.width ?? 0)).toBeLessThanOrEqual(
    1024,
  );
  await effortFlyout
    .getByRole('menuitemradio', { name: '高', exact: true })
    .click();
  await expect(modelMenu).toHaveCount(0);
  await expect(page.getByTestId('model-picker-trigger')).toContainText(
    'gemini',
  );

  // 再次打开：验证 openai 仍保持独立的「中」，将其切到「低」后，gemini 仍保持独立的「高」
  await page.getByTestId('model-picker-trigger').click();
  const reopenMenu = page.getByTestId('model-picker-menu');
  const openaiOption = reopenMenu.getByRole('menuitemradio', {
    name: /openai/,
  });
  await expect(openaiOption).toContainText('中');
  await openaiOption.hover();
  const openaiFlyout = page.getByTestId('thinking-effort-flyout');
  await expect(
    openaiFlyout.getByRole('menuitemradio', { name: '中', exact: true }),
  ).toHaveAttribute('aria-checked', 'true');
  await openaiFlyout
    .getByRole('menuitemradio', { name: '低', exact: true })
    .click();

  await page.getByTestId('model-picker-trigger').click();
  const verifyIndependentMenu = page.getByTestId('model-picker-menu');
  const geminiAfterOpenAI = verifyIndependentMenu.getByRole('menuitemradio', {
    name: /gemini/,
  });
  await expect(geminiAfterOpenAI).toContainText('高');
  await geminiAfterOpenAI.hover();
  await expect(
    page
      .getByTestId('thinking-effort-flyout')
      .getByRole('menuitemradio', { name: '高', exact: true }),
  ).toHaveAttribute('aria-checked', 'true');

  // 悬浮不可用模型 anthropic，核验右侧浮层备选切换按钮不溢出
  const unavailableRow = verifyIndependentMenu.getByRole('menuitemradio', {
    name: /anthropic.*不可用/,
  });
  await expect(unavailableRow).toBeVisible();
  await unavailableRow.hover();
  const fallbackBtn = page
    .getByTestId('thinking-effort-flyout')
    .getByRole('button', { name: /切换至 / });
  await expect(fallbackBtn).toBeVisible();
  const fallbackOverflow = await fallbackBtn.evaluate(
    (el) => el.scrollHeight - el.clientHeight,
  );
  expect(fallbackOverflow).toBeLessThanOrEqual(2);
  await page.keyboard.press('Escape');

  await ctxBtn.click();
  await expect(page.getByTestId('context-total-summary')).toBeVisible();
  await expect(
    page.getByRole('progressbar', { name: '上下文占用' }),
  ).toBeVisible();
  await expect(
    page.getByRole('button', { name: '查看提示词分层' }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: '压缩上下文' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: '压缩上下文' })).toHaveCount(0);

  // 6. 粘贴含 @bot / @file / /skill: / /cmd 与邮箱/金额/色值反例的纯文本回 Composer，验证自动解析为无符号原子块
  await clearComposer(page, composer);
  await composer.evaluate((el) => {
    const dt = new DataTransfer();
    dt.setData(
      'text/plain',
      'Ask @Dev Lead check @src/foo/bar.ts with /skill:review /plan email alice@example.com $100 #fff',
    );
    el.dispatchEvent(
      new ClipboardEvent('paste', {
        clipboardData: dt,
        bubbles: true,
        cancelable: true,
      }),
    );
  });
  await expect(composer.locator('[data-composer-token="true"]')).toHaveCount(4);
  await expect(
    composer.locator(
      `[data-token-kind="bot_mention"][data-token-id="${seeded.devLead.id}"]`,
    ),
  ).toHaveText('Dev Lead');
  await expect(
    composer.locator(
      '[data-token-kind="file_mention"][data-token-id="src/foo/bar.ts"]',
    ),
  ).toHaveText('bar.ts');
  await expect(
    composer.locator('[data-token-kind="skill_ref"]').first(),
  ).toHaveText('review');
  await expect(
    composer.locator(
      '[data-token-kind="slash_command"][data-token-id="/plan"]',
    ),
  ).toHaveText('plan');

  // 粘贴以原子块结尾的纯文本后自动补空格，紧接打字不粘连
  await clearComposer(page, composer);
  await composer.evaluate((el) => {
    const dt = new DataTransfer();
    dt.setData('text/plain', '@Dev Lead');
    el.dispatchEvent(
      new ClipboardEvent('paste', {
        clipboardData: dt,
        bubbles: true,
        cancelable: true,
      }),
    );
  });
  await page.keyboard.type('你好');
  await expect(composer).toContainText('Dev Lead 你好');

  // 7. 切换至英文 + 清空编辑器：验证 1024×720 窄视口下多行英文占位符完整展示且零裁切，权限项准确
  await clearComposer(page, composer);
  await switchLocaleViaSettings(page, 'en');
  const enPlaceholder = page.getByTestId('composer-placeholder');
  await expect(enPlaceholder).toContainText(
    'Ask anything. @ bots/files, / commands & skills',
  );
  const enPlaceholderOverflow = await enPlaceholder.evaluate(
    (el) => el.scrollHeight - el.clientHeight,
  );
  expect(enPlaceholderOverflow).toBeLessThanOrEqual(2);

  await permTrigger.click();
  await expect(
    page.getByTestId('permission-menu').getByText('Ask for approval'),
  ).toBeVisible();
  await expect(
    page.getByTestId('permission-menu').getByText('Approve for me'),
  ).toBeVisible();
  await page.keyboard.press('Escape');

  const enModelBtn = page.getByTestId('model-picker-trigger');
  const enModelBox = await enModelBtn.boundingBox();
  const enCtxBox = await ctxBtn.boundingBox();
  expect(enModelBox?.width ?? 0).toBeGreaterThanOrEqual(60);
  expect((enModelBox?.x ?? 0) + (enModelBox?.width ?? 0)).toBeLessThanOrEqual(
    (enCtxBox?.x ?? 0) + 1,
  );

  expect(failures).toEqual([]);
});

test('running Stop ↔ Steer morphing and ⌘Enter Queue inversion with single StrictMode promote', async ({
  page,
}) => {
  let releaseFirstTurn: () => void = () => undefined;
  const firstTurnGate = new Promise<void>((resolveGate) => {
    releaseFirstTurn = resolveGate;
  });

  mockOpenAI = await startMockOpenAIServer((ctx) => {
    if (ctx.lastUserText.includes('检查权限过滤逻辑')) {
      return {
        reasoning: '正在检查权限过滤逻辑并整理报告…',
        beforeComplete: () => firstTurnGate,
        content: '权限过滤报告已完成。',
      };
    }
    return {
      content: `已收到插队补充：${ctx.lastUserText}`,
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
  });

  const failures = trackBrowserErrors(page, server.url);
  let messagePostCount = 0;
  let promotePostCount = 0;
  page.on('request', (req) => {
    if (
      req.method() === 'POST' &&
      /\/v1\/sessions\/[^/]+\/messages$/.test(req.url())
    ) {
      messagePostCount += 1;
    }
    if (
      req.method() === 'POST' &&
      /\/v1\/sessions\/[^/]+\/queue\/[^/]+\/promote$/.test(req.url())
    ) {
      promotePostCount += 1;
    }
  });

  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    const composer = await connectAndOpenSession(
      page,
      server.url,
      server.token,
    );

    // 发送一条消息触发真实 Go Native 流式运行（由 firstTurnGate 确定性保持在 running 态）
    await composer.click();
    await page.keyboard.type('检查权限过滤逻辑并输出报告');
    await page.keyboard.press('Enter');
    await expect.poll(() => messagePostCount).toBe(1);

    // 运行中空输入：显示停止按钮
    const stopBtn = page.locator('[data-action-mode="stop"]');
    await expect(stopBtn).toBeVisible();

    // 运行中键入字符：按钮平滑变形为钴蓝 Steer（插队）
    await composer.click();
    await page.keyboard.type('顺便补充边界单测');
    const steerBtn = page.locator('[data-action-mode="steer"]');
    await expect(steerBtn).toBeVisible();

    // ⌘Enter / Ctrl+Enter 单次反转入队，弹出内联队列条并回到 Stop 态
    await page.keyboard.press('ControlOrMeta+Enter');
    await expect(page.getByTestId('composer-queue-bar')).toContainText(
      '顺便补充边界单测',
    );
    await expect(stopBtn).toBeVisible();

    // ⌥Up 撤回队尾至输入框编辑
    await composer.click();
    await page.keyboard.press('Alt+ArrowUp');
    await expect(page.getByTestId('composer-queue-bar')).toHaveCount(0);
    await expect(composer).toContainText('顺便补充边界单测');
    await expect(steerBtn).toBeVisible();

    // 再次入队并使用 ⇧⌘Enter 立即发射队首：StrictMode 下仅触发一次 promote POST 且零错误
    await page.keyboard.press('ControlOrMeta+Enter');
    await expect(page.getByTestId('composer-queue-bar')).toBeVisible();
    await page.keyboard.press('ControlOrMeta+Shift+Enter');
    await expect(page.getByTestId('composer-queue-bar')).toHaveCount(0);
    await expect.poll(() => promotePostCount).toBe(1);

    // Release gate so promoted mid-run steer message finishes cleanly without hanging teardown
    releaseFirstTurn();
    await expect(
      page
        .getByRole('log', { name: '对话' })
        .getByText('已收到插队补充：顺便补充边界单测', { exact: true }),
    ).toHaveCount(1);
    await server.waitForSessionIdle(seeded.aclSessionId ?? '');
    expect(promotePostCount).toBe(1);
    expect(failures).toEqual([]);
  } finally {
    releaseFirstTurn();
  }
});

test('32-model ModelPickerPopover scrolls internally and dynamically aligns & clamps thinking-effort flyout across top, middle, and bottom rows', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({ content: 'OK' }));

  // Load 32 models natively via real Go ello-server `$ELLO_HOME/models.json` hot-reload catalog.
  const models = Array.from({ length: 32 }, (_, idx) => {
    const label = `native-long-model-${String(idx + 1).padStart(2, '0')} (pool-${idx % 4})`;
    return {
      id: label,
      name: label,
      context: 1_000_000,
      output: 16_384,
      images: true,
      efforts: ['low', 'medium', 'high'],
    };
  });

  server = await startGoServer({
    modelsJson: {
      default: models[0]?.id,
      base_url: mockOpenAI.url,
      api_key: 'sk-local-go-e2e-mock',
      models,
    },
    workspaceFiles: DEFAULT_WORKSPACE_FILES,
  });
  await seedStandardWorkspace(server, {
    createAclSession: true,
    devLeadModel: models[0]?.id,
  });

  const failures = trackBrowserErrors(page, server.url);
  await page.setViewportSize({ width: 1280, height: 820 });
  await connectAndOpenSession(page, server.url, server.token);

  await page.getByTestId('model-picker-trigger').click();
  const menu = page.getByTestId('model-picker-menu');
  await expect(menu).toBeVisible();
  await expect(menu.getByRole('menuitemradio')).toHaveCount(32);

  // 1. Menu height is bounded and internally scrollable
  const scrollMetrics = await menu.evaluate((el) => ({
    clientHeight: el.clientHeight,
    scrollHeight: el.scrollHeight,
    overflowY: window.getComputedStyle(el).overflowY,
  }));
  expect(scrollMetrics.overflowY).toBe('auto');
  expect(scrollMetrics.clientHeight).toBeLessThanOrEqual(400);
  expect(scrollMetrics.scrollHeight).toBeGreaterThan(
    scrollMetrics.clientHeight + 400,
  );

  const menuBox = await menu.boundingBox();
  expect(menuBox).not.toBeNull();

  // 2. Hover top row (#2): flyout aligns near top row rather than pinned at menu bottom
  const topRow = menu.getByRole('menuitemradio', {
    name: /native-long-model-02/,
  });
  await topRow.hover();
  const flyout = page.getByTestId('thinking-effort-flyout');
  await expect(flyout).toBeVisible();

  const topRowBox = await topRow.boundingBox();
  const topFlyoutBox = await flyout.boundingBox();
  expect(topRowBox).not.toBeNull();
  expect(topFlyoutBox).not.toBeNull();
  expect(Math.abs((topFlyoutBox?.y ?? 0) - (topRowBox?.y ?? 0))).toBeLessThan(
    24,
  );
  expect(topFlyoutBox?.y ?? 0).toBeGreaterThanOrEqual(8);
  expect(
    (topFlyoutBox?.y ?? 0) + (topFlyoutBox?.height ?? 0),
  ).toBeLessThanOrEqual(820);

  // 3. Hover middle visible row (#5): flyout shifts down to follow the row
  const midRow = menu.getByRole('menuitemradio', {
    name: /native-long-model-05/,
  });
  await midRow.hover();
  const midRowBox = await midRow.boundingBox();
  const midFlyoutBox = await flyout.boundingBox();
  expect(midRowBox).not.toBeNull();
  expect(midFlyoutBox).not.toBeNull();
  expect(midFlyoutBox?.y ?? 0).toBeGreaterThan((topFlyoutBox?.y ?? 0) + 40);
  expect(Math.abs((midFlyoutBox?.y ?? 0) - (midRowBox?.y ?? 0))).toBeLessThan(
    24,
  );

  // 4. Scroll to bottom of list and hover last row (#32): flyout clamps cleanly inside viewport & menu bottom
  const bottomRow = menu.getByRole('menuitemradio', {
    name: /native-long-model-32/,
  });
  await bottomRow.scrollIntoViewIfNeeded();
  await bottomRow.hover();
  const bottomRowBox = await bottomRow.boundingBox();
  const bottomFlyoutBox = await flyout.boundingBox();
  expect(bottomRowBox).not.toBeNull();
  expect(bottomFlyoutBox).not.toBeNull();
  expect(bottomFlyoutBox?.y ?? 0).toBeLessThanOrEqual(
    (bottomRowBox?.y ?? 0) + 2,
  );
  expect(
    (bottomFlyoutBox?.y ?? 0) + (bottomFlyoutBox?.height ?? 0),
  ).toBeGreaterThanOrEqual(
    (bottomRowBox?.y ?? 0) + (bottomRowBox?.height ?? 0) - 4,
  );
  expect(
    (bottomFlyoutBox?.y ?? 0) + (bottomFlyoutBox?.height ?? 0),
  ).toBeLessThanOrEqual(820);
  const settledMenuBox = await menu.boundingBox();
  expect(
    (bottomFlyoutBox?.y ?? 0) + (bottomFlyoutBox?.height ?? 0),
  ).toBeLessThanOrEqual(
    (settledMenuBox?.y ?? 0) + (settledMenuBox?.height ?? 0) + 12,
  );

  // 5. Select thinking effort on scrolled bottom model -> updates trigger cleanly
  await flyout.getByRole('menuitemradio', { name: '高', exact: true }).click();
  await expect(menu).toHaveCount(0);
  await expect(page.getByTestId('model-picker-trigger')).toContainText(
    'native-long-model-32',
  );
  await expect(page.getByTestId('model-picker-trigger')).toContainText('高');

  expect(failures).toEqual([]);
});
