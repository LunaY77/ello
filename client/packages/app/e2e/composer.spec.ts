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
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1024, height: 720 });
  const composer = await connectAndOpenSession(page);

  // 1. 插入 /plan 原子块并验证单次 Backspace 整块原子删除
  await composer.click();
  await page.keyboard.type('/plan');
  await expect(page.getByRole('listbox', { name: '指令' })).toBeVisible();
  await page.keyboard.press('Enter');
  const planToken = composer.locator(
    '[data-token-kind="slash_command"][data-token-id="/plan"]',
  );
  await expect(planToken).toBeVisible();
  await page.keyboard.press('Backspace');
  await expect(planToken).toHaveCount(0);

  // 2. `$` 独立触发 Skills：列表正上方浮出完整说明卡 + 键盘上下切换 + 选中为原子块 + 单次 Backspace 整删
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
  await page.keyboard.press('Backspace');
  await expect(skillToken).toHaveCount(0);

  // 3. 多 @bot 内联保序混排（无顶部悬浮 Bot 栏）
  await page.keyboard.type('Ask @dev');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(
    composer.locator(
      '[data-token-kind="bot_mention"][data-token-id="dev-lead"]',
    ),
  ).toBeVisible();

  await page.keyboard.type(' then @res');
  await expect(page.getByRole('listbox', { name: '选择 Bot' })).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(
    composer.locator(
      '[data-token-kind="bot_mention"][data-token-id="researcher"]',
    ),
  ).toBeVisible();

  // 4. 紧凑四级权限分段条在 1024×720 下完整可见且无裁切，切到完全放行展示琥珀警示态
  const permGroup = page.getByRole('radiogroup', { name: '权限' });
  await expect(permGroup).toBeVisible();
  const fullRadio = permGroup.getByRole('radio', { name: /完全放行/ });
  await fullRadio.click();
  await expect(fullRadio).toHaveAttribute('aria-checked', 'true');
  await expect(fullRadio).toHaveClass(/ello-composer-caution-active/);

  const box = await permGroup.boundingBox();
  expect(box).not.toBeNull();
  expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(1024);

  // 5. 动态三列模型选择器（Favorites + 不可用模型标注）与 7 行精确整型 Context 弹窗
  await page.getByRole('button', { name: /Claude Opus 5\.5/ }).click();
  await expect(page.getByRole('tab', { name: '收藏' })).toBeVisible();
  await expect(page.getByTestId('cli-upgrade-hint')).toBeVisible();
  await expect(
    page.getByRole('option', { name: /Claude Fable 5\.1.*不可用/ }),
  ).toBeVisible();
  await page.keyboard.press('Escape');

  await page.getByRole('button', { name: /Context / }).click();
  await expect(page.getByText('系统提示词')).toBeVisible();
  await expect(page.getByText('系统工具')).toBeVisible();
  await expect(page.getByRole('button', { name: '压缩历史' })).toBeVisible();
  await page.keyboard.press('Escape');
});

test('running Stop ↔ Steer morphing and ⌘Enter Queue inversion', async ({
  page,
}) => {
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
});
