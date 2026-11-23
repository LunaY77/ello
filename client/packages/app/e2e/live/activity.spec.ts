import { expect, test, type Page } from '@playwright/test';

import { LIVE_SHELL_URL, startLiveShell, type LiveShell } from './live-shell';

const SHOTS = 'e2e/.artifacts/live';

let shell: LiveShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

interface TimerList {
  items: { id: number; kind: string; status: string; session_id: string }[];
}

async function send(page: Page, text: string) {
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill(text);
  await box.press('Enter');
}

test('a one-minute reminder: timer, pause and resume, firing, run and proactive message', async ({
  page,
}) => {
  shell = await startLiveShell();
  const nav = page.getByRole('navigation', { name: '会话' });
  const log = page.getByRole('log', { name: '对话' });

  await page.goto('/');
  await page.getByLabel('地址').fill(LIVE_SHELL_URL);
  await page.getByLabel('token').fill(shell.token);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(nav).toBeVisible();

  // 对 Ello 说一句：一分钟后提醒我喝水。模型不知道现在几点，所以把绝对时间也写进去。
  const at = new Date(Date.now() + 60_000).toISOString().slice(0, 19);
  await send(
    page,
    `一分钟后提醒我喝水。请用 schedule 工具设一次跟进，时间是 ${at}Z；到点时直接给我发一条消息提醒我。`,
  );
  await expect(page).toHaveURL(/#\/s\//);
  await expect(log.getByRole('button', { name: '复制回答' })).toBeVisible();

  // 定时器页出现这条跟进。
  await nav.getByRole('link', { name: /进行中的事/ }).click();
  await page.getByRole('link', { name: '定时器' }).click();
  await expect(page.getByRole('link', { name: '定时器' })).toHaveAttribute(
    'aria-current',
    'page',
  );
  const followups = page.getByRole('region', { name: '跟进' });
  await expect(followups.getByText(/水/).first()).toBeVisible();
  await expect(followups.getByText(/下次/)).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/20-timer.png` });

  // 暂停，再恢复。
  await followups.getByRole('button', { name: /^暂停/ }).click();
  await expect(followups.getByText('已暂停')).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/21-paused.png` });
  await followups.getByRole('button', { name: /^恢复/ }).click();
  await expect(followups.getByText(/下次/)).toBeVisible();

  // 不等一分钟：把它的触发时间改成现在。
  const { items } = await shell.get<TimerList>(
    '/timers?kind=followup&status=active',
  );
  expect(items).toHaveLength(1);
  shell.fireTimerNow(items[0]!.id);

  // 运行出现在“进行中的事”里：被跟进叫起来的。
  await page.getByRole('link', { name: '运行' }).click();
  await expect(page.getByText('跟进到期').first()).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/22-run.png` });
  await expect(page.getByRole('region', { name: '正在运行' })).toBeHidden();

  // 跟进触发后完成，折进“已完成和已取消”。
  await page.getByRole('link', { name: '定时器' }).click();
  await expect(
    page.getByRole('button', { name: /已完成和已取消/ }),
  ).toBeVisible();

  // 主动消息：列表里有一条，点进去在对话里是 Ello 主动发的卡片。
  await page.getByRole('link', { name: '主动消息' }).click();
  await expect(page.getByRole('link', { name: '主动消息' })).toHaveAttribute(
    'aria-current',
    'page',
  );
  const proactive = page.getByRole('region', { name: 'Ello 主动发给你的' });
  await expect(proactive.getByText(/App · 已发出/).first()).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/23-messages.png` });
  await proactive.getByRole('link').first().click();
  await expect(
    log.getByRole('region', { name: 'Ello 主动发给你' }).first(),
  ).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/24-proactive.png` });
});
