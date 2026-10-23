import {
  composer,
  expect,
  expectAccessible,
  MOD,
  shot,
  test,
} from '../fixtures';

for (const theme of ['light', 'dark'] as const) {
  test(`no axe violations in the ${theme} theme`, async ({ app }) => {
    await app.evaluate((value) => {
      const raw = JSON.parse(
        localStorage.getItem('ello.prefs') ?? '{"version":1,"state":{}}',
      ) as { state: Record<string, unknown> };
      raw.state.theme = value;
      localStorage.setItem('ello.prefs', JSON.stringify(raw));
    }, theme);
    await app.reload();
    await expect(composer(app)).toBeVisible();
    await expect(app.locator('html')).toHaveClass(
      theme === 'dark' ? /dark/ : /^(?!.*dark)/,
    );
    await expectAccessible(app);
    await shot(app, `11-${theme}`);

    await app.keyboard.press(`${MOD}+j`);
    await expect(app.getByRole('dialog', { name: '命令面板' })).toBeVisible();
    await expectAccessible(app);
    await app.keyboard.press('Escape');

    await composer(app).fill('/');
    await expect(app.getByRole('listbox', { name: '命令' })).toBeVisible();
    await expectAccessible(app);
    await composer(app).press('Escape');
  });
}

test('global shortcuts reach the page', async ({ app }) => {
  await app.keyboard.press(`${MOD}+b`);
  await expect(app.getByRole('button', { name: '展开侧栏' })).toBeVisible();
  await app.keyboard.press(`${MOD}+b`);
  await expect(app.getByRole('navigation', { name: '会话' })).toBeVisible();
  await app.keyboard.press(`${MOD}+/`);
  await expect(app.getByRole('dialog', { name: '键盘快捷键' })).toBeVisible();
  await app.keyboard.press('Escape');
  await app.setViewportSize({ width: 375, height: 760 });
  await expect(app.getByRole('button', { name: '打开会话列表' })).toBeVisible();
  await shot(app, '12-narrow');
});
