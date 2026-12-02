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

async function connectAndOpenBrowser(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: '连接 Ello' })).toBeVisible();
  const remoteBtn = page.getByRole('button', { name: '连接远端的 Ello…' });
  if (await remoteBtn.isVisible().catch(() => false)) {
    await remoteBtn.click();
  }
  await page.getByLabel('地址').fill(SHELL_URL);
  await page.getByLabel('Token').fill(SHELL_TOKEN);
  await page.getByRole('button', { name: '连接', exact: true }).click();
  await expect(
    page.getByRole('navigation', { name: 'Bots & 项目' }),
  ).toBeVisible();

  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await nav.getByText('AgentCatalog 权限审查').first().click();

  await page.getByRole('button', { name: '新标签页' }).click();
  const launcherInput = page.getByPlaceholder('搜索文件、工具或输入网址…');
  await launcherInput.fill('localhost:5173');
  await launcherInput.press('Enter');
  await expect(page.getByTestId('browser-tab')).toBeVisible();
}

test('embedded BrowserTab Web/Headless mode: navigation, profiles, DevTools, validation, and bilingual parity', async ({
  page,
}) => {
  const consoleErrors: string[] = [];
  const pageErrors: string[] = [];
  page.on('console', (msg) => {
    if (msg.type() === 'error') consoleErrors.push(msg.text());
  });
  page.on('pageerror', (err) => pageErrors.push(err.message));

  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectAndOpenBrowser(page);

  // Honest Headless fallback mode & zero fake marketing placeholder
  const browserTab = page.getByTestId('browser-tab');
  await expect(browserTab).toHaveAttribute('data-browser-mode', 'headless');
  await expect(page.getByTestId('browser-mode-badge')).toHaveText('无头预览');
  await expect(page.getByText('Your Bots, one workbench')).toBeHidden();

  // Navigate via URL bar + Back/Forward history
  const urlInput = page.getByLabel('页面地址');
  await expect(urlInput).toHaveValue('http://localhost:5173');
  await urlInput.fill('example.com/guide');
  await urlInput.press('Enter');
  await expect(urlInput).toHaveValue('https://example.com/guide');
  await expect(page.getByLabel('HTTPS 安全连接')).toBeVisible();

  await page.getByRole('button', { name: '后退' }).click();
  await expect(urlInput).toHaveValue('http://localhost:5173');
  await page.getByRole('button', { name: '前进' }).click();
  await expect(urlInput).toHaveValue('https://example.com/guide');

  // Profile switcher (isolated partition)
  await page.getByRole('button', { name: /浏览器配置/ }).click();
  await page.getByRole('menuitemradio', { name: /工作环境/ }).click();
  await expect(page.getByRole('button', { name: /工作环境/ })).toBeVisible();

  // DevTools toggle
  await page.getByRole('button', { name: '打开开发者工具' }).click();
  await expect(
    page.getByRole('button', { name: '关闭开发者工具' }),
  ).toHaveAttribute('aria-pressed', 'true');

  // Form 3-state validation onBlur
  await urlInput.fill('invalid host');
  await urlInput.blur();
  await expect(page.getByRole('alert')).toContainText('请输入有效的网址');
  await urlInput.fill('localhost:5173');
  await urlInput.press('Enter');
  await expect(page.getByRole('alert')).toBeHidden();

  // Zero horizontal overflow inside BrowserTab
  const hasOverflow = await browserTab.evaluate(
    (el) => el.scrollWidth > el.clientWidth + 1,
  );
  expect(hasOverflow).toBe(false);

  // Switch to English and verify full bilingual parity
  const nav = page.getByRole('navigation', { name: 'Bots & 项目' });
  await nav.getByRole('button', { name: 'EN', exact: true }).click();
  await expect(page.getByTestId('browser-mode-badge')).toHaveText(
    'Headless preview',
  );
  await expect(page.getByLabel('Page URL')).toBeVisible();

  expect(consoleErrors).toEqual([]);
  expect(pageErrors).toEqual([]);
});

test('embedded BrowserTab Desktop mode: WebContentsView bounds sync, agent cursor, and Needs You handoff', async ({
  page,
}) => {
  const consoleErrors: string[] = [];
  const pageErrors: string[] = [];
  page.on('console', (msg) => {
    if (msg.type() === 'error') consoleErrors.push(msg.text());
  });
  page.on('pageerror', (err) => pageErrors.push(err.message));

  await page.addInitScript(() => {
    const cursorListeners: ((payload: unknown) => void)[] = [];
    const handoffListeners: ((payload: unknown) => void)[] = [];
    const boundsCalls: unknown[] = [];
    const snap = (overrides: Record<string, unknown> = {}) => ({
      browser_tab_id: 'btab_home-dev-lead',
      profile_id: 'default',
      partition_key: 'persist:ello-profile-default',
      url: 'http://localhost:5173',
      title: 'Local Dev',
      can_go_back: false,
      can_go_forward: false,
      devtools_open: false,
      visible: true,
      bounds: { x: 0, y: 0, width: 480, height: 640 },
      ...overrides,
    });

    const w = window as unknown as Record<string, unknown>;
    w.__elloBoundsCalls = boundsCalls;
    w.__emitCursor = (payload: unknown) => {
      for (const cb of cursorListeners) cb(payload);
    };
    w.__emitHandoff = (payload: unknown) => {
      for (const cb of handoffListeners) cb(payload);
    };

    w.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      openIn: (target: string, path: string) =>
        Promise.resolve({ ok: true, target, path }),
      openExternalUrl: () => Promise.resolve({ ok: true }),
      setKeepAwake: (enabled: boolean) => Promise.resolve({ enabled }),
      setQuitHold: (enabled: boolean) => Promise.resolve({ enabled }),
      confirmQuit: () => Promise.resolve({ ok: true }),
      getDesktopState: () =>
        Promise.resolve({
          platform: 'darwin',
          keepAwake: false,
          quitHold: false,
          tabs: [],
        }),
      readLocalToken: () => Promise.resolve('dev-token'),
      loadRemoteToken: () => Promise.resolve(null),
      saveRemoteToken: () => Promise.resolve({ ok: true }),
      clearRemoteToken: () => Promise.resolve({ ok: true }),
      proxyHasToken: () => Promise.resolve(false),
      proxyHttp: () =>
        Promise.resolve({ status: 200, headers: [], bodyBase64: '' }),
      proxySseStart: () =>
        Promise.resolve({
          streamId: 's1',
          status: 200,
          headers: [],
          bodyBase64: null,
        }),
      proxySseStop: () => Promise.resolve({ ok: true }),
      showNotification: () => Promise.resolve({ ok: true }),
      desktopLog: () => Promise.resolve({ ok: true }),
      createBrowserTab: () => Promise.resolve(snap()),
      setBrowserTabBounds: (id: string, bounds: unknown) => {
        boundsCalls.push({ id, bounds });
        return Promise.resolve(snap({ browser_tab_id: id }));
      },
      navigateBrowserTab: (id: string, url: string) =>
        Promise.resolve(snap({ browser_tab_id: id, url })),
      goBrowserHistory: (id: string) =>
        Promise.resolve(snap({ browser_tab_id: id })),
      reloadBrowserTab: (id: string) =>
        Promise.resolve(snap({ browser_tab_id: id })),
      stopBrowserTab: (id: string) =>
        Promise.resolve(snap({ browser_tab_id: id, is_loading: false })),
      openDevTools: (id: string, open?: boolean) =>
        Promise.resolve(
          snap({ browser_tab_id: id, devtools_open: Boolean(open) }),
        ),
      switchProfile: (id: string, profileId: string) =>
        Promise.resolve(
          snap({
            browser_tab_id: id,
            profile_id: profileId,
            partition_key: `persist:ello-profile-${profileId}`,
          }),
        ),
      closeBrowserTab: () => Promise.resolve({ closed: true }),
      getBrowserCdpEndpoint: (id: string) =>
        Promise.resolve({
          browser_tab_id: id,
          cdp_ws_url: `ws://127.0.0.1:9222/cdp/${id}?token=test`,
        }),
      onAgentCursor: (cb: (payload: unknown) => void) => {
        cursorListeners.push(cb);
        return () => {
          const idx = cursorListeners.indexOf(cb);
          if (idx >= 0) cursorListeners.splice(idx, 1);
        };
      },
      onHandoffRequired: (cb: (payload: unknown) => void) => {
        handoffListeners.push(cb);
        return () => {
          const idx = handoffListeners.indexOf(cb);
          if (idx >= 0) handoffListeners.splice(idx, 1);
        };
      },
      onTabUpdated: () => () => undefined,
      onQuitHoldPrompt: () => () => undefined,
      onProxySseEvent: () => () => undefined,
      onNotificationClick: () => () => undefined,
    };
  });

  shell = await startFakeShell();
  await page.setViewportSize({ width: 1440, height: 900 });
  await connectAndOpenBrowser(page);

  const browserTab = page.getByTestId('browser-tab');
  await expect(browserTab).toHaveAttribute('data-browser-mode', 'desktop');
  await expect(page.getByTestId('browser-mode-badge')).toHaveText('原生视图');

  const desktopHost = page.locator('[data-browser-host="desktop"]');
  await expect(desktopHost).toHaveAttribute('data-browser-tab-id', /^btab_/);
  const tabId = await desktopHost.evaluate((el) =>
    el.getAttribute('data-browser-tab-id'),
  );

  // Verify ResizeObserver synced bounds to window.elloDesktop
  await expect
    .poll(async () =>
      page.evaluate(() => {
        const w = window as unknown as { __elloBoundsCalls?: unknown[] };
        return w.__elloBoundsCalls?.length ?? 0;
      }),
    )
    .toBeGreaterThan(0);

  // Verify opening Profile dropdown hides WebContentsView (visible: false) and closing restores visible: true
  await page.getByRole('button', { name: /浏览器配置/ }).click();
  await expect
    .poll(async () =>
      page.evaluate(() => {
        const w = window as unknown as {
          __elloBoundsCalls?: { bounds: { visible: boolean } }[];
        };
        return w.__elloBoundsCalls?.at(-1)?.bounds.visible;
      }),
    )
    .toBe(false);
  await page.getByRole('menuitemradio', { name: /工作环境/ }).click();
  await expect
    .poll(async () =>
      page.evaluate(() => {
        const w = window as unknown as {
          __elloBoundsCalls?: { bounds: { visible: boolean } }[];
        };
        return w.__elloBoundsCalls?.at(-1)?.bounds.visible;
      }),
    )
    .toBe(true);

  // Trigger browser.agent_cursor & browser.handoff_required via bridge
  await page.evaluate((activeTabId) => {
    const w = window as unknown as {
      __emitCursor: (p: unknown) => void;
      __emitHandoff: (p: unknown) => void;
    };
    w.__emitCursor({
      browser_tab_id: activeTabId,
      x: 45,
      y: 35,
      action: 'click',
      label: 'Sign in button',
    });
    w.__emitHandoff({
      browser_tab_id: activeTabId,
      reason: 'passkey',
      origin: 'https://github.com',
    });
  }, tabId);

  await expect(page.getByTestId('browser-agent-cursor')).toContainText(
    'Sign in button',
  );
  const banner = page.getByTestId('browser-handoff-banner');
  await expect(banner).toBeVisible();
  await expect(banner).toContainText('需要你接管');
  await expect(banner).toContainText('https://github.com');

  await page.getByRole('button', { name: '继续执行' }).click();
  await expect(banner).toBeHidden();

  expect(consoleErrors).toEqual([]);
  expect(pageErrors).toEqual([]);
});
