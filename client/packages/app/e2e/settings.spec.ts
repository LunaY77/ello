import { expect, test, type Page } from '@playwright/test';

import {
  SHELL_TOKEN,
  SHELL_URL,
  startFakeShell,
  type FakeShell,
} from './fake-shell';

/** 设置里的服务状态、Agent、模型配置、通知：对着模拟服务的场景。 */

let shell: FakeShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

async function connect(page: Page) {
  await page.goto('/');
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: '会话' })).toBeVisible();
}

async function setScenario(name: string) {
  const response = await fetch(`${SHELL_URL}/__fake/scenario`, {
    method: 'POST',
    headers: {
      authorization: `Bearer ${SHELL_TOKEN}`,
      'content-type': 'application/json',
    },
    body: JSON.stringify({ name }),
  });
  expect(response.status).toBe(200);
}

/** 截图前等一下，让标签切换的颜色过渡走完。 */
async function shot(page: Page, path: string) {
  await page.evaluate(() => new Promise((resolve) => setTimeout(resolve, 300)));
  await page.screenshot({ path });
}

/** 做一件事，等 App 重读完健康信息、也给通知逻辑一点时间（用来证明“没有通知”）。 */
async function settleAfter(page: Page, act: () => Promise<void>) {
  const read = page.waitForResponse((response) =>
    response.url().endsWith('/v1/health'),
  );
  await act();
  await read;
  await page.evaluate(() => new Promise((resolve) => setTimeout(resolve, 150)));
}

async function openSettings(page: Page, tab: string) {
  await page.getByRole('button', { name: '设置' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('tab', { name: tab }).click();
  return dialog;
}

test('Agent page: facade, built-in and owner-written agents, read only', async ({
  page,
}) => {
  shell = await startFakeShell({ FAKE_BACKEND_SCENARIO: 'normal' });
  await connect(page);
  const dialog = await openSettings(page, 'Agent');
  const list = dialog.getByRole('list', { name: 'Agent 列表' });
  await expect(list.getByRole('listitem')).toHaveCount(5);
  await expect(list.getByRole('listitem').first()).toContainText('主助手');
  const reviewer = list.getByRole('listitem', { name: 'reviewer' });
  await expect(reviewer).toContainText('自定义');
  await expect(reviewer).toContainText('/Users/owner/.ello/agents/reviewer.md');
  await expect(reviewer).toContainText('/Users/owner/Documents/notes');
  await expect(list.getByRole('listitem', { name: 'agy-coder' })).toContainText(
    'Antigravity 自己的配置决定',
  );
  await expect(
    list.getByRole('listitem', { name: 'claude-coder' }),
  ).toContainText('Claude Code 自己的配置决定');
  await expect(dialog.getByRole('textbox')).toHaveCount(0);
  await shot(page, 'e2e/.artifacts/settings-agents.png');
});

test('model source page and shell status page when all is well', async ({
  page,
}) => {
  shell = await startFakeShell({ FAKE_BACKEND_SCENARIO: 'normal' });
  await connect(page);
  const dialog = await openSettings(page, '模型配置');
  await expect(
    dialog.getByText('/home/owner/.ello/models.json', { exact: true }),
  ).toBeVisible();
  await expect(dialog.getByRole('alert')).toHaveCount(0);
  await shot(page, 'e2e/.artifacts/settings-models.png');

  await dialog.getByRole('tab', { name: '服务状态' }).click();
  await expect(dialog.getByText('一切正常')).toBeVisible();
  await shot(page, 'e2e/.artifacts/settings-status.png');
});

test('a degraded shell: reasons in the sidebar and the status page, each leading to its page, then recovery', async ({
  page,
}) => {
  shell = await startFakeShell({ FAKE_BACKEND_SCENARIO: 'degraded' });
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  const status = page.locator('[title="服务状态"]').first();
  await expect(
    page.getByRole('button', { name: '模型配置出错' }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: '飞书未连接' })).toBeVisible();
  await expect(nav).toBeVisible();
  await shot(page, 'e2e/.artifacts/settings-degraded-sidebar.png');

  await page.getByRole('button', { name: '模型配置出错' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByRole('tab', { name: '模型配置' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await expect(dialog.getByRole('alert')).toContainText('A0004');
  await shot(page, 'e2e/.artifacts/settings-models-error.png');

  await dialog.getByRole('tab', { name: '服务状态' }).click();
  const attention = dialog.getByRole('region', { name: '异常项' });
  await expect(attention.getByRole('listitem')).toHaveCount(4);
  await shot(page, 'e2e/.artifacts/settings-status-degraded.png');
  await attention.getByRole('button', { name: '去模型配置' }).click();
  await expect(dialog.getByRole('tab', { name: '模型配置' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await page.keyboard.press('Escape');
  await expect(status).toBeVisible();

  await setScenario('normal');
  await expect(page.getByRole('button', { name: '模型配置出错' })).toHaveCount(
    0,
  );
  await expect(page.locator('[title="服务状态"]')).toBeVisible();
});

test('the delivery problems lead to the proactive messages page', async ({
  page,
}) => {
  shell = await startFakeShell({ FAKE_BACKEND_SCENARIO: 'dead-outbox' });
  await connect(page);
  await page.getByRole('button', { name: /条消息发送失败/ }).click();
  await expect(page).toHaveURL(/#\/activity\/messages/);
});

/** 记下页面要发的系统通知，并让页面认为自己不在前台。 */
async function watchNotifications(page: Page) {
  await page.addInitScript(() => {
    const shown: { title: string; body: string }[] = [];
    (window as unknown as { __shown: typeof shown }).__shown = shown;
    class Fake {
      static permission = 'granted';
      static requestPermission = () => Promise.resolve('granted');
      onclick: (() => void) | null = null;
      constructor(title: string, options: { body: string }) {
        shown.push({ title, body: options.body });
        (window as unknown as { __last: Fake }).__last = this;
      }
      close() {}
    }
    (window as unknown as { Notification: typeof Fake }).Notification = Fake;
    (window as unknown as { __background: boolean }).__background = true;
    document.hasFocus = () =>
      !(window as unknown as { __background: boolean }).__background;
  });
}

const shownNotifications = (page: Page) =>
  page.evaluate(
    () =>
      (window as unknown as { __shown: { title: string; body: string }[] })
        .__shown,
  );

test('system notification for the answer to a message asked in the App, only in the background; a click returns to the session', async ({
  page,
}) => {
  shell = await startFakeShell({ FAKE_BACKEND_SCENARIO: 'normal' });
  await watchNotifications(page);
  await connect(page);
  const nav = page.getByRole('navigation', { name: '会话' });
  await nav.getByText('整理本周的待办').click();
  const box = page.getByRole('textbox', { name: '消息' });

  // 前台：回答到了也不通知。
  await page.evaluate(
    () =>
      ((window as unknown as { __background: boolean }).__background = false),
  );
  await box.fill('前台问一句');
  await box.press('Enter');
  await expect(page.getByText(/收到：「前台问一句」/)).toBeVisible();
  // 任务结束后待发送队列里才有这一行：等 App 看过它，才能说前台没有通知。
  await expect(
    page.getByText('任务执行中 · 新消息将并入当前任务'),
  ).toBeHidden();
  await page.evaluate(() => new Promise((resolve) => setTimeout(resolve, 800)));
  expect(await shownNotifications(page)).toEqual([]);

  // 后台：回答到了就通知，标题是会话名。
  await page.evaluate(
    () =>
      ((window as unknown as { __background: boolean }).__background = true),
  );
  await box.fill('后台问一句');
  await box.press('Enter');
  await expect
    .poll(async () => (await shownNotifications(page)).length)
    .toBe(1);
  const [first] = await shownNotifications(page);
  expect(first?.title).toBe('整理本周的待办');
  expect(first?.body).toContain('后台问一句');

  // 点通知回到这个会话。
  await nav.getByText('每日简报').click();
  await page.evaluate(() => {
    (window as unknown as { __last: { onclick: () => void } }).__last.onclick();
  });
  await expect(page.getByRole('log', { name: '对话' })).toContainText(
    '后台问一句',
  );
});

test('system notification when the shell turns degraded, once; and the switches in settings', async ({
  page,
}) => {
  shell = await startFakeShell({ FAKE_BACKEND_SCENARIO: 'normal' });
  await watchNotifications(page);
  await connect(page);
  await expect(page.locator('[title="服务状态"]')).toBeVisible();

  await setScenario('model-error');
  await expect
    .poll(async () => (await shownNotifications(page)).length)
    .toBe(1);
  expect((await shownNotifications(page))[0]).toEqual({
    title: 'Ello',
    body: '服务异常：模型配置出错',
  });
  await settleAfter(page, () => setScenario('model-error'));
  expect(await shownNotifications(page)).toHaveLength(1);

  // 关掉“服务状态异常”后，再出一次就不通知。
  await setScenario('normal');
  const dialog = await openSettings(page, '通知');
  await expect(dialog.getByText('系统允许通知。')).toBeVisible();
  await shot(page, 'e2e/.artifacts/settings-notifications.png');
  await dialog.getByRole('checkbox', { name: '服务状态异常' }).uncheck();
  await page.keyboard.press('Escape');
  await settleAfter(page, () => setScenario('model-error'));
  await expect(
    page.getByRole('button', { name: '模型配置出错' }),
  ).toBeVisible();
  expect(await shownNotifications(page)).toHaveLength(1);
});

test('notifications page says plainly when the system does not allow them', async ({
  page,
}) => {
  shell = await startFakeShell({ FAKE_BACKEND_SCENARIO: 'normal' });
  await page.addInitScript(() => {
    (window as unknown as { Notification: unknown }).Notification = {
      permission: 'denied',
      requestPermission: () => Promise.resolve('denied'),
    };
  });
  await connect(page);
  const dialog = await openSettings(page, '通知');
  await expect(dialog.getByRole('alert')).toContainText('系统没有允许通知');
  await shot(page, 'e2e/.artifacts/settings-notifications-denied.png');
});
