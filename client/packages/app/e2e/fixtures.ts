import AxeBuilder from '@axe-core/playwright';
import { test as base, expect, type Page } from '@playwright/test';

import { ARTIFACTS, LIVE, liveEnv } from './live-env';

/** 主修饰键：App 在 macOS 上用 ⌘，其他平台用 Ctrl（Playwright 的 ControlOrMeta 与之一致）。 */
export const MOD = 'ControlOrMeta';

export const test = base.extend<{ app: Page; work: string }>({
  // Playwright fixture 的第二个参数叫 use，不是 React hook。
  work: async ({}, provide) => {
    await provide(LIVE ? liveEnv().work : '');
  },
  /** 打开 App：新会话的缺省执行目录预设为 fixture 仓库，等到连接就绪。 */
  app: async ({ page, work }, provide) => {
    // 调用真实模型：只在 make test-live（ELLO_LIVE_TESTS=1）中运行。
    // eslint-disable-next-line playwright/no-skipped-test
    test.skip(!LIVE, 'set ELLO_LIVE_TESTS=1 to run against a real model');
    await page.addInitScript((cwd) => {
      if (!localStorage.getItem('ello.prefs')) {
        localStorage.setItem(
          'ello.prefs',
          JSON.stringify({ version: 1, state: { lastCwd: cwd } }),
        );
      }
    }, work);
    await page.goto('/');
    await expect(
      page.getByRole('navigation', { name: '会话' }).getByText(/已连接/),
    ).toBeVisible();
    await provide(page);
  },
});

export { expect };

export function composer(page: Page) {
  return page.getByRole('textbox', { name: '消息' });
}

/** 运行开始（出现“中断”）后等它结束。 */
export async function waitForRun(page: Page, timeout = 180_000): Promise<void> {
  await expect(page.getByRole('button', { name: '中断' })).toBeVisible({
    timeout: 30_000,
  });
  await expect(
    page.getByRole('button', { name: /^(中断|正在中断)$/ }),
  ).toHaveCount(0, { timeout });
}

export async function send(page: Page, text: string): Promise<void> {
  await composer(page).fill(text);
  await composer(page).press('Enter');
}

export async function shot(page: Page, name: string): Promise<void> {
  await page.screenshot({
    path: `${ARTIFACTS}/screens/${name}.png`,
    fullPage: false,
  });
}

/** 真实浏览器中的 axe，包含 color-contrast。 */
export async function expectAccessible(page: Page): Promise<void> {
  // 浮层进入动画中透明度未到 1，对比度按半透明计算：等有限次的动画结束（呼吸点是无限循环，跳过）。
  await page.evaluate(() =>
    Promise.all(
      document
        .getAnimations()
        .filter(
          (animation) => animation.effect?.getTiming().iterations !== Infinity,
        )
        .map((animation) => animation.finished.catch(() => undefined)),
    ),
  );
  const result = await new AxeBuilder({ page }).analyze();
  expect(
    result.violations.map(
      (violation) =>
        `${violation.id}: ${violation.nodes.map((node) => node.target.join(' ')).join(', ')}`,
    ),
  ).toEqual([]);
}
