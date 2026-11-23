import { rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import { expect, test, type Page } from '@playwright/test';

import { LIVE_SHELL_URL, startLiveShell, type LiveShell } from './live-shell';

const SHOTS = 'e2e/.artifacts/live';

let shell: LiveShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

async function connect(page: Page, live: LiveShell) {
  await page.goto('/');
  await page.getByLabel('地址').fill(LIVE_SHELL_URL);
  await page.getByLabel('token').fill(live.token);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: '会话' })).toBeVisible();
}

async function send(page: Page, text: string) {
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill(text);
  await box.press('Enter');
}

/** 当前路由里的会话 ID。 */
function sessionIdOf(page: Page): string {
  const match = /#\/s\/([^/?]+)/.exec(page.url());
  if (!match) throw new Error(`不在会话页：${page.url()}`);
  return decodeURIComponent(match[1]!);
}

const card = (page: Page, agent: string) =>
  page
    .getByRole('log', { name: '对话' })
    .getByRole('link', { name: new RegExp(`^交给 ${agent}：.*，打开看过程$`) })
    .first();

test('coder writes note.txt: card, sidebar child, process, receipt and answer', async ({
  page,
}) => {
  shell = await startLiveShell();
  // 工作区里事先放了一份 note.txt（主路径用）：删掉，让 coder 真的新建。
  rmSync(join(shell.home, 'workspace', 'note.txt'));
  const nav = page.getByRole('navigation', { name: '会话' });
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, shell);

  await send(
    page,
    '请用 delegate 工具让 coder 在工作区里新建 note.txt，写一行 hello，然后告诉我文件的内容。交出去以后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），等回执到了再回答我。',
  );
  await expect(page).toHaveURL(/#\/s\//);
  const parent = sessionIdOf(page);
  const delegation = card(page, 'coder');
  await expect(delegation).toBeVisible();
  // 侧栏：子会话挂在父会话下面。
  const child = nav.getByRole('list', { name: '委派的任务' }).getByRole('link');
  await expect(child.first()).toHaveAccessibleName(/^coder：/);
  await page.screenshot({ path: `${SHOTS}/30-delegated.png` });

  // 回执和 Ello 的回答。
  const receipt = log.getByRole('region', { name: 'coder 做完了' });
  await expect(receipt).toBeVisible({ timeout: 180_000 });
  await expect(delegation.getByText('完成', { exact: true })).toBeVisible();
  await expect(
    log.getByRole('button', { name: '复制回答' }).last(),
  ).toBeVisible({ timeout: 120_000 });
  await expect(page.getByText('正在运行 · 新消息会并入')).toBeHidden();
  await expect(log.getByText(/hello/).last()).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/31-receipt.png` });

  // 进子会话看过程：任务、工具调用、没有输入框。
  await delegation.click();
  await expect(page).not.toHaveURL(new RegExp(`#/s/${parent}$`));
  const crumbs = page.getByRole('navigation', { name: '位置' });
  await expect(crumbs.getByRole('link')).toBeVisible();
  await expect(
    log.getByRole('region', { name: 'Ello 交代的任务' }).first(),
  ).toBeVisible();
  await expect(
    log.getByRole('button', { name: /^(write|bash|edit)/ }).first(),
  ).toBeVisible();
  await expect(page.getByRole('textbox', { name: '消息' })).toHaveCount(0);
  await expect(
    page.getByText('这是 Ello 委派出去的任务，要调整请对 Ello 说。'),
  ).toBeVisible();
  await expect(
    page.locator('header').getByText('完成', { exact: true }),
  ).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/32-child.png` });

  // 面包屑回到父会话。
  await crumbs.getByRole('link').click();
  await expect(page).toHaveURL(new RegExp(`#/s/${parent}$`));
  await expect(log.getByRole('region', { name: 'coder 做完了' })).toBeVisible();
});

test('a slow coder task is cancelled from the child view', async ({ page }) => {
  shell = await startLiveShell();
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, shell);

  await send(
    page,
    '请用 delegate 工具让 coder 用 bash 执行 `sleep 60`，结束后回复“睡醒了”。交出去以后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），等回执到了再回答我。',
  );
  await expect(page).toHaveURL(/#\/s\//);
  const parent = sessionIdOf(page);
  const delegation = card(page, 'coder');
  await expect(delegation).toBeVisible();
  await delegation.click();
  await expect(page).not.toHaveURL(new RegExp(`#/s/${parent}$`));
  // 等 coder 真的开始 sleep，再叫停。
  // 运行中的工具行还不是按钮（没有结果可展开）：认命令文字。
  await expect(log.getByText('sleep 60', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: /^叫停/ }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await page.screenshot({
    path: `${SHOTS}/33-cancel-confirm.png`,
    animations: 'disabled',
  });
  await dialog.getByRole('button', { name: '叫停' }).click();
  await expect(dialog).toBeHidden();
  await expect(
    page.locator('header').getByText('已取消', { exact: true }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: /^叫停/ })).toHaveCount(0);
  await page.screenshot({ path: `${SHOTS}/34-cancelled.png` });

  // 父会话：卡片变成已取消，有取消的回执。
  await page
    .getByRole('navigation', { name: '位置' })
    .getByRole('link')
    .click();
  await expect(page).toHaveURL(new RegExp(`#/s/${parent}$`));
  await expect(
    log.getByRole('region', { name: 'coder 被叫停了' }),
  ).toBeVisible();
  await expect(delegation.getByText('已取消', { exact: true })).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/35-cancel-receipt.png` });
});

test('claude-coder reads a file: the raw records rendered', async ({
  page,
}) => {
  test.setTimeout(480_000);
  shell = await startLiveShell();
  const secret = `橙子-${Math.floor(Math.random() * 9000) + 1000}`;
  writeFileSync(
    join(shell.home, 'workspace', 'source.txt'),
    `内容是 ${secret}\n`,
  );
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, shell);

  await send(
    page,
    '请用 delegate 工具让 claude-coder 读取当前目录下的 source.txt，原样告诉我它的内容，不要修改任何文件。交出去以后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），等回执到了再回答我。',
  );
  await expect(page).toHaveURL(/#\/s\//);
  const delegation = card(page, 'claude-coder');
  await expect(delegation).toBeVisible();
  await delegation.click();

  const raw = page.getByRole('log', { name: 'Claude Code 的过程' });
  await expect(raw).toBeVisible();
  await expect(page.getByText('Claude Code', { exact: true })).toBeVisible();
  // Claude Code 自己挑工具读文件（Read 或 Bash）。
  const read = raw.getByRole('button', { name: /^(Read|Bash)/ }).first();
  await expect(read).toBeVisible({ timeout: 240_000 });
  await expect(raw.getByRole('region', { name: '最终结果' })).toBeVisible({
    timeout: 240_000,
  });
  await read.click();
  // 第一条命令不一定是读内容（可能先 ls）：只看结果能展开；暗号在它的回答里。
  await expect(raw.getByRole('group', { name: '结果' }).first()).toBeVisible();
  await expect(raw.getByText(secret).first()).toBeVisible();
  await page.screenshot({
    path: `${SHOTS}/36-claude-code.png`,
    fullPage: true,
  });

  await page
    .getByRole('navigation', { name: '位置' })
    .getByRole('link')
    .click();
  await expect(
    log.getByRole('region', { name: 'claude-coder 做完了' }),
  ).toBeVisible({ timeout: 120_000 });
  await page.screenshot({ path: `${SHOTS}/37-claude-code-receipt.png` });
});
