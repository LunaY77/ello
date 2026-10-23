import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import {
  composer,
  expect,
  MOD,
  send,
  shot,
  test,
  waitForRun,
} from '../fixtures';

test.describe.configure({ mode: 'serial' });

test('a new session streams an answer with tool rows and survives a reload', async ({
  app,
  work,
}) => {
  await shot(app, '01-empty-draft');
  await send(
    app,
    'Read greeting.py and fix the typo in the returned string with the edit tool. Reply with one short sentence.',
  );
  await expect(app).toHaveURL(/#\/c\/[^/]+\/s\/[0-9a-f]{32}$/);
  await expect(app.getByText(/等待模型|思考中|回答中|运行 /)).toBeVisible();
  await shot(app, '02-streaming');
  await waitForRun(app);
  const log = app.getByRole('log', { name: '对话' });
  await expect(log.getByRole('button', { name: /Read/ })).toBeVisible();
  const edit = log.getByRole('button', { name: /Edit/ });
  await expect(edit).toHaveAttribute('aria-expanded', 'true');
  await expect(log.getByText(/@@ -\d+,\d+ \+\d+,\d+ @@/)).toBeVisible();
  await shot(app, '03-tool-rows-and-diff');
  expect(readFileSync(join(work, 'greeting.py'), 'utf8')).toContain(
    '"Hello, "',
  );

  const url = app.url();
  await app.reload();
  await expect(app).toHaveURL(url);
  await expect(
    app
      .getByRole('log', { name: '对话' })
      .getByRole('button', { name: /Edit/ }),
  ).toBeVisible();
});

test('queue a follow-up while running, interrupt with esc and get it back', async ({
  app,
}) => {
  await send(
    app,
    'Use bash to run `sleep 20 && echo done` (one call), then tell me what it printed.',
  );
  await expect(app.getByRole('button', { name: '中断' })).toBeVisible({
    timeout: 30_000,
  });
  await composer(app).fill('after that, list the files');
  await composer(app).press(`${MOD}+Enter`);
  await expect(app.getByLabel('排队的消息')).toContainText('排队');
  await shot(app, '04-queue-strip');
  await app.locator('body').click({ position: { x: 640, y: 300 } });
  await app.keyboard.press('Escape');
  await expect(
    app.getByRole('button', { name: /^(中断|正在中断)$/ }),
  ).toHaveCount(0, { timeout: 30_000 });
  await expect(composer(app)).toHaveValue(/after that, list the files/);
  await expect(
    app.getByRole('log', { name: '对话' }).getByText('已中断'),
  ).toBeVisible();
});

test('@ inserts a file reference the model can read, ! runs a shell command', async ({
  app,
}) => {
  await composer(app).click();
  await composer(app).pressSequentially('@secret');
  const files = app.getByRole('listbox', { name: '文件' });
  await expect(
    files.getByRole('option', { name: /notes\/secret\.txt/ }),
  ).toBeVisible();
  await shot(app, '05-at-completion');
  await composer(app).press('Tab');
  await expect(composer(app)).toHaveValue(/@notes\/secret\.txt /);
  await composer(app).pressSequentially(
    'what is the code word in this file? Answer with just the word.',
  );
  await composer(app).press('Enter');
  await waitForRun(app);
  await expect(app.getByRole('log', { name: '对话' })).toContainText(
    'amber-heron-42',
  );

  await send(app, '!ls');
  const log = app.getByRole('log', { name: '对话' });
  await expect(log.getByRole('button', { name: /你运行的命令/ })).toBeVisible();
  await expect(log.getByRole('button', { name: /你运行的命令/ })).toContainText(
    '$ ls',
  );
});

test('/effort switches the reasoning effort and the next message still answers', async ({
  app,
}) => {
  await send(app, 'Reply with the single word: ready');
  await waitForRun(app);
  await composer(app).fill('/effort');
  await expect(app.getByRole('listbox', { name: '命令' })).toBeVisible();
  await shot(app, '06-slash-commands');
  await composer(app).press('Enter');
  const options = app.getByRole('listbox', { name: '选项' });
  await expect(options.getByRole('option', { name: /^high / })).toBeVisible();
  await shot(app, '07-slash-options');
  await composer(app).pressSequentially('high');
  await composer(app).press('Enter');
  await expect(
    app.getByRole('log', { name: '对话' }).getByText(/思考强度：高/),
  ).toBeVisible();
  await expect(app.getByRole('button', { name: '思考强度：高' })).toBeVisible();
  await send(app, 'Reply with the single word: again');
  await waitForRun(app);
  await expect(app.getByRole('log', { name: '对话' })).toContainText(/again/i);
});

test('/fork opens a copy, /rewind puts the first input back in the composer', async ({
  app,
}) => {
  await send(app, 'Reply with the single word: original');
  await waitForRun(app);
  const before = app.url();
  await composer(app).fill('/fork');
  await composer(app).press('Enter');
  await expect(app).not.toHaveURL(before);
  await expect(app.getByRole('heading', { level: 1 })).toContainText('(fork)');

  await composer(app).fill('/rewind');
  await composer(app).press('Enter');
  await expect(
    app.getByRole('listbox', { name: '选项' }).getByRole('option').first(),
  ).toBeVisible();
  await composer(app).press('Enter');
  const dialog = app.getByRole('alertdialog');
  await expect(dialog).toContainText('回退到这条消息之前');
  await shot(app, '08-rewind-confirm');
  await dialog.getByRole('button', { name: '回退' }).click();
  await expect(composer(app)).toHaveValue(
    'Reply with the single word: original',
  );
});

test('/export markdown downloads the conversation', async ({ app }) => {
  await send(app, 'Reply with the single word: exported');
  await waitForRun(app);
  const download = app.waitForEvent('download');
  await composer(app).fill('/export markdown');
  await composer(app).press('Enter');
  const file = await download;
  const path = await file.path();
  const text = readFileSync(path, 'utf8');
  expect(text.startsWith('# ')).toBe(true);
  expect(text).toContain('Reply with the single word: exported');
});

test('the command palette switches sessions and a row menu deletes one', async ({
  app,
}) => {
  await send(app, 'Reply with the single word: alpha');
  await waitForRun(app);
  await expect(app.getByRole('heading', { level: 1 })).not.toHaveText('新会话');
  const firstUrl = app.url();
  await app.keyboard.press(`${MOD}+Shift+O`);
  await expect(app).toHaveURL(/#\/c\/[^/]+$/);
  await send(app, 'Reply with the single word: beta');
  await waitForRun(app);
  await expect(app).not.toHaveURL(firstUrl);

  // ⌘J（Linux 为 Ctrl+J）被页面接收：面板打开，浏览器没有打开下载页。
  await app.keyboard.press(`${MOD}+j`);
  const palette = app.getByRole('dialog', { name: '命令面板' });
  await expect(palette).toBeVisible();
  await expect(
    app.getByRole('combobox', { name: '搜索会话、页面与操作' }),
  ).toBeFocused();
  await shot(app, '09-palette');
  await app.keyboard.type('alpha');
  await app.keyboard.press('Enter');
  await expect(app).toHaveURL(firstUrl);
  await expect(palette).toBeHidden();
  await expect(composer(app)).toBeFocused();

  const nav = app.getByRole('navigation', { name: '会话' });
  const rows = nav.getByRole('link');
  const count = await rows.count();
  const row = rows.first();
  await row.hover();
  await nav.getByRole('button', { name: '会话操作' }).first().click();
  await app.getByRole('menuitem', { name: '删除' }).click();
  const dialog = app.getByRole('alertdialog');
  await expect(dialog.getByRole('button', { name: '取消' })).toBeFocused();
  await shot(app, '10-delete-confirm');
  await dialog.getByRole('button', { name: '删除' }).click();
  await expect(rows).toHaveCount(count - 1);
});
