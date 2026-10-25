import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import { test as base } from '@playwright/test';

import {
  composer,
  expect,
  expectAccessible,
  send,
  shot,
  waitForRun,
} from '../fixtures';
import { LIVE, liveEnv, REMOTE_TOKEN } from '../live-env';

/** Web 版连远端 Server：页面与 /ws 由 `serve --profile remote` 同源提供，握手必须带 token。 */
const test = base.extend<{ remote: ReturnType<typeof liveEnv>['remote'] }>({
  remote: async ({}, provide) => {
    // eslint-disable-next-line playwright/no-skipped-test
    test.skip(!LIVE, 'set ELLO_LIVE_TESTS=1 to run against a real model');
    await provide(liveEnv().remote);
  },
});

test.describe.configure({ mode: 'serial' });

test('a wrong token stays on the login page, the right one opens the workspace', async ({
  page,
  remote,
}) => {
  await page.goto(remote.url);
  await expect(page).toHaveURL(/#\/login$/);
  const token = page.getByLabel('访问 token');
  await expect(token).toBeFocused();
  await shot(page, '13-login');
  await expectAccessible(page);
  await token.fill('wrong-token-wrong-token');
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('alert')).toContainText('认证失败');
  await expect(token).toHaveValue('wrong-token-wrong-token');

  await token.fill(REMOTE_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(
    page.getByRole('navigation', { name: '会话' }).getByText(/已连接/),
  ).toBeVisible();
  // 远端由 Server 使用 workspace：草稿不显示执行目录选择器。
  await expect(page.getByRole('button', { name: /^执行目录/ })).toHaveCount(0);
});

test('a remote session runs in the workspace and the token survives a reload in the tab', async ({
  page,
  remote,
}) => {
  await page.goto(remote.url);
  await page.getByLabel('访问 token').fill(REMOTE_TOKEN);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(composer(page)).toBeVisible();
  await send(
    page,
    'Read greeting.py and fix the typo in the returned string with the edit tool. Reply with one short sentence.',
  );
  await waitForRun(page);
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByRole('button', { name: /Edit/ }),
  ).toBeVisible();
  expect(readFileSync(join(remote.workspace, 'greeting.py'), 'utf8')).toContain(
    '"Hello, "',
  );
  await shot(page, '14-remote-session');

  // 没有勾选“记住”：token 在 sessionStorage，同一标签页刷新后仍能恢复。
  const url = page.url();
  await page.reload();
  await expect(page).toHaveURL(url);
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByRole('button', { name: /Edit/ }),
  ).toBeVisible();
});

test('logging out clears the token and returns to the login page', async ({
  page,
  remote,
}) => {
  await page.goto(remote.url);
  await page.getByLabel('访问 token').fill(REMOTE_TOKEN);
  await page.getByLabel('在此设备上记住').check();
  await page.getByRole('button', { name: '连接' }).click();
  await expect(composer(page)).toBeVisible();
  await page.getByRole('button', { name: '设置' }).click();
  await page.getByRole('tab', { name: '连接' }).click();
  await page.getByRole('button', { name: '退出' }).click();
  await expect(page).toHaveURL(/#\/login$/);
  expect(
    await page.evaluate(() => localStorage.getItem('ello.token')),
  ).toBeNull();
});
