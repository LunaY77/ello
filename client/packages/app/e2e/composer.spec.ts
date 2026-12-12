import { expect, test, type Locator, type Page } from '@playwright/test';

import { SEED_BOT_IDS } from '../src/testing/fake-seed';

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

async function connectAndOpenSession(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  const nav = page.getByRole('navigation', { name: 'Bots' });
  await expect(nav).toBeVisible();
  await nav.getByText('AgentCatalog 权限审查').first().click();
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
  const consoleErrors: string[] = [];
  page.on('console', (msg) => {
    if (msg.type() === 'error') consoleErrors.push(msg.text());
  });
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1024, height: 720 });
  const composer = await connectAndOpenSession(page);

  // 0. 验证 1024×720 三栏窄视口下工具栏控件零重叠、模型按钮可读、空占位符不裁切
  const modelBtn = page.getByRole('button', { name: /Claude Opus 5\.5/ });
  const ctxBtn = page.getByRole('button', { name: /Context / });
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
  await page.keyboard.type('/');
  const descBar = page.getByTestId('suggest-description-bar');
  await expect(descBar).toBeVisible();
  await page.keyboard.press('ArrowDown');
  await expect(descBar).toBeVisible();
  await page.keyboard.press('Enter');
  const skillToken = composer.locator(
    '[data-token-kind="skill_ref"][data-token-id="skill:pr-sum"]',
  );
  await expect(skillToken).toBeVisible();
  await expect(skillToken).toHaveText('pr-sum');
  await page.keyboard.press('Backspace');
  await expect(skillToken).toHaveCount(0);
  // 清空 `$100 ` 前缀，为后续 @bot 混排断言做准备
  await page.keyboard.press('Meta+a');
  await page.keyboard.press('Backspace');

  // 3. 多 @bot + @file 内联保序混排：芯片后自动补单空格（无需手动敲空格），且支持行右侧 `会话 ▸` 渐进钻取
  await page.keyboard.type('Ask @dev');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await expect(
    page.getByTestId(`mention-chats-drill-${SEED_BOT_IDS.devLead}`),
  ).toBeVisible();
  await page.keyboard.press('Enter');
  const devToken = composer.locator(
    `[data-token-kind="bot_mention"][data-token-id="${SEED_BOT_IDS.devLead}"]`,
  );
  await expect(devToken).toBeVisible();
  await expect(devToken).toHaveText('Dev Lead');

  // 不手动输入前导空格，验证自动补空格让 `check` 清晰分离
  await page.keyboard.type('check @__init__');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.keyboard.press('Enter');
  const fileToken = composer.locator('[data-token-kind="file_mention"]');
  await expect(fileToken).toBeVisible();
  await expect(fileToken).toHaveText('__init__.py');

  // 钻取 `会话 ▸` 选择特定会话，生成带克制次级会话标签的精准 bot_mention
  await page.keyboard.type('then @dev');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.getByTestId(`mention-chats-drill-${SEED_BOT_IDS.devLead}`).click();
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

  // 5. Antigravity 风格极简模型列表（无 Harness 切换、无 Usage/Upgrade/New）+ 右侧悬浮思考强度浮层 + 不可用备选切换
  await modelBtn.click();
  const modelMenu = page.getByTestId('model-picker-menu');
  await expect(modelMenu).toBeVisible();
  await expect(modelMenu.getByRole('tablist')).toHaveCount(0);
  await expect(
    modelMenu.getByRole('menuitemradio', { name: /Claude Sonnet 5\.5/ }),
  ).toBeVisible();

  // 悬浮到 Claude Sonnet 5.5：右侧展开思考强度二级浮层，悬停移入点击「高」同时切换模型与思考强度
  await modelMenu
    .getByRole('menuitemradio', { name: /Claude Sonnet 5\.5/ })
    .hover();
  const effortFlyout = page.getByTestId('thinking-effort-flyout');
  await expect(effortFlyout).toBeVisible();
  await expect(effortFlyout).toContainText('思考强度');
  // 问题 2：非当前选中模型（Sonnet）悬浮时，其自身当前档位（「中」）必须清晰打勾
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
    'Claude Sonnet 5.5',
  );

  // 问题 1 + 问题 2：再次打开，验证 Opus 仍保持独立的「中」（不被 Sonnet 的「高」污染），且悬浮非当前 Opus 时「中」打勾；将 Opus 切到「超高」后，Sonnet 仍保持独立的「高」且悬浮时「高」打勾
  await page.getByTestId('model-picker-trigger').click();
  const reopenMenu = page.getByTestId('model-picker-menu');
  const opusOption = reopenMenu.getByRole('menuitemradio', {
    name: /Claude Opus 5\.5/,
  });
  await expect(opusOption).toContainText('中');
  await opusOption.hover();
  const opusFlyout = page.getByTestId('thinking-effort-flyout');
  await expect(
    opusFlyout.getByRole('menuitemradio', { name: '中', exact: true }),
  ).toHaveAttribute('aria-checked', 'true');
  await opusFlyout
    .getByRole('menuitemradio', { name: '超高', exact: true })
    .click();

  await page.getByTestId('model-picker-trigger').click();
  const verifyIndependentMenu = page.getByTestId('model-picker-menu');
  const sonnetAfterOpus = verifyIndependentMenu.getByRole('menuitemradio', {
    name: /Claude Sonnet 5\.5/,
  });
  await expect(sonnetAfterOpus).toContainText('高');
  await sonnetAfterOpus.hover();
  await expect(
    page
      .getByTestId('thinking-effort-flyout')
      .getByRole('menuitemradio', { name: '高', exact: true }),
  ).toHaveAttribute('aria-checked', 'true');

  // 悬浮不可用模型 Claude Fable 5.1，核验右侧浮层备选切换按钮不溢出
  const unavailableRow = verifyIndependentMenu.getByRole('menuitemradio', {
    name: /Claude Fable 5\.1.*不可用/,
  });
  await expect(unavailableRow).toBeVisible();
  await unavailableRow.hover();
  const fallbackBtn = page
    .getByTestId('thinking-effort-flyout')
    .getByRole('button', { name: /切换至 Claude Sonnet 5\.5/ });
  await expect(fallbackBtn).toBeVisible();
  const fallbackOverflow = await fallbackBtn.evaluate(
    (el) => el.scrollHeight - el.clientHeight,
  );
  expect(fallbackOverflow).toBeLessThanOrEqual(2);
  await page.keyboard.press('Escape');

  await ctxBtn.click();
  await expect(page.getByText('系统提示词')).toBeVisible();
  await expect(page.getByText('系统工具')).toBeVisible();
  await expect(page.getByRole('button', { name: '压缩历史' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: '压缩历史' })).toHaveCount(0);

  // 6. 问题 4：粘贴含 @bot / @file / /skill: / /cmd 与邮箱/金额/色值反例的纯文本回 Composer，验证自动解析为无符号原子块且可单键整删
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
      `[data-token-kind="bot_mention"][data-token-id="${SEED_BOT_IDS.devLead}"]`,
    ),
  ).toHaveText('Dev Lead');
  await expect(
    composer.locator(
      '[data-token-kind="file_mention"][data-token-id="src/foo/bar.ts"]',
    ),
  ).toHaveText('bar.ts');
  await expect(
    composer.locator(
      '[data-token-kind="skill_ref"][data-token-id="skill:review"]',
    ),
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

  // 7. 切换至英文 + 清空编辑器：验证 1024×720 三栏下多行英文占位符完整展示且零裁切，Orca 英文权限项准确
  await clearComposer(page, composer);
  await page.getByTestId('rail-account').click();
  await page.getByRole('radio', { name: 'EN', exact: true }).click();
  await page.keyboard.press('Escape');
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

  expect(consoleErrors).toEqual([]);
});

test('running Stop ↔ Steer morphing and ⌘Enter Queue inversion with single StrictMode promote', async ({
  page,
}) => {
  const consoleErrors: string[] = [];
  let messagePostCount = 0;
  let promotePostCount = 0;
  page.on('console', (msg) => {
    if (msg.type() === 'error') consoleErrors.push(msg.text());
  });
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
  shell = await startFakeShell({
    FAKE_BACKEND_STEP_MS: '8000',
    FAKE_BACKEND_CHAR_MS: '300',
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  const composer = await connectAndOpenSession(page);

  // 发送一条消息触发流式运行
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

  // 再次入队并使用 ⇧⌘Enter 立即发射队首：StrictMode 下仅触发一次 promote POST 且零 console.error
  await page.keyboard.press('ControlOrMeta+Enter');
  await expect(page.getByTestId('composer-queue-bar')).toBeVisible();
  await page.keyboard.press('ControlOrMeta+Shift+Enter');
  await expect(page.getByTestId('composer-queue-bar')).toHaveCount(0);
  await expect.poll(() => promotePostCount).toBe(1);
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByText('顺便补充边界单测', { exact: true }),
  ).toHaveCount(1);
  expect(promotePostCount).toBe(1);
  expect(consoleErrors).toEqual([]);
});

test('32-model ModelPickerPopover scrolls internally and dynamically aligns & clamps thinking-effort flyout across top, middle, and bottom rows', async ({
  page,
}) => {
  const consoleErrors: string[] = [];
  page.on('console', (msg) => {
    if (msg.type() === 'error') consoleErrors.push(msg.text());
  });
  shell = await startFakeShell();

  // Intercept /v1/harnesses to provide 32 Claude Code models matching real-world long catalog
  await page.route('**/v1/harnesses*', async (route) => {
    const response = await route.fetch();
    const json = (await response.json()) as {
      items?: Array<{
        harness_id: string;
        models: Array<Record<string, unknown>>;
      }>;
    };
    const claudeHarness = json.items?.find(
      (item) => item.harness_id === 'claude',
    );
    if (claudeHarness) {
      const generatedModels = Array.from({ length: 32 }, (_, idx) => ({
        model_id: `claude-long-model-${String(idx + 1).padStart(2, '0')} (pool-${idx % 4})`,
        display_name: `claude-long-model-${String(idx + 1).padStart(2, '0')} (pool-${idx % 4})`,
        effort_levels: ['low', 'medium', 'high'],
        fast: true,
        ultracode: false,
        available: true,
        context_window: 1_000_000,
        supports_vision: true,
        provider_commands: [],
      }));
      claudeHarness.models = generatedModels;
    }
    await route.fulfill({ response, json });
  });

  await page.setViewportSize({ width: 1280, height: 820 });
  await connectAndOpenSession(page);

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
    name: /claude-long-model-02/,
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
    name: /claude-long-model-05/,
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
    name: /claude-long-model-32/,
  });
  await bottomRow.scrollIntoViewIfNeeded();
  await bottomRow.hover();
  const bottomRowBox = await bottomRow.boundingBox();
  const bottomFlyoutBox = await flyout.boundingBox();
  expect(bottomRowBox).not.toBeNull();
  expect(bottomFlyoutBox).not.toBeNull();
  // Bottom row is vertically covered by the clamped flyout (easy horizontal entry)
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
    'claude-long-model-32',
  );
  await expect(page.getByTestId('model-picker-trigger')).toContainText('高');

  expect(consoleErrors).toEqual([]);
});
