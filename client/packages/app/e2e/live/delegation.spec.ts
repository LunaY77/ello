import { rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import { expect, test, type Page } from '@playwright/test';

import {
  claudeUnavailableReason,
  LIVE_SHELL_URL,
  startLiveShell,
  type LiveShell,
} from './live-shell';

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
  const id = match?.[1];
  if (!id) throw new Error(`不在会话页：${page.url()}`);
  return decodeURIComponent(id);
}

function requireValue<T>(value: T | undefined, label: string): T {
  if (value === undefined) throw new Error(`missing ${label}`);
  return value;
}

const card = (page: Page, agent: string) =>
  page
    .getByRole('log', { name: '对话' })
    .getByRole('link', {
      name: new RegExp(`^分派给 ${agent}：.*，打开看过程$`),
    })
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
    '请用 delegate 工具让 coder 在工作区里新建 note.txt，写一行 hello，然后告诉我文件的内容。分派后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），等回执到了再回答我。',
  );
  await expect(page).toHaveURL(/#\/s\//);
  const parent = sessionIdOf(page);
  const delegation = card(page, 'coder');
  await expect(delegation).toBeVisible();
  // 侧栏：子会话挂在父会话下面。
  const child = nav.getByRole('list', { name: '分派的任务' }).getByRole('link');
  await expect(child.first()).toHaveAccessibleName(/^coder：/);
  await page.screenshot({ path: `${SHOTS}/30-delegated.png` });

  // 回执和 Ello 的回答。
  const receipt = log.getByRole('region', { name: 'coder 已完成' });
  await expect(receipt).toBeVisible({ timeout: 180_000 });
  await expect(delegation.getByText('完成', { exact: true })).toBeVisible();
  await expect(
    log.getByRole('button', { name: '复制回答' }).last(),
  ).toBeVisible({ timeout: 120_000 });
  await expect(
    page.getByText('任务执行中 · 新消息将并入当前任务'),
  ).toBeHidden();
  await expect(log.getByText(/hello/).last()).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/31-receipt.png` });

  // 进子会话看过程：任务、工具调用、没有输入框。
  await delegation.click();
  await expect(page).not.toHaveURL(new RegExp(`#/s/${parent}$`));
  const crumbs = page.getByRole('navigation', { name: '位置' });
  await expect(crumbs.getByRole('link')).toBeVisible();
  await expect(
    log.getByRole('region', { name: 'Ello 分派的任务' }).first(),
  ).toBeVisible();
  await expect(
    log.getByRole('button', { name: /^(write|bash|edit)/ }).first(),
  ).toBeVisible();
  await expect(page.getByRole('textbox', { name: '消息' })).toHaveCount(0);
  await expect(
    page.getByText('这是 Ello 分派出去的任务，要调整请对 Ello 说。'),
  ).toBeVisible();
  await expect(
    page.locator('header').getByText('完成', { exact: true }),
  ).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/32-child.png` });

  // 面包屑回到父会话。
  await crumbs.getByRole('link').click();
  await expect(page).toHaveURL(new RegExp(`#/s/${parent}$`));
  await expect(log.getByRole('region', { name: 'coder 已完成' })).toBeVisible();
});

test('a slow coder task is cancelled from the child view', async ({ page }) => {
  shell = await startLiveShell();
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, shell);

  await send(
    page,
    '请用 delegate 工具让 coder 用 bash 执行 `sleep 60`，结束后回复“睡醒了”。分派后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），等回执到了再回答我。',
  );
  await expect(page).toHaveURL(/#\/s\//);
  const parent = sessionIdOf(page);
  const delegation = card(page, 'coder');
  await expect(delegation).toBeVisible();
  await delegation.click();
  await expect(page).not.toHaveURL(new RegExp(`#/s/${parent}$`));
  // 等 coder 真的开始 sleep，再停止。
  // 执行中的工具行还不是按钮（没有结果可展开）：认命令文字。
  await expect(log.getByText('sleep 60', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: /^停止/ }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await page.screenshot({
    path: `${SHOTS}/33-cancel-confirm.png`,
    animations: 'disabled',
  });
  await dialog.getByRole('button', { name: '停止' }).click();
  await expect(dialog).toBeHidden();
  await expect(
    page.locator('header').getByText('已取消', { exact: true }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: /^停止/ })).toHaveCount(0);
  await page.screenshot({ path: `${SHOTS}/34-cancelled.png` });

  // 父会话：卡片变成已取消，有取消的回执。
  await page
    .getByRole('navigation', { name: '位置' })
    .getByRole('link')
    .click();
  await expect(page).toHaveURL(new RegExp(`#/s/${parent}$`));
  await expect(log.getByRole('region', { name: 'coder 已停止' })).toBeVisible();
  await expect(delegation.getByText('已取消', { exact: true })).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/35-cancel-receipt.png` });
});

test('a queued task withdrawn by Ello shows as cancelled, not waiting', async ({
  page,
}) => {
  // 同时只能做一件：第二件分派时排队。
  shell = await startLiveShell(['[delegation]', 'max_parallel = 1']);
  const nav = page.getByRole('navigation', { name: '会话' });
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, shell);

  await send(
    page,
    '请按顺序做三步：1. 用 delegate 工具让 coder 用 bash 执行 `sleep 60`；2. 再用 delegate 工具让 coder 用 bash 执行 `echo second`；3. 用 delegate 工具的 cancel 撤销第 2 步分派的那个子会话（action 是 cancel，session_id 用第 2 步结果里的 child_session_id）。分派后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），做完这三步就回复“好了”，不用等回执。',
  );
  await expect(page).toHaveURL(/#\/s\//);
  const parent = sessionIdOf(page);
  // 服务的回执：第二件已取消。
  await expect(log.getByRole('region', { name: 'coder 已停止' })).toBeVisible({
    timeout: 150_000,
  });
  const children = await shell.get<{
    items: {
      id: string;
      title: string | null;
      running_run_id: string | null;
      last_run_status: string | null;
    }[];
  }>(`/sessions?parent=${parent}`);
  const queued = children.items.find((child) =>
    child.title?.includes('echo second'),
  );
  expect(queued, JSON.stringify(children.items)).toBeTruthy();
  // 排队中被撤销的子会话直接返回 last_run_status: 'cancelled'。
  expect(queued).toMatchObject({
    running_run_id: null,
    last_run_status: 'cancelled',
  });

  const withdrawn = log.getByRole('link', {
    name: /^分派给 coder：.*echo second.*，打开看过程$/,
  });
  await expect(withdrawn).toContainText('已取消');
  await expect(withdrawn).not.toContainText('等待开始');
  await expect(log.getByText('Ello 撤销了还在排队的任务')).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/37-queued-withdrawn.png` });

  // 刷新以后打开这个子会话：子会话页和侧栏（当前页在组里时自动展开）都是已取消。
  await page.reload();
  await expect(nav).toBeVisible({ timeout: 30_000 });
  const queuedChild = requireValue(queued, 'queued child session');
  await page.goto(`/#/s/${queuedChild.id}`);
  await expect(
    page.locator('header').getByText('已取消', { exact: true }),
  ).toBeVisible({ timeout: 30_000 });
  await expect(
    nav.getByRole('link', { name: /echo second.*，已取消$/ }),
  ).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/38-queued-withdrawn-child.png` });
  await expect(page.getByText('等待开始')).toHaveCount(0);
  await expect(page.getByRole('button', { name: /^停止/ })).toHaveCount(0);
});

test('a delegation held for approval: ask in the conversation, allow, a normal card, open the child', async ({
  page,
}) => {
  // 配了 ask_tools = ["delegate"]：服务不执行这次分派，存一条审批请求。
  shell = await startLiveShell([], ['delegate']);
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, shell);

  await send(
    page,
    '请用 delegate 工具让 coder 在工作区里新建 held.txt，写一行 ok。分派后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），也不要重试，回复“等批准”就行。',
  );
  await expect(page).toHaveURL(/#\/s\//);
  const parent = sessionIdOf(page);
  const ask = log.getByRole('region', { name: /^等你批准 #\d+$/ });
  await expect(ask).toBeVisible({ timeout: 120_000 });
  await expect(ask.getByText('分派任务给 coder')).toBeVisible();
  await expect(ask.getByText(/held\.txt/)).toBeVisible();
  await expect(log.getByText(/分派失败/)).toHaveCount(0);
  // 被拦下时还没有子会话。
  const before = await shell.get<{ items: unknown[] }>(
    `/sessions?parent=${parent}`,
  );
  expect(before.items).toHaveLength(0);
  await page.screenshot({ path: `${SHOTS}/39-delegation-held.png` });

  await ask.getByRole('button', { name: /^允许 #\d+$/ }).click();
  const delegation = card(page, 'coder');
  await expect(delegation).toBeVisible({ timeout: 60_000 });
  await expect(log.getByRole('region', { name: 'coder 已完成' })).toBeVisible({
    timeout: 180_000,
  });
  await expect(delegation.getByText('完成', { exact: true })).toBeVisible();
  await expect(log.getByText(/分派失败/)).toHaveCount(0);
  await page.screenshot({ path: `${SHOTS}/40-delegation-held-allowed.png` });

  // 刷新以后仍是正常的分派，能进子会话。
  await page.reload();
  await expect(delegation).toBeVisible({ timeout: 30_000 });
  await expect(delegation.getByText('完成', { exact: true })).toBeVisible();
  await delegation.click();
  await expect(page).not.toHaveURL(new RegExp(`#/s/${parent}$`));
  await expect(
    log.getByRole('region', { name: 'Ello 分派的任务' }).first(),
  ).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/41-delegation-held-child.png` });
});

test('claude-coder reads a file: the raw records rendered', async ({
  page,
}) => {
  test.setTimeout(480_000);
  shell = await startLiveShell();
  // 服务的 HOME 是临时目录，claude 在那里没有登录就读不了文件：跳过并写明原因，不当作失败。
  // Claude Code 记录的渲染由模拟服务的样例（冒烟测试）覆盖。
  const unavailable = claudeUnavailableReason(shell.userHome);
  console.log(`claude-coder 用例：${unavailable ?? '服务这边的 claude 可用'}`);
  // eslint-disable-next-line playwright/no-skipped-test -- 只在服务这边的 claude 没登录时跳过，原因已打印
  test.skip(unavailable !== null, `跳过：${unavailable ?? ''}`);
  const secret = `橙子-${Math.floor(Math.random() * 9000) + 1000}`;
  writeFileSync(
    join(shell.home, 'workspace', 'source.txt'),
    `内容是 ${secret}\n`,
  );
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, shell);

  await send(
    page,
    '请用 delegate 工具让 claude-coder 读取当前目录下的 source.txt，原样告诉我它的内容，不要修改任何文件。分派后你自己不要调用任何其他工具（不要执行命令、不要查找或读取任何文件），等回执到了再回答我。',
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
    log.getByRole('region', { name: 'claude-coder 已完成' }),
  ).toBeVisible({ timeout: 120_000 });
  await page.screenshot({ path: `${SHOTS}/37-claude-code-receipt.png` });
});
