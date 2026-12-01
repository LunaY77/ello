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

async function connectAndOpenSession(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await expect(nav).toBeVisible();
  await nav.getByText('AgentCatalog 权限审查').first().click();
  const composer = page.getByRole('textbox', { name: '消息' });
  await expect(composer).toBeVisible();
  return composer;
}

test('inline @bot, $skill (with floating description card), /cmd atomic chips and single-keystroke Backspace delete', async ({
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

  // 2. `$` 独立触发 Skills：列表正上方浮出完整说明卡 + 键盘上下切换 + 选中为无 `$` 符号的原子块 + 单次 Backspace 整删
  await page.keyboard.type('$');
  const skillCard = page.getByTestId('skill-description-card');
  await expect(skillCard).toBeVisible();
  await expect(skillCard).toContainText('$code-review');
  await page.keyboard.press('ArrowDown');
  await expect(skillCard).toContainText('$interface-design');
  await page.keyboard.press('Enter');
  const skillToken = composer.locator(
    '[data-token-kind="skill_ref"][data-token-id="interface-design"]',
  );
  await expect(skillToken).toBeVisible();
  await expect(skillToken).toHaveText('interface-design');
  await page.keyboard.press('Backspace');
  await expect(skillToken).toHaveCount(0);

  // 3. 多 @bot + @file 内联保序混排（芯片均不带 `@` 符号，且无顶部悬浮 Bot 栏）
  await page.keyboard.type('Ask @dev');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.keyboard.press('Enter');
  const devToken = composer.locator(
    '[data-token-kind="bot_mention"][data-token-id="dev-lead"]',
  );
  await expect(devToken).toBeVisible();
  await expect(devToken).toHaveText('dev-lead');

  await page.keyboard.type(' check @__init__');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.keyboard.press('Enter');
  const fileToken = composer.locator('[data-token-kind="file_mention"]');
  await expect(fileToken).toBeVisible();
  await expect(fileToken).toHaveText('__init__.py');

  await page.keyboard.type(' then @res');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.keyboard.press('Enter');
  const resToken = composer.locator(
    '[data-token-kind="bot_mention"][data-token-id="researcher"]',
  );
  await expect(resToken).toBeVisible();
  await expect(resToken).toHaveText('researcher');

  // 4. 紧凑四级权限分段条在 1024×720 下完整可见且无裁切，切到完全放行展示琥珀警示态且不压垮模型按钮
  const permGroup = page.getByRole('radiogroup', { name: '权限' });
  await expect(permGroup).toBeVisible();
  const fullRadio = permGroup.getByRole('radio', { name: /完全放行/ });
  await fullRadio.click();
  await expect(fullRadio).toHaveAttribute('aria-checked', 'true');
  await expect(fullRadio).toHaveClass(/ello-composer-caution-active/);

  const box = await permGroup.boundingBox();
  const modelBoxAfterPerm = await modelBtn.boundingBox();
  const ctxBoxAfterPerm = await ctxBtn.boundingBox();
  expect(box).not.toBeNull();
  expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(1024);
  expect(modelBoxAfterPerm?.width ?? 0).toBeGreaterThanOrEqual(60);
  expect(
    (modelBoxAfterPerm?.x ?? 0) + (modelBoxAfterPerm?.width ?? 0),
  ).toBeLessThanOrEqual((ctxBoxAfterPerm?.x ?? 0) + 1);

  // 5. 动态三列模型选择器（Favorites + 不可用模型标注 + 备选按钮不溢出）与 7 行精确整型 Context 弹窗
  await modelBtn.click();
  await expect(page.getByRole('tab', { name: '收藏' })).toBeVisible();
  await expect(page.getByTestId('cli-upgrade-hint')).toBeVisible();
  const unavailableOption = page.getByRole('option', {
    name: /Claude Fable 5\.1.*不可用/,
  });
  await expect(unavailableOption).toBeVisible();
  await unavailableOption.hover();
  const fallbackBtn = page.getByRole('button', {
    name: /切换至 Claude Sonnet 5\.5/,
  });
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

  // 6. 切换至英文 + 清空编辑器：验证 1024×720 三栏下多行英文占位符完整展示且零裁切
  await composer.click();
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('Backspace');
  await page.getByRole('button', { name: 'EN', exact: true }).click();
  const enPlaceholder = page.getByTestId('composer-placeholder');
  await expect(enPlaceholder).toContainText(
    'Ask anything. @ bots/files, $ skills, / commands',
  );
  const enPlaceholderOverflow = await enPlaceholder.evaluate(
    (el) => el.scrollHeight - el.clientHeight,
  );
  expect(enPlaceholderOverflow).toBeLessThanOrEqual(2);
  const enModelBox = await modelBtn.boundingBox();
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
  });
  shell = await startFakeShell({
    FAKE_BACKEND_STEP_MS: '1500',
    FAKE_BACKEND_CHAR_MS: '120',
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

  // 再次入队并使用 ⇧⌘Enter 立即发射队首：StrictMode 下仅触发一次 POST 且零 console.error
  await page.keyboard.press('ControlOrMeta+Enter');
  await expect(page.getByTestId('composer-queue-bar')).toBeVisible();
  await page.keyboard.press('ControlOrMeta+Shift+Enter');
  await expect(page.getByTestId('composer-queue-bar')).toHaveCount(0);
  await expect.poll(() => messagePostCount).toBe(2);
  await expect(page.getByText('顺便补充边界单测')).toHaveCount(1);
  expect(messagePostCount).toBe(2);
  expect(consoleErrors).toEqual([]);
});
