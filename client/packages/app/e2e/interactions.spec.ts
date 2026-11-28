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

async function connect(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: '会话' })).toBeVisible();
}

test('long conversation scroll, disconnect banner, and reconnect recovery', async ({
  page,
}) => {
  shell = await startFakeShell();
  await page.setViewportSize({ width: 1280, height: 480 });
  await connect(page);

  const nav = page.getByRole('navigation', { name: '会话' });
  await nav.getByText('整理本周的待办').click();
  const log = page.getByRole('log', { name: '对话' });
  await expect(log.getByText(/已经写回/)).toBeVisible();

  const box = page.getByRole('textbox', { name: '消息' });
  for (const text of ['第一轮补充说明', '第二轮补充说明', '第三轮补充说明']) {
    await box.fill(text);
    await box.press('Enter');
    await expect(log.getByText(new RegExp(`收到：「${text}」`))).toBeVisible();
    await expect(
      page.getByText('任务执行中 · 新消息将并入当前任务'),
    ).toBeHidden();
  }

  await expect
    .poll(() => log.evaluate((node) => node.scrollHeight > node.clientHeight))
    .toBe(true);

  await log.evaluate((node) => {
    node.scrollTop = 0;
  });
  await expect
    .poll(() => log.evaluate((node) => node.scrollTop))
    .toBeLessThanOrEqual(4);

  await shell.stop();
  await expect(page.getByText(/与服务的连接断开/)).toBeVisible();
  await expect(log.getByText(/收到：「第一轮补充说明」/)).toBeVisible();

  shell = await startFakeShell();
  await page.getByRole('button', { name: '立即重试' }).click();
  await expect(page.getByText(/与服务的连接断开/)).toBeHidden();

  // 滚回底部重新贴底后发消息，新回答到达后仍贴底跟随。
  await log.evaluate((node) => {
    node.scrollTop = node.scrollHeight;
  });
  await box.fill('断线重连后继续');
  await box.press('Enter');
  await expect(log.getByText(/收到：「断线重连后继续」/)).toBeVisible();
  await expect(
    page.getByText('任务执行中 · 新消息将并入当前任务'),
  ).toBeHidden();
  await expect
    .poll(() =>
      log.evaluate((node) =>
        Math.round(node.scrollHeight - node.clientHeight - node.scrollTop),
      ),
    )
    .toBeLessThanOrEqual(4);
});

test('memory: create, edit, outside conflict, and overwrite save', async ({
  page,
}) => {
  shell = await startFakeShell();
  await connect(page);

  await page.getByRole('link', { name: '记忆', exact: true }).first().click();
  await page.getByRole('link', { name: '新建记忆' }).click();
  await page.getByLabel('名字').fill('e2e-note');
  await page.getByRole('radio', { name: /偏好与纠正/ }).click();
  await page.getByLabel('描述').fill('端到端创建与冲突保存验证');
  await page.getByLabel('正文').fill('初始正文内容');
  await page.getByRole('button', { name: '创建' }).click();
  await expect(page.getByRole('heading', { name: 'e2e-note' })).toBeVisible();

  await page.getByRole('button', { name: '编辑' }).click();
  await page.getByLabel('正文').fill('本地准备覆盖的内容');

  await page.evaluate(
    async ({ url, token }) => {
      const headers = {
        Authorization: `Bearer ${token}`,
        'Content-Type': 'application/json',
      };
      const current = (await (
        await fetch(`${url}/v1/memory/e2e-note`, { headers })
      ).json()) as { description: string; type: string; revision: number };
      await fetch(`${url}/v1/memory/e2e-note`, {
        method: 'PUT',
        headers,
        body: JSON.stringify({
          description: current.description,
          type: current.type,
          body: '外部写入的冲突版本',
          expected_revision: current.revision,
        }),
      });
    },
    { url: SHELL_URL, token: SHELL_TOKEN },
  );

  const conflict = page.getByRole('alert', { name: '这条记忆已被修改' });
  await expect(conflict).toContainText('外部写入的冲突版本');
  await expect(page.getByLabel('正文')).toHaveValue('本地准备覆盖的内容');

  await conflict.getByRole('button', { name: '覆盖为当前内容' }).click();
  await expect(conflict).toBeHidden();
  await expect(page.getByRole('button', { name: '编辑' })).toBeVisible();
  await expect(page.getByText('本地准备覆盖的内容')).toBeVisible();
});

test('settings dialog tab switching and global shortcuts', async ({ page }) => {
  shell = await startFakeShell();
  await connect(page);

  // 全局快捷键：收起再展开侧栏，以及打开键盘快捷键弹窗并 Esc 关闭。
  const dispatchShortcut = (key: string, code: string) =>
    page.evaluate(
      ({ k, c }) => {
        const mac = /mac/i.test(navigator.userAgent);
        window.dispatchEvent(
          new KeyboardEvent('keydown', {
            key: k,
            code: c,
            metaKey: mac,
            ctrlKey: !mac,
            bubbles: true,
            cancelable: true,
          }),
        );
      },
      { k: key, c: code },
    );

  const nav = page.getByRole('navigation', { name: '会话' });
  await dispatchShortcut('b', 'KeyB');
  await expect(nav).toBeHidden();
  await dispatchShortcut('b', 'KeyB');
  await expect(nav).toBeVisible();

  await dispatchShortcut('/', 'Slash');
  const shortcutsDialog = page.getByRole('dialog');
  await expect(
    shortcutsDialog.getByRole('heading', { name: '键盘快捷键' }),
  ).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(shortcutsDialog).toBeHidden();

  // 设置弹窗：点击与键盘方向键切换标签页。
  await page.getByRole('button', { name: '设置' }).click();
  const settingsDialog = page.getByRole('dialog');
  await expect(settingsDialog).toBeVisible();

  const appearanceTab = settingsDialog.getByRole('tab', { name: '外观' });
  await appearanceTab.click();
  await expect(appearanceTab).toHaveAttribute('aria-selected', 'true');

  await appearanceTab.press('ArrowDown');
  await expect(
    settingsDialog.getByRole('tab', { name: '连接' }),
  ).toHaveAttribute('aria-selected', 'true');

  await settingsDialog.getByRole('tab', { name: '通知' }).click();
  await expect(
    settingsDialog.getByRole('tab', { name: '通知' }),
  ).toHaveAttribute('aria-selected', 'true');

  await page.keyboard.press('Escape');
  await expect(settingsDialog).toBeHidden();
});

test('activity timers and running-state interaction', async ({ page }) => {
  shell = await startFakeShell();
  await connect(page);

  const nav = page.getByRole('navigation', { name: '会话' });
  const entry = nav.getByRole('link', { name: /活动/ });
  await expect(entry).toContainText('2');
  await entry.click();

  // 进行中的任务页：先点进运行中的会话交互（运行中仍可继续发送并入），再回到活动页取消任务。
  const runs = page.getByRole('region', { name: '进行中的任务' });
  await expect(runs.getByText('归档上季度的账单')).toBeVisible();
  await runs.getByRole('link', { name: /归档上季度的账单/ }).click();
  await expect(page.getByText('运行中').first()).toBeVisible();

  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('先跳过草稿目录');
  await box.press('Enter');
  await expect(
    page.getByRole('log', { name: '对话' }).getByText('先跳过草稿目录'),
  ).toBeVisible();

  await entry.click();
  await runs
    .getByRole('button', { name: '取消任务：归档上季度的账单' })
    .click();
  const confirm = page.getByRole('dialog');
  await confirm.getByRole('button', { name: '取消本次执行' }).click();
  await expect(runs.getByText('归档上季度的账单')).toBeHidden();

  // 定时器页：暂停、恢复单次提醒定时器，并展开周期日程产生的会话。
  await page.getByRole('link', { name: '定时器' }).click();
  const followups = page.getByRole('region', { name: '单次提醒' });
  await followups.getByRole('button', { name: /^暂停/ }).click();
  await expect(followups.getByText('已暂停')).toBeVisible();
  await followups.getByRole('button', { name: /^恢复/ }).click();
  await expect(followups.getByText(/下次/)).toBeVisible();

  const schedules = page.getByRole('region', { name: '周期日程' });
  const dailyTimer = schedules
    .getByRole('listitem')
    .filter({ hasText: '看看今天的日程和待办' });
  await dailyTimer.getByRole('button', { name: '它产生的会话' }).click();
  await expect(
    dailyTimer.getByRole('link', { name: /每日简报/ }),
  ).toBeVisible();
});
