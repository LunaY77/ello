import { expect, test, type Page } from '@playwright/test';

import {
  LIVE_SHELL_URL,
  NOTE_FILE,
  NOTE_SECRET,
  startLiveShell,
  type LiveShell,
} from './live-shell';

const SHOTS = 'e2e/.artifacts/live';

let shell: LiveShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

interface RecordsPage {
  records: {
    kind: string;
    data: {
      item?: { type: string; role?: string };
      meta?: {
        run_id?: string;
        event?: { source: string; payload: { text?: string } };
      };
    };
  }[];
}

/** 当前路由里的会话 ID。 */
function sessionIdOf(page: Page): string {
  const match = /#\/s\/([^/?]+)/.exec(page.url());
  const id = match?.[1];
  if (!id) throw new Error(`不在会话页：${page.url()}`);
  return decodeURIComponent(id);
}

/** 每次 DOM 变化时记下草稿有几份；跨路由切换也一直记。 */
async function watchDrafts(page: Page) {
  await page.evaluate(() => {
    const samples: number[] = [];
    (window as unknown as { draftSamples: number[] }).draftSamples = samples;
    new MutationObserver(() => {
      samples.push(document.querySelectorAll('[data-draft]').length);
    }).observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
    });
  });
}

const draftSamples = (page: Page) =>
  page.evaluate(
    () => (window as unknown as { draftSamples: number[] }).draftSamples,
  );

/** 对话里的一条你的消息（全文匹配：模型的思考里可能引用它）。 */
const said = (page: Page, text: string) =>
  page.getByRole('log', { name: '对话' }).getByText(text, { exact: true });

const AUTUMN = '请写三段话介绍秋天，每段三四句。不要使用任何工具。';
const SLEEP = '请用 bash 工具执行 `sleep 8`，命令结束后回复“睡醒了”。';
const EXTRA = '另外，回复的最后请加上一句“第二条已收到”。';
const HELLO = '只回复两个字：你好。';

async function send(page: Page, text: string) {
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill(text);
  await box.press('Enter');
}

/** 任务跑完：状态行消失，没有停在“已送达”的待发消息，也没有草稿。 */
async function settled(page: Page) {
  await expect(
    page.getByText('任务执行中 · 新消息将并入当前任务'),
  ).toBeHidden();
  await expect(page.getByText('已送达，等待处理')).toBeHidden();
  await expect(page.getByText('发送中')).toBeHidden();
  await expect(page.locator('[data-draft]')).toHaveCount(0);
}

test('the main path against the real shell', async ({ page }) => {
  shell = await startLiveShell();
  const nav = page.getByRole('navigation', { name: '会话' });
  const log = page.getByRole('log', { name: '对话' });

  // 连接。
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(LIVE_SHELL_URL);
  await page.getByLabel('Token').fill(shell.token);
  await page.screenshot({ path: `${SHOTS}/01-connect.png` });
  await page.getByRole('button', { name: '连接' }).click();
  await expect(nav).toBeVisible();
  await expect(page.getByText('服务在线')).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/02-connected.png` });

  // 新会话里发第一句：先看到逐字输出的草稿，结束后被记录替换。
  await watchDrafts(page);
  await send(page, AUTUMN);
  await expect(page).toHaveURL(/#\/s\//);
  const first = sessionIdOf(page);
  const draft = log.getByRole('group', { name: '正在输出的回答' });
  await expect(draft).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/03-streaming.png` });
  await settled(page);
  await expect(log.getByRole('button', { name: '复制回答' })).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/04-replaced.png` });
  const samples = await draftSamples(page);
  expect(samples.some((count) => count > 0)).toBe(true);
  expect(samples.some((count) => count > 1)).toBe(false);

  // 一次工具调用：读事先放进工作区的文件。
  await send(
    page,
    `请调用 read 工具读取工作区里的 ${NOTE_FILE}，然后告诉我里面的暗号。`,
  );
  await expect(log.getByRole('button', { name: /^read/ })).toBeVisible();
  await expect(log.getByText(NOTE_SECRET).last()).toBeVisible();
  await settled(page);
  await page.screenshot({ path: `${SHOTS}/05-tool.png` });

  // 刷新页面：历史还在。
  await page.reload();
  await expect(log.getByRole('button', { name: /^read/ })).toBeVisible();
  await expect(log.getByText(NOTE_SECRET).last()).toBeVisible();
  await expect(said(page, AUTUMN)).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/06-reloaded.png` });

  // 运行中再发一条：并入当前运行。
  await send(page, SLEEP);
  await expect(
    page.getByText('任务执行中 · 新消息将并入当前任务'),
  ).toBeVisible();
  await expect(log.getByRole('button', { name: /^bash/ })).toBeVisible();
  await send(page, EXTRA);
  await page.screenshot({ path: `${SHOTS}/07-merging.png` });
  await expect(said(page, EXTRA)).toBeVisible();
  await settled(page);
  await page.screenshot({ path: `${SHOTS}/08-merged.png` });
  const { records } = await shell.get<RecordsPage>(
    `/sessions/${encodeURIComponent(first)}/records?limit=1000`,
  );
  const runOf = (text: string) =>
    records.find((record) => record.data.meta?.event?.payload.text === text)
      ?.data.meta?.run_id;
  expect(runOf(SLEEP)).toBeTruthy();
  expect(runOf(EXTRA)).toBe(runOf(SLEEP));

  // 第二个会话，两个会话之间切换。
  await nav.getByRole('button', { name: /新会话/ }).click();
  await expect(page.getByRole('heading', { name: '新会话' })).toBeVisible();
  await send(page, HELLO);
  await expect(page).not.toHaveURL(new RegExp(`#/s/${first}$`));
  await expect(page).toHaveURL(/#\/s\//);
  const second = sessionIdOf(page);
  // 新会话的运行可能还没开始：等到回答写进记录（带复制按钮）。
  await expect(log.getByRole('button', { name: '复制回答' })).toBeVisible();
  await settled(page);
  await expect(said(page, HELLO)).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/09-second.png` });

  const link = (id: string) => nav.locator(`a[href="#/s/${id}"]`);
  await link(first).click();
  await expect(log.getByText(NOTE_SECRET).last()).toBeVisible();
  await expect(said(page, HELLO)).toBeHidden();
  await page.screenshot({ path: `${SHOTS}/10-switch-first.png` });
  await link(second).click();
  await expect(said(page, HELLO)).toBeVisible();
  await expect(log.getByText(NOTE_SECRET)).toHaveCount(0);
  await page.screenshot({ path: `${SHOTS}/11-switch-second.png` });
});
