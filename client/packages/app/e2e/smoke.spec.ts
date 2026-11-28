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

/** 从连接页手工填地址和 Token（Web 版只有这一种方式）。 */
async function connect(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(SHELL_TOKEN);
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
  await expect(
    page.getByText('任务执行中 · 新消息将并入当前任务'),
  ).toBeHidden();
  // 贴底跟随：新内容到达后仍在底部。
  await expect
    .poll(() =>
      log.evaluate((node) =>
        Math.round(node.scrollHeight - node.clientHeight - node.scrollTop),
      ),
    )
    .toBeLessThanOrEqual(4);
  await page.screenshot({ path: 'e2e/.artifacts/04-done.png' });

  // 事件卡片和失败的任务。
  await nav.getByText('查一下报销进度').click();
  await expect(log.getByRole('alert')).toContainText('C1003');
  await nav.getByText('整理 inbox 里的 PDF').click();
  await expect(
    log.getByRole('region', { name: 'coder 已完成' }).first(),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/05-event.png' });
});

test('streams the answer word by word and swaps it for the record without flicker', async ({
  page,
}) => {
  shell = await startFakeShell({
    FAKE_BACKEND_STEP_MS: '600',
    FAKE_BACKEND_CHAR_MS: '80',
  });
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
        p.textContent.includes('流式显示。'),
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
  await expect(
    page.getByText('任务执行中 · 新消息将并入当前任务'),
  ).toBeHidden();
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
  await expect(page.getByText(/与服务的连接断开/)).toBeVisible();
  // 内容照常显示。
  await expect(nav.getByText('整理本周的待办')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/06-offline.png' });

  shell = await startFakeShell();
  await page.getByRole('button', { name: '立即重试' }).click();
  await expect(page.getByText(/与服务的连接断开/)).toBeHidden();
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

test('activity: runs, timers and proactive messages with delivery status', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });

  // 侧栏：入口带任务个数；状态区提示投递异常与免打扰时段；日程的会话折成一组。
  const entry = nav.getByRole('link', { name: /活动/ });
  // 一个是自己的会话，一个是 Ello 分派出去的任务。
  await expect(entry).toContainText('2');
  await expect(nav.getByText(/免打扰时段，到 \d\d:\d\d/)).toBeVisible();
  await expect(
    nav.getByRole('button', { name: /不确定是否送达/ }),
  ).toBeVisible();
  await expect(nav.getByRole('button', { name: /发送失败/ })).toBeVisible();
  const group = nav.getByRole('group', { name: '每日简报' });
  await expect(group.getByRole('link')).toHaveCount(0);
  await expect(
    nav.getByRole('link', { name: /归档上季度的账单/ }),
  ).toBeVisible();

  // 任务：正在跑的在前，取消前要确认。
  await entry.click();
  const runs = page.getByRole('region', { name: '进行中的任务' });
  await expect(runs.getByText('归档上季度的账单')).toBeVisible();
  await expect(runs.getByText('你的消息')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/10-runs.png' });
  await runs
    .getByRole('button', { name: '取消任务：归档上季度的账单' })
    .click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/11-cancel-confirm.png' });
  await dialog.getByRole('button', { name: '取消本次执行' }).click();
  await expect(dialog).toBeHidden();
  await expect(runs.getByText('归档上季度的账单')).toBeHidden();
  await expect(
    page.getByRole('region', { name: '最近' }).getByText('已取消'),
  ).toBeVisible();

  // 定时器：单次提醒与周期日程分开；暂停再恢复；系统日程不能删；已完成的折起。
  await page.getByRole('link', { name: '定时器' }).click();
  const followups = page.getByRole('region', { name: '单次提醒' });
  const schedules = page.getByRole('region', { name: '周期日程' });
  await expect(followups.getByText(/提醒我给王磊回邮件/)).toBeVisible();
  await expect(schedules.getByText('每天 08:00')).toBeVisible();
  await expect(
    schedules.getByText('周五 17:30').or(schedules.getByText('每周五 17:30')),
  ).toBeVisible();
  await expect(schedules.getByText('系统日程')).toBeVisible();
  await expect(schedules.getByText(/漏掉 2 次/)).toBeVisible();
  await expect(
    schedules.getByRole('button', { name: /删除：整理记忆/ }),
  ).toHaveCount(0);
  await expect(page.getByText('提醒我带伞')).toBeHidden();
  await page.screenshot({ path: 'e2e/.artifacts/12-timers.png' });
  await followups.getByRole('button', { name: /^暂停/ }).click();
  await expect(followups.getByText('已暂停')).toBeVisible();
  await followups.getByRole('button', { name: /^恢复/ }).click();
  await expect(followups.getByText(/下次/)).toBeVisible();
  const dailyTimer = schedules
    .getByRole('listitem')
    .filter({ hasText: '看看今天的日程和待办' });
  await dailyTimer.getByRole('button', { name: '它产生的会话' }).click();
  await expect(
    dailyTimer.getByRole('link', { name: /每日简报/ }),
  ).toBeVisible();
  await page.getByRole('button', { name: /已完成和已取消/ }).click();
  await expect(page.getByText('提醒我带伞')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/13-timers-opened.png' });

  // 主动消息：不确定的投递要先在飞书中确认是否收到，核对后移出。
  await page.getByRole('link', { name: '主动消息' }).click();
  const attention = page.getByRole('region', { name: '待确认' });
  await expect(attention.getByText(/请先在飞书中确认是否收到/)).toBeVisible();
  await expect(attention.getByText(/第 2 段（共 2 段）/)).toBeVisible();
  await expect(attention.getByText('飞书返回 429，重试了 5 次')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/14-messages.png' });
  await attention.getByRole('button', { name: '确认已送达' }).click();
  await expect(attention.getByText(/请先在飞书中确认是否收到/)).toBeHidden();
  await expect(
    nav.getByRole('button', { name: /不确定是否送达/ }),
  ).toBeHidden();
  await expect(page.getByText(/顺延到/)).toBeVisible();

  // 点一条消息回到它的会话，主动消息在对话里是一张卡片。
  await page
    .getByRole('region', { name: 'Ello 主动发给你的' })
    .getByRole('link', { name: '每日简报' })
    .first()
    .click();
  const log = page.getByRole('log', { name: '对话' });
  await expect(
    log.getByRole('region', { name: 'Ello 主动发给你' }).first(),
  ).toBeVisible();
  await expect(log.getByText(/顺延到/)).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/15-session-proactive.png' });

  // 没有横向溢出。
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
});

test('activity: narrow screen', async ({ page }) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 390, height: 780 });
  await page.goto('/');
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await page.getByRole('button', { name: '打开会话列表' }).click();
  await page.getByRole('link', { name: /活动/ }).click();
  await expect(page.getByRole('heading', { name: '活动' })).toBeVisible();
  await page.getByRole('link', { name: '定时器' }).click();
  await expect(page.getByRole('region', { name: '周期日程' })).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/16-narrow-timers.png' });
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
});

test('memory: list, edit with a conflict, instructions, dream records', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  await page.getByRole('link', { name: '记忆', exact: true }).first().click();
  await expect(page.getByRole('region', { name: '偏好与纠正' })).toBeVisible();
  await expect(
    page.getByRole('region', { name: '无法解析的文件' }),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/17-memory-list.png' });

  await page.getByRole('searchbox').fill('迁移');
  await expect(page.getByText('commit-prefix')).toBeHidden();
  await page.getByRole('link', { name: /q4-migration/ }).click();
  await expect(
    page.getByRole('heading', { name: 'q4-migration' }),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/18-memory-topic.png' });

  await page.getByRole('button', { name: '编辑' }).click();
  await page.getByLabel('正文').fill('我自己写的新进展');
  await page.screenshot({ path: 'e2e/.artifacts/19-memory-edit.png' });
  // 编辑到一半时在页面外改它：保存前就出现冲突提示，两边的内容都在。
  await page.evaluate(
    async ({ url, token }) => {
      const headers = {
        Authorization: `Bearer ${token}`,
        'Content-Type': 'application/json',
      };
      const current = (await (
        await fetch(`${url}/v1/memory/q4-migration`, { headers })
      ).json()) as { description: string; type: string; revision: number };
      await fetch(`${url}/v1/memory/q4-migration`, {
        method: 'PUT',
        headers,
        body: JSON.stringify({
          description: current.description,
          type: current.type,
          body: 'Ello 在外面改的进展',
          expected_revision: current.revision,
        }),
      });
    },
    { url: SHELL_URL, token: SHELL_TOKEN },
  );
  const conflict = page.getByRole('alert', { name: '这条记忆已被修改' });
  await expect(conflict).toContainText('Ello 在外面改的进展');
  await expect(page.getByLabel('正文')).toHaveValue('我自己写的新进展');
  await page.screenshot({ path: 'e2e/.artifacts/20-memory-conflict.png' });
  await conflict.getByRole('button', { name: '覆盖为当前内容' }).click();
  await expect(conflict).toBeHidden();
  await expect(page.getByRole('button', { name: '编辑' })).toBeVisible();
  await expect(page.getByText('我自己写的新进展')).toBeVisible();

  await page.getByRole('link', { name: '记忆', exact: true }).first().click();
  await page.getByRole('link', { name: '指令' }).click();
  await expect(page.getByLabel('AGENTS.md 的内容')).toContainText('回答用中文');
  await page.screenshot({ path: 'e2e/.artifacts/21-memory-instructions.png' });

  await page.getByRole('link', { name: '整理记录' }).click();
  await expect(page.getByText(/下次整理/)).toBeVisible();
  await expect(page.getByText('这次没有改动记忆。')).toBeVisible();
  await expect(page.getByRole('link', { name: 'q4-migration' })).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/22-memory-dream.png' });

  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
});

test('memory: leaving with an unsaved draft asks first, by link, back and forward', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  await page.getByRole('link', { name: '记忆' }).click();
  await page.getByRole('link', { name: /commit-prefix/ }).click();
  await page.getByRole('button', { name: '编辑' }).click();
  const body = page.getByLabel('正文');
  await body.press('End');
  await body.pressSequentially('我的草稿');
  const draft = await body.inputValue();
  const stay = async () => {
    await page.getByRole('button', { name: '取消' }).click();
    await expect(page.getByRole('dialog')).toBeHidden();
    await expect(page).toHaveURL(/#\/memory\/topic\/commit-prefix$/);
    await expect(body).toHaveValue(draft);
  };

  // 点“记忆”返回列表：先确认；留下时地址不变，草稿还在。
  await page.getByRole('link', { name: '记忆' }).first().click();
  await expect(page.getByText('有修改还没保存')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/23-memory-leave.png' });
  await stay();

  // 后退：同样先确认。
  await page.goBack();
  await expect(page.getByText('有修改还没保存')).toBeVisible();
  await stay();

  // 确认离开：去到记忆列表，再进入 owner-role，显示它自己的内容，没有草稿。
  await page.getByRole('link', { name: '记忆' }).first().click();
  await page.getByRole('button', { name: '离开，不保存' }).click();
  await expect(page).toHaveURL(/#\/memory\/topics$/);
  await page.getByRole('link', { name: /owner-role/ }).click();
  await expect(page).toHaveURL(/#\/memory\/topic\/owner-role$/);
  await expect(page.getByRole('heading', { name: 'owner-role' })).toBeVisible();
  await expect(page.getByText(draft)).toBeHidden();

  // 前进：在另一条里再编辑一点，后退到上一条的位置再前进，每次都先确认。
  await page.getByRole('button', { name: '编辑' }).click();
  await page.getByLabel('正文').press('End');
  await page.getByLabel('正文').pressSequentially('又一段草稿');
  await page.goBack();
  await expect(page.getByText('有修改还没保存')).toBeVisible();
  await page.getByRole('button', { name: '离开，不保存' }).click();
  await expect(page).toHaveURL(/#\/memory\/topics$/);
  await page.goForward();
  await expect(page.getByRole('heading', { name: 'owner-role' })).toBeVisible();
  await expect(page.getByText('又一段草稿')).toBeHidden();
});

test('memory: going forward with an unsaved draft asks first, and staying keeps the draft', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  await page.goto('/#/memory/topic/commit-prefix');
  await expect(
    page.getByRole('heading', { name: 'commit-prefix' }),
  ).toBeVisible();
  // 历史里有两条：先经路由去记忆列表，再后退回 commit-prefix（都没有草稿，不会问）。
  await page.getByRole('link', { name: '记忆' }).first().click();
  await expect(page).toHaveURL(/#\/memory\/topics$/);
  await page.goBack();
  await expect(
    page.getByRole('heading', { name: 'commit-prefix' }),
  ).toBeVisible();

  await page.getByRole('button', { name: '编辑' }).click();
  const body = page.getByLabel('正文');
  await body.press('End');
  await body.pressSequentially('前进前的草稿');
  const draft = await body.inputValue();

  await page.goForward();
  await expect(page.getByText('有修改还没保存')).toBeVisible();
  await page.getByRole('button', { name: '取消' }).click();
  await expect(page.getByRole('dialog')).toBeHidden();
  await expect(page).toHaveURL(/#\/memory\/topic\/commit-prefix$/);
  await expect(body).toHaveValue(draft);
});

test('approvals: badge, page, answer from the page and from the conversation', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  const entry = nav.getByRole('link', { name: /审批/ });
  // 两条命令与改动，一次被拦下的分派。
  await expect(entry.getByLabel('有 3 条待审批请求')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/20-approvals-badge.png' });

  await entry.click();
  await expect(
    page.getByRole('heading', { name: '审批', exact: true }),
  ).toBeVisible();
  const waiting = page.getByRole('region', { name: '待审批' });
  const push = waiting.getByRole('listitem', { name: '审批 #2' });
  await expect(push.getByText(/git push origin main/)).toBeVisible();
  await expect(waiting.getByText('改动前')).toBeVisible();
  await expect(page.getByText(/config\.toml/)).toBeVisible();
  const history = page.getByRole('region', { name: '已处理' });
  await expect(history.getByText('结果不确定')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/21-approvals-page.png' });

  // 在页面上允许：处理中，随后移到历史，假执行器走完之后是已执行。
  await push.getByRole('button', { name: '允许 #2' }).click();
  await expect(waiting.getByRole('listitem', { name: '审批 #2' })).toBeHidden();
  const moved = history.getByRole('listitem', { name: '审批 #2' });
  await expect(moved.getByText('已执行')).toBeVisible();
  await expect(entry.getByLabel('有 2 条待审批请求')).toBeVisible();
  await moved.getByRole('button', { name: '查看详情' }).click();
  await expect(moved.getByText(/模拟服务没有真的执行/)).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/22-approvals-answered.png' });

  // 对话里的卡片：直接拒绝，回执出现。
  await nav.getByText('发布 0.3 版本').click();
  const log = page.getByRole('log', { name: '对话' });
  const card = log.getByRole('region', { name: '等你批准 #3' });
  await expect(card.getByText('改动后')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/23-approval-card.png' });
  await card.getByRole('button', { name: '拒绝 #3' }).click();
  await expect(log.getByRole('region', { name: '你拒绝了 #3' })).toBeVisible();
  await expect(entry.getByLabel('有 1 条待审批请求')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/24-approval-denied.png' });
});

test('approvals: narrow screen', async ({ page }) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 390, height: 780 });
  await page.goto('/');
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await page.getByRole('button', { name: '打开会话列表' }).click();
  await page.getByRole('link', { name: /审批/ }).click();
  await expect(
    page.getByRole('heading', { name: '审批', exact: true }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: '允许 #2' })).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/25-narrow-approvals.png' });
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
});

test('delegation: cards, receipts, child sessions and cancelling', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  // 有分派的任务在跑的父会话：子会话挂在下面、展开，父会话一行有标记。
  const busy = nav.getByRole('group', {
    name: '检查依赖有没有过期及分派的任务',
  });
  await expect(busy.getByRole('link', { name: /，运行中$/ })).toBeVisible();
  await expect(busy.getByRole('link', { name: /，等待开始$/ })).toBeVisible();
  // 已完成的折着。
  const done = nav.getByRole('group', {
    name: '整理 inbox 里的 PDF及分派的任务',
  });
  await expect(
    done.getByRole('button', { name: '展开分派的任务' }),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/30-sidebar-children.png' });

  // 服务已经给了结局的分派：排着队被撤销的是已取消，不是等待开始。
  const settled = nav.getByRole('group', { name: '对一下发票及分派的任务' });
  await settled.getByRole('button', { name: '展开分派的任务' }).click();
  await expect(
    settled.getByRole('link', { name: /2026-10 里的发票金额，已取消$/ }),
  ).toBeVisible();
  await expect(settled.getByRole('link', { name: /，等待开始$/ })).toHaveCount(
    0,
  );
  await nav.getByRole('link', { name: '对一下发票' }).click();
  const settledLog = page.getByRole('log', { name: '对话' });
  await expect(
    settledLog.getByRole('link', {
      name: /^分派给 coder：统计 workspace\/archive\/2026-10/,
    }),
  ).toContainText('已取消');
  // 追加指令被服务拒绝：卡片上这一轮是失败，带服务的原因；第一轮的完成不受影响。
  const tallyCard = settledLog.getByRole('link', {
    name: /^分派给 coder：统计 workspace\/archive\/2026-11/,
  });
  await expect(tallyCard).toContainText('完成');
  await expect(tallyCard.getByRole('listitem')).toContainText('失败');
  await expect(tallyCard.getByRole('listitem')).toContainText(
    '分派失败：执行目录不存在或不在授权目录内',
  );
  await expect(settledLog.getByText('等待开始')).toHaveCount(0);
  await expect(settledLog.getByText('Ello 撤销了还在排队的任务')).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/37-delegation-settled.png' });
  await settledLog
    .getByRole('link', {
      name: /^分派给 coder：统计 workspace\/archive\/2026-10/,
    })
    .click();
  await expect(
    page.locator('header').getByText('已取消', { exact: true }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: /^停止/ })).toHaveCount(0);

  // 父会话里：分派卡片（追加指令合在同一张里）、回执。
  await nav.getByRole('link', { name: '整理 inbox 里的 PDF' }).click();
  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByRole('link', { name: /^分派给 coder/ })).toHaveCount(1);
  await expect(log.getByRole('region', { name: 'coder 已完成' })).toHaveCount(
    2,
  );
  await log.evaluate((node) => (node.scrollTop = 0));
  await page.screenshot({ path: 'e2e/.artifacts/31-delegation-card.png' });

  // 子会话：面包屑、Agent 与 Harness、没有输入框。
  await log.getByRole('link', { name: /^分派给 coder/ }).click();
  await expect(page.getByRole('navigation', { name: '位置' })).toContainText(
    '整理 inbox 里的 PDF',
  );
  await expect(
    page.getByText('这是 Ello 分派出去的任务，要调整请对 Ello 说。'),
  ).toBeVisible();
  await expect(page.getByRole('textbox', { name: '消息' })).toBeHidden();
  await page.screenshot({ path: 'e2e/.artifacts/32-child-native.png' });

  // Claude Code 的子会话：原始记录渲染成过程。
  await nav.getByRole('link', { name: '看看 source.txt 写了什么' }).click();
  await log.getByRole('link', { name: /^分派给 claude-coder/ }).click();
  const raw = page.getByRole('log', { name: 'Claude Code 的过程' });
  await expect(raw.getByRole('button', { name: /^Read/ })).toBeVisible();
  await raw.getByRole('button', { name: /^Read/ }).click();
  await expect(raw.getByRole('group', { name: '结果' })).toContainText(
    'a3-sample-content',
  );
  await expect(raw.getByRole('button', { name: /其他记录/ })).toBeVisible();
  await raw.evaluate((node) => (node.scrollTop = 0));
  await page.screenshot({ path: 'e2e/.artifacts/33-child-claude-code.png' });

  // 活动：子会话的任务标出 Agent 和父会话，点了进子会话。
  await nav.getByRole('link', { name: /活动/ }).click();
  const running = page.getByRole('region', { name: '进行中的任务' });
  await expect(
    running.getByText(/在「检查依赖有没有过期」里分派/),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/34-runs-child.png' });
  await running.getByRole('link', { name: /列出 client/ }).click();

  // 停止：确认后状态变成已取消，父会话收到回执。
  await page.getByRole('button', { name: /^停止/ }).click();
  await page.screenshot({ path: 'e2e/.artifacts/35-cancel-confirm.png' });
  await page.getByRole('dialog').getByRole('button', { name: '停止' }).click();
  await expect(
    page.locator('header').getByText('已取消', { exact: true }),
  ).toBeVisible();
  await page
    .getByRole('navigation', { name: '位置' })
    .getByRole('link')
    .click();
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByRole('region', { name: 'coder 已停止' }),
  ).toBeVisible();
  await page.screenshot({ path: 'e2e/.artifacts/36-cancel-receipt.png' });
});

test('delegation held for approval: ask in the conversation, allow, then a normal card', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await nav.getByRole('link', { name: '核对报销单' }).click();
  const log = page.getByRole('log', { name: '对话' });
  const ask = log.getByRole('region', { name: /^等你批准 #\d+$/ });
  await expect(ask.getByText('分派任务给 coder')).toBeVisible();
  await expect(ask.getByText(/核对 workspace\/expenses/)).toBeVisible();
  await expect(log.getByText(/分派失败/)).toHaveCount(0);
  await page.screenshot({ path: 'e2e/.artifacts/38-delegation-held.png' });

  await ask.getByRole('button', { name: /^允许 #\d+$/ }).click();
  const card = log.getByRole('link', {
    name: /^分派给 coder：核对 workspace\/expenses.*，打开看过程$/,
  });
  await expect(card).toBeVisible();
  await expect(log.getByText(/分派失败/)).toHaveCount(0);
  await expect(log.getByRole('region', { name: 'coder 已完成' })).toBeVisible();
  await expect(card).toContainText('完成');
  await page.screenshot({
    path: 'e2e/.artifacts/39-delegation-held-allowed.png',
  });

  // 刷新后仍是正常的分派，能进子会话。
  await page.reload();
  await card.click();
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByText(/核对 workspace\/expenses/)
      .first(),
  ).toBeVisible();
  await expect(page).toHaveURL(/#\/s\//);
});
