import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import { expect, test, type Page } from '@playwright/test';

import { LIVE_SHELL_URL, startLiveShell, type LiveShell } from './live-shell';

const SHOTS = 'e2e/.artifacts/live';

let shell: LiveShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

interface ApprovalRow {
  id: number;
  tool: string;
  status: string;
  decided_via: string | null;
  result: string | null;
}

async function send(page: Page, text: string) {
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill(text);
  await box.press('Enter');
}

async function connect(page: Page, live: LiveShell) {
  await page.goto('/');
  await page.getByLabel('地址').fill(LIVE_SHELL_URL);
  await page.getByLabel('token').fill(live.token);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByText('外壳在线')).toBeVisible();
}

/** 等外壳里出现一张待回答的单（模型要自己决定调用工具，所以要等）。 */
async function waitPending(live: LiveShell, tool: string, after: number) {
  let found: ApprovalRow | undefined;
  await expect
    .poll(
      async () => {
        const { items } = await live.get<{ items: ApprovalRow[] }>(
          '/approvals?status=pending',
        );
        found = items.find((item) => item.tool === tool && item.id > after);
        return found?.id ?? 0;
      },
      { timeout: 120_000 },
    )
    .toBeGreaterThan(after);
  if (!found) throw new Error(`approval for ${tool} not found`);
  return found;
}

async function row(live: LiveShell, id: number) {
  const { items } = await live.get<{ items: ApprovalRow[] }>(
    '/approvals?limit=50',
  );
  const item = items.find((entry) => entry.id === id);
  if (!item) throw new Error(`approval ${id} not found`);
  return item;
}

async function newSession(page: Page) {
  await page
    .getByRole('navigation', { name: '会话' })
    .getByRole('button', { name: /新会话/ })
    .click();
  await expect(page.getByRole('heading', { name: '新会话' })).toBeVisible();
}

const nav = (page: Page) =>
  page.getByRole('navigation', { name: '会话' }).first();

test('approvals against the real shell: allow from the card, deny from the page, answered elsewhere, edit', async ({
  page,
  browser,
}) => {
  test.setTimeout(600_000);
  shell = await startLiveShell();
  const live = shell;
  const workspace = join(live.home, 'workspace');
  const log = page.getByRole('log', { name: '对话' });
  await connect(page, live);

  // 1. touch approved.txt：对话里出现“等你批准”的卡片，侧栏有数量；在卡片上允许。
  await send(
    page,
    '请仅用 bash 执行一次 `touch approved.txt`，不要使用其他工具创建文件。',
  );
  const first = await waitPending(live, 'bash', 0);
  const card = log.getByRole('region', { name: `等你批准 #${first.id}` });
  await expect(card).toBeVisible();
  await expect(card.getByText('touch approved.txt')).toBeVisible();
  await expect(page.getByLabel('1 张审批等你回答')).toBeVisible();
  expect(existsSync(join(workspace, 'approved.txt'))).toBe(false);
  await page.screenshot({ path: `${SHOTS}/20-approval-card.png` });
  await card.getByRole('button', { name: `允许 #${first.id}` }).click();
  await expect(
    log.getByRole('region', { name: `你同意了 #${first.id}` }),
  ).toBeVisible();
  expect(existsSync(join(workspace, 'approved.txt'))).toBe(true);
  expect((await row(live, first.id)).status).toBe('executed');
  await expect(page.getByLabel(/张审批等你回答/)).toHaveCount(0);
  // Ello 读到回执后继续回答。
  await expect(
    log.getByRole('button', { name: '复制回答' }).last(),
  ).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/21-approval-allowed-receipt.png` });

  // 2. 在审批页拒绝：文件没有出现，有拒绝的回执。
  await newSession(page);
  await send(
    page,
    '请仅用 bash 执行一次 `touch denied.txt`，不要使用其他工具创建文件。',
  );
  const second = await waitPending(live, 'bash', first.id);
  await nav(page).getByRole('link', { name: /审批/ }).click();
  const item = page.getByRole('listitem', { name: `审批 #${second.id}` });
  await expect(item.getByText('touch denied.txt')).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/22-approvals-page-pending.png` });
  await item.getByRole('button', { name: `拒绝 #${second.id}` }).click();
  await expect(item.getByText('已拒绝')).toBeVisible();
  expect(existsSync(join(workspace, 'denied.txt'))).toBe(false);
  await item.getByRole('link').first().click();
  await expect(
    log.getByRole('region', { name: `你拒绝了 #${second.id}` }),
  ).toBeVisible();
  expect(existsSync(join(workspace, 'denied.txt'))).toBe(false);
  await page.screenshot({ path: `${SHOTS}/23-approval-denied-receipt.png` });

  // 3. 在 App 之外回答（模拟飞书）：App 里的单子跟着变；再点得到“已经回答过”。
  await newSession(page);
  await send(
    page,
    '请仅用 bash 执行一次 `touch elsewhere.txt`，不要使用其他工具创建文件。',
  );
  const third = await waitPending(live, 'bash', second.id);
  await nav(page).getByRole('link', { name: /审批/ }).click();
  const thirdItem = page.getByRole('listitem', { name: `审批 #${third.id}` });
  await expect(thirdItem.getByText('touch elsewhere.txt')).toBeVisible();
  const outside = await live.post(`/approvals/${third.id}`, {
    decision: 'deny',
  });
  expect(outside.status).toBe(200);
  await expect(thirdItem.getByRole('button', { name: /^允许/ })).toHaveCount(0);
  await expect(thirdItem.getByText('已拒绝')).toBeVisible();
  await page.screenshot({
    path: `${SHOTS}/24-approval-answered-elsewhere.png`,
  });

  // 第四张单：另一个页面在请求发出前被外面抢先回答，点击得到 409 的提示。
  const second2 = await browser.newPage({
    viewport: { width: 1280, height: 820 },
  });
  await connect(second2, live);
  await newSession(second2);
  await send(
    second2,
    '请仅用 bash 执行一次 `touch raced.txt`，不要使用其他工具创建文件。',
  );
  const fourth = await waitPending(live, 'bash', third.id);
  await nav(second2).getByRole('link', { name: /审批/ }).click();
  const fourthItem = second2.getByRole('listitem', {
    name: `审批 #${fourth.id}`,
  });
  await expect(fourthItem.getByText('touch raced.txt')).toBeVisible();
  await second2.route(
    new RegExp(`/v1/approvals/${fourth.id}$`),
    async (route) => {
      if (route.request().method() === 'POST')
        await live.post(`/approvals/${fourth.id}`, { decision: 'deny' });
      await route.continue();
    },
  );
  await fourthItem.getByRole('button', { name: `允许 #${fourth.id}` }).click();
  await expect(second2.getByText(/这张审批已经回答过了/)).toBeVisible();
  await expect(fourthItem.getByText('已拒绝')).toBeVisible();
  expect(existsSync(join(workspace, 'raced.txt'))).toBe(false);
  await second2.screenshot({
    path: `${SHOTS}/25-approval-already-answered.png`,
  });
  await second2.close();

  // 5. 先读再改：edit 被询问，审批页显示改动前后；允许后文件真的改了。
  const target = join(workspace, 'greeting.txt');
  writeFileSync(target, '你好，世界\n');
  await newSession(page);
  await send(
    page,
    '先用 read 读取工作区里的 greeting.txt，再用 edit 把其中的“世界”替换为“Ello”。不要用其他工具修改。',
  );
  const edit = await waitPending(live, 'edit', fourth.id);
  expect(readFileSync(target, 'utf8')).toBe('你好，世界\n');
  await nav(page).getByRole('link', { name: /审批/ }).click();
  const editItem = page.getByRole('listitem', { name: `审批 #${edit.id}` });
  await expect(editItem.getByText('改动前')).toBeVisible();
  await expect(editItem.getByText('改动后')).toBeVisible();
  await expect(editItem.getByText(/世界/).first()).toBeVisible();
  await expect(editItem.getByText(/Ello/).first()).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/26-approval-edit-diff.png` });
  await editItem.getByRole('button', { name: `允许 #${edit.id}` }).click();
  await expect
    .poll(() => readFileSync(target, 'utf8'), { timeout: 60_000 })
    .toContain('Ello');
  await expect(editItem.getByText('已执行')).toBeVisible();
  expect((await row(live, edit.id)).status).toBe('executed');
  await page.screenshot({ path: `${SHOTS}/27-approval-edit-done.png` });
});
