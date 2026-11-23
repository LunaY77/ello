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

/** 从连接页手工填地址和 token（Web 版只有这一种方式）。 */
async function connect(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: '会话' })).toBeVisible();
}

test('connect, open a session, send and watch the run', async ({ page }) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await expect(nav.getByText('整理本周的待办')).toBeVisible();
  await expect(nav.getByText('每日简报')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/01-list.png' });

  await nav.getByText('整理本周的待办').click();
  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByText(/已经写回/)).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/02-session.png' });

  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('再看看 reports 里有什么');
  await box.press('Enter');
  // 待发 -> 交付给运行 -> 工具调用 -> 回答。
  await expect(log.getByText('再看看 reports 里有什么')).toBeVisible();
  await expect(log.getByRole('button', { name: /^bash/ })).toBeVisible();
  await expect(box).toBeEnabled();
  await page.screenshot({ path: 'e2e/.artifacts/03-running.png' });
  await expect(
    log.getByText(/收到：「再看看 reports 里有什么」/),
  ).toBeVisible();
  await expect(page.getByText('正在运行 · 新消息会并入')).toBeHidden();
  // 贴底跟随：新内容到达后仍在底部。
  await expect
    .poll(() =>
      log.evaluate((node) =>
        Math.round(node.scrollHeight - node.clientHeight - node.scrollTop),
      ),
    )
    .toBeLessThanOrEqual(4);
  await page.screenshot({ path: 'e2e/.artifacts/04-done.png' });

  // 事件卡片和失败的运行。
  await nav.getByText('查一下报销进度').click();
  await expect(log.getByRole('alert')).toContainText('C1003');
  await nav.getByText('整理 inbox 里的 PDF').click();
  await expect(
    log.getByRole('region', { name: '委派完成 · worker' }),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/05-event.png' });
});

test('streams the answer word by word and swaps it for the record without flicker', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await nav.getByText('整理本周的待办').click();
  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByText(/已经写回/)).toBeVisible();

  // 每次 DOM 变化时记下：草稿有几份、回答的最后一句出现在几处（草稿加记录）。
  await log.evaluate((node) => {
    const samples: { drafts: number; answers: number }[] = [];
    (window as unknown as { samples: typeof samples }).samples = samples;
    new MutationObserver(() => {
      // 回答的最后一句写完了（草稿或记录里）的段落数。
      const answers = [...node.querySelectorAll('p')].filter((p) =>
        p.textContent?.includes('逐字显示。'),
      ).length;
      samples.push({
        drafts: node.querySelectorAll('[data-draft]').length,
        answers,
      });
    }).observe(node, { childList: true, subtree: true, characterData: true });
  });

  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('逐字看看');
  await box.press('Enter');
  const draft = log.getByRole('group', { name: '正在输出的回答' });
  await expect(draft).toBeVisible();
  await expect(draft.getByRole('button', { name: /思考/ })).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/09-stream-reasoning.png' });
  await expect(draft.locator('pre')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/10-stream-text.png' });
  await expect(log.getByText(/收到：「逐字看看」/)).toBeVisible();
  await expect(draft).toBeHidden();
  await expect(page.getByText('正在运行 · 新消息会并入')).toBeHidden();
  await page.screenshot({ path: 'e2e/.artifacts/11-stream-done.png' });

  const samples = await page.evaluate(
    () =>
      (window as unknown as { samples: { drafts: number; answers: number }[] })
        .samples,
  );
  const first = samples.findIndex((sample) => sample.answers > 0);
  expect(first).toBeGreaterThanOrEqual(0);
  // 最后一句出现之后：从不同时显示两份，也从不消失（没有闪烁）。
  expect(samples.slice(first).every((sample) => sample.answers === 1)).toBe(
    true,
  );
  expect(samples.some((sample) => sample.drafts > 1)).toBe(false);
  // 贴底跟随。
  await expect
    .poll(() =>
      log.evaluate((node) =>
        Math.round(node.scrollHeight - node.clientHeight - node.scrollTop),
      ),
    )
    .toBeLessThanOrEqual(4);
});

test('shows the outage and recovers when the shell comes back', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await nav.getByText('整理本周的待办').click();
  await expect(page.getByRole('log', { name: '对话' })).toBeVisible();

  await shell.stop();
  await expect(page.getByText(/与外壳的连接断开/)).toBeVisible();
  // 内容照常显示。
  await expect(nav.getByText('整理本周的待办')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/06-offline.png' });

  shell = await startFakeShell();
  await page.getByRole('button', { name: '立即重试' }).click();
  await expect(page.getByText(/与外壳的连接断开/)).toBeHidden();
  await expect(nav.getByText('整理本周的待办')).toBeVisible();

  // 重新连上的是新进程：发消息照样能跑完。
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('恢复了吗');
  await box.press('Enter');
  await expect(
    page.getByRole('log', { name: '对话' }).getByText(/收到：「恢复了吗」/),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/07-recovered.png' });

  // 新会话，暗色主题下截一张。
  await page.emulateMedia({ colorScheme: 'dark' });
  await nav.getByRole('button', { name: /新会话/ }).click();
  await page.getByRole('textbox', { name: '消息' }).fill('帮我整理 inbox');
  await page.getByRole('textbox', { name: '消息' }).press('Enter');
  await expect(nav.getByText('帮我整理 inbox')).toBeVisible();
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByText(/收到：「帮我整理 inbox」/),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/08-dark-new.png' });
});

test('typing right after clicking “new session” goes into the new session', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await nav.getByText('整理本周的待办').click();
  await expect(
    page.getByRole('log', { name: '对话' }).getByText(/已经写回/),
  ).toBeVisible();
  // 主线程很忙时：点完立刻输入，不等新会话页出现。
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('Emulation.setCPUThrottlingRate', { rate: 30 });
  await nav.getByRole('button', { name: /新会话/ }).click();
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('帮我整理 inbox');
  await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 });
  await expect(page.getByRole('heading', { name: '新会话' })).toBeVisible();
  await expect(box).toHaveValue('帮我整理 inbox');
  // 旧会话的输入框里没有这句。
  await nav.getByText('整理本周的待办').click();
  await expect(page.getByRole('textbox', { name: '消息' })).toHaveValue('');
});
