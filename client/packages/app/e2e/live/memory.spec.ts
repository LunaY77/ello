import { expect, test, type Page } from '@playwright/test';

import { LIVE_SHELL_URL, startLiveShell, type LiveShell } from './live-shell';

const SHOTS = 'e2e/.artifacts/live';

let shell: LiveShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

interface Topic {
  name: string;
  description: string;
  type: string;
  body: string;
  revision: string;
}

async function connect(page: Page, live: LiveShell) {
  await page.goto('/');
  await page.getByLabel('地址').fill(LIVE_SHELL_URL);
  await page.getByLabel('token').fill(live.token);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: '会话' })).toBeVisible();
}

const openMemory = (page: Page) =>
  page.getByRole('link', { name: '记忆', exact: true }).first().click();

/** 在 App 之外（相当于 curl）写一条记忆。 */
function putTopic(
  live: LiveShell,
  name: string,
  fields: { description: string; type: string; body: string },
  expected: string | null,
) {
  return live.send<Topic>('PUT', `/memory/${name}`, {
    ...fields,
    expected_revision: expected,
  });
}

test('memory: create, edit, outside edit, conflict, delete', async ({
  page,
}) => {
  shell = await startLiveShell();
  await connect(page, shell);
  await openMemory(page);
  await expect(page.getByText('Ello 还没有记住什么')).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/30-memory-empty.png` });

  // 新建：保留名先被拦下，再用正常的名字创建。
  await page.getByRole('link', { name: '新建记忆' }).click();
  await page.getByLabel('名字').fill('memory');
  await expect(page.getByText(/「memory」是记忆索引的保留名/)).toBeVisible();
  await page.getByLabel('名字').fill('commit-prefix');
  await page.getByRole('radio', { name: /偏好与纠正/ }).click();
  await page.getByLabel('描述').fill('提交信息用中文');
  await page.getByLabel('正文').fill('提交信息用中文，一次提交只做一件事。');
  await page.getByRole('button', { name: '创建' }).click();
  await expect(
    page.getByRole('heading', { name: 'commit-prefix' }),
  ).toBeVisible();
  const created = await shell.get<Topic>('/memory/commit-prefix');
  expect(created.type).toBe('feedback');

  // 回到列表，里面有它。
  await page.getByRole('link', { name: '记忆', exact: true }).last().click();
  const feedback = page.getByRole('region', { name: '偏好与纠正' });
  await expect(feedback.getByText('提交信息用中文')).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/31-memory-list.png` });

  // 编辑并保存。
  await feedback.getByRole('link', { name: /commit-prefix/ }).click();
  await page.getByRole('button', { name: '编辑' }).click();
  await page.getByLabel('正文').fill('提交信息用中文。\n\n不加署名行。');
  await page.getByRole('button', { name: '保存' }).click();
  await expect(page.getByRole('button', { name: '编辑' })).toBeVisible();
  expect((await shell.get<Topic>('/memory/commit-prefix')).body).toContain(
    '不加署名行',
  );

  // App 之外改同一条：App 里不刷新就看到变化。
  const saved = await shell.get<Topic>('/memory/commit-prefix');
  const outside = await putTopic(
    shell,
    'commit-prefix',
    {
      description: saved.description,
      type: saved.type,
      body: '外面改的第一版',
    },
    saved.revision,
  );
  await expect(page.getByText('外面改的第一版')).toBeVisible();

  // 编辑到一半时在外面改它：出现冲突提示，两边的内容都在。
  await page.getByRole('button', { name: '编辑' }).click();
  await page.getByLabel('正文').fill('我正在写的内容');
  await putTopic(
    shell,
    'commit-prefix',
    {
      description: saved.description,
      type: saved.type,
      body: '外面改的第二版',
    },
    outside.revision,
  );
  const conflict = page.getByRole('alert', { name: '这条记忆已被修改' });
  await expect(conflict).toContainText('外面改的第二版');
  await expect(page.getByLabel('正文')).toHaveValue('我正在写的内容');
  await page.screenshot({ path: `${SHOTS}/32-memory-conflict.png` });
  // 服务上还是外面改的那一版，没有被覆盖。
  expect((await shell.get<Topic>('/memory/commit-prefix')).body).toBe(
    '外面改的第二版',
  );
  await conflict.getByRole('button', { name: '覆盖为当前内容' }).click();
  await expect(conflict).toBeHidden();
  await expect(page.getByText('我正在写的内容')).toBeVisible();
  expect((await shell.get<Topic>('/memory/commit-prefix')).body).toBe(
    '我正在写的内容',
  );

  // 有未保存的修改时在地址栏里把哈希改到别处：先确认，留下时草稿还在，地址退回来。
  await page.getByRole('button', { name: '编辑' }).click();
  await page.getByLabel('正文').fill('地址栏测试的草稿');
  await page.evaluate(() => {
    window.location.hash = '#/memory/topics';
  });
  await expect(page.getByText('有修改还没保存')).toBeVisible();
  await page.getByRole('dialog').getByRole('button', { name: '取消' }).click();
  await expect(page.getByRole('dialog')).toBeHidden();
  await expect(page).toHaveURL(/#\/memory\/topic\/commit-prefix$/);
  await expect(page.getByLabel('正文')).toHaveValue('地址栏测试的草稿');
  await page.getByRole('button', { name: '取消' }).click();
  await page
    .getByRole('dialog')
    .getByRole('button', { name: '放弃修改' })
    .click();

  // 删除：要确认，成功后回到列表。
  await page.getByRole('button', { name: /删除/ }).click();
  await page.getByRole('dialog').getByRole('button', { name: '删除' }).click();
  await expect(page.getByText('Ello 还没有记住什么')).toBeVisible();
  const left = await shell.get<{ topics: Topic[] }>('/memory');
  expect(left.topics).toHaveLength(0);
});

test('instructions: ELLO.md changes how Ello answers', async ({ page }) => {
  shell = await startLiveShell();
  await connect(page, shell);
  await openMemory(page);
  await page.getByRole('link', { name: '指令' }).click();
  await page.getByLabel('ELLO.md 的内容').fill('回答的结尾都加一个 ✅');
  const section = page.getByRole('region', { name: 'ELLO.md' });
  await section.getByRole('button', { name: '保存', exact: true }).click();
  await expect(
    section.getByRole('button', { name: '保存', exact: true }),
  ).toBeDisabled();
  const files = await shell.get<{ ello_md: { text: string } }>('/instructions');
  expect(files.ello_md.text).toBe('回答的结尾都加一个 ✅');
  await page.screenshot({ path: `${SHOTS}/33-instructions.png` });

  await page.getByRole('button', { name: /新会话/ }).click();
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('用一句话跟我打个招呼。');
  await box.press('Enter');
  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByText(/✅/).first()).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/34-ello-md-effect.png` });
});

function requireDream<T>(timer: T | undefined): T {
  if (timer === undefined) throw new Error('dream timer not found');
  return timer;
}

function expectedDreamText(goneCount: number): RegExp {
  return goneCount > 0 ? /删了：/ : /这次没有改动记忆|写了：/;
}

test('dream: a triggered run shows up in the records with what it changed', async ({
  page,
}) => {
  test.setTimeout(480_000);
  shell = await startLiveShell();
  const duplicate = {
    description: '读书会每周六上午十点开始',
    type: 'user',
    body: '我的读书会固定在每周六上午十点开始。',
  };
  await putTopic(shell, 'reading-club', duplicate, null);
  await putTopic(shell, 'weekly-reading-club', duplicate, null);
  await connect(page, shell);
  await openMemory(page);
  await page.getByRole('link', { name: '整理记录' }).click();
  await expect(page.getByText(/下次整理/)).toBeVisible();
  await expect(page.getByText(/还没有整理过/)).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/35-dream-before.png` });

  const { items } = await shell.get<{
    items: { id: number; name: string; created_by: string }[];
  }>('/timers');
  const dream = items.find(
    (timer) => timer.created_by === 'system' && timer.name === 'dream',
  );
  expect(dream).toBeDefined();
  const dreamTimer = requireDream(dream);
  shell.fireTimerNow(dreamTimer.id);

  const run = page.getByRole('link', { name: '查看这次会话' });
  await expect(run).toBeVisible();
  // 先等服务里这次整理的任务结束（模型有时要跑几分钟），慢的时候失败信息说明它还在跑；
  // 结束之后 App 必须自己跟上：“正在整理…”消失，改动读出来。
  const dreamId = dreamTimer.id;
  const live = shell;
  await expect
    .poll(
      async () => {
        const sessions = await live.get<{ items: { id: string }[] }>(
          `/sessions?timer=${dreamId}`,
        );
        const id = sessions.items[0]?.id;
        if (!id) return '还没有会话';
        const runs = await live.get<{ items: { status: string }[] }>(
          `/runs?session=${id}`,
        );
        return runs.items.some((item) => item.status === 'running')
          ? '运行中'
          : '已结束';
      },
      {
        message: '整理的运行迟迟没有结束',
        timeout: 360_000,
        intervals: [2000],
      },
    )
    .toBe('已结束');
  await expect(page.getByText('正在整理…')).toBeHidden();
  await expect(page.getByText('正在读取改动…')).toBeHidden();
  await page.screenshot({ path: `${SHOTS}/36-dream-after.png` });

  // 页面上列出的写与删，和服务里记忆的实际变化一致。
  const after = await shell.get<{ topics: Topic[] }>('/memory');
  const names = new Set(after.topics.map((topic) => topic.name));
  const gone = ['reading-club', 'weekly-reading-club'].filter(
    (name) => !names.has(name),
  );
  for (const name of gone)
    await expect(page.getByText(new RegExp(`删了：.*${name}`))).toBeVisible();
  // 没删时这一行写的是“没有改动”或写了哪些。
  const expected = expectedDreamText(gone.length);
  await expect(page.getByRole('listitem').filter({ has: run })).toContainText(
    expected,
  );
});
