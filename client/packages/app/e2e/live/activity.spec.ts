import { expect, test, type Page } from '@playwright/test';

import { LIVE_SHELL_URL, startLiveShell, type LiveShell } from './live-shell';

const SHOTS = 'e2e/.artifacts/live';

let shell: LiveShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

interface TimerList {
  items: {
    id: number;
    kind: string;
    status: string;
    session_id: string;
    next_fire_at: string | null;
  }[];
}

interface Items {
  items: { status?: string }[];
}

async function send(page: Page, text: string) {
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill(text);
  await box.press('Enter');
}

function requireFirst<T>(items: T[], label: string): T {
  const first = items[0];
  if (!first) throw new Error(`expected ${label}`);
  return first;
}

test('a one-minute reminder: timer, pause and resume, firing, run and proactive message', async ({
  page,
}) => {
  // 禁用免打扰时段，避免夜间（23:00–08:00）运行时主动消息被顺延导致断言“已发出”超时。
  shell = await startLiveShell(['[quiet_hours]', 'enabled = false']);
  const nav = page.getByRole('navigation', { name: '会话' });
  const log = page.getByRole('log', { name: '对话' });

  await page.goto('/');
  await page.getByLabel('地址').fill(LIVE_SHELL_URL);
  await page.getByLabel('token').fill(shell.token);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(nav).toBeVisible();

  // 对 Ello 说一句：一分钟后提醒我喝水。模型不知道现在几点，所以把绝对时间也写进去。
  // 工具要求提醒的时间晚于调用时刻至少 60 秒，模型自己还要思考一会儿，所以留出两分钟。
  const at = new Date(Date.now() + 120_000).toISOString().slice(0, 19);
  await send(
    page,
    `两分钟后提醒我喝水。请调用 timer 工具，参数 action 填 once（一次性提醒，不是 action=recurring，也不要用 cron），at 填 ${at}Z，prompt 写“提醒我喝水”；到点时直接给我发一条消息提醒我。`,
  );
  await expect(page).toHaveURL(/#\/s\//);
  await expect(log.getByRole('button', { name: '复制回答' })).toBeVisible();
  // 先看服务里的定时器：模型设成了什么（种类、状态、下次触发）在失败信息里一目了然。
  const live = shell;
  const timers = async () =>
    (await live.get<TimerList>('/timers')).items
      .map((timer) => `${timer.kind}:${timer.status}:${timer.next_fire_at}`)
      .join(' | ');
  await expect
    .poll(timers, {
      message: '服务里没有一次性的单次提醒（模型可能把它设成了日程或别的）',
      timeout: 60_000,
    })
    .toContain('followup:active');

  // 定时器页出现这条单次提醒。
  await nav.getByRole('link', { name: /活动/ }).click();
  await page.getByRole('link', { name: '定时器' }).click();
  await expect(page.getByRole('link', { name: '定时器' })).toHaveAttribute(
    'aria-current',
    'page',
  );
  const followups = page.getByRole('region', { name: '单次提醒' });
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
  const timer = requireFirst(items, '1 active followup timer');
  shell.fireTimerNow(timer.id);
  const sessionId = timer.session_id;

  // 分三步等，哪一步超时就报哪一步：定时器已触发、运行结束、主动消息出现。
  await expect
    .poll(timers, { message: '定时器没有触发', timeout: 30_000 })
    .not.toContain('followup:active');
  await expect
    .poll(
      async () => {
        const runs = (await live.get<Items>(`/runs?session=${sessionId}`))
          .items;
        return `${runs.length} 次运行，${runs.filter((run) => run.status === 'running').length} 个在跑`;
      },
      { message: '触发后的运行没有结束', timeout: 120_000 },
    )
    .toMatch(/^([2-9]|\d{2,}) 次运行，0 个在跑$/);
  await expect
    .poll(
      async () =>
        (await live.get<Items>('/outbox?kind=proactive')).items.length,
      { message: '运行结束了但没有主动消息', timeout: 30_000 },
    )
    .toBeGreaterThan(0);

  // 任务出现在“活动”里：由单次提醒触发。
  await page.getByRole('link', { name: '任务' }).click();
  await expect(page.getByText('单次提醒到期').first()).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/22-run.png` });
  await expect(page.getByRole('region', { name: '进行中的任务' })).toBeHidden();

  // 单次提醒触发后完成，折进“已完成和已取消”。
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
