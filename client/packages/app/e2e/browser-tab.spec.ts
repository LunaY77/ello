import { expect, test, type Page } from '@playwright/test';

import {
  connectToShell,
  openBotHistoryChat,
  switchLocaleViaSettings,
} from './connect-helper';
import {
  DEFAULT_WORKSPACE_FILES,
  seedStandardWorkspace,
  startGoServer,
  startMockOpenAIServer,
  trackBrowserErrors,
  type GoServerHandle,
  type MockOpenAIHandle,
} from './go-server-launcher';

const SAMPLE_PNG_DATA_URL =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

let server: GoServerHandle | null = null;
let mockOpenAI: MockOpenAIHandle | null = null;

test.afterEach(async () => {
  const activeServer = server;
  const activeMock = mockOpenAI;
  server = null;
  mockOpenAI = null;
  try {
    await activeServer?.stop();
  } finally {
    await activeMock?.stop();
  }
});

async function connectAndOpenBrowser(page: Page, url: string, token: string) {
  await connectToShell(page, url, token);
  await openBotHistoryChat(page, 'Dev Lead', 'AgentCatalog 权限审查');

  // Open Browser directly in the right split pane alongside the conversation via TopBar '+' -> NewTabLauncher
  await page.getByTestId('chrome-new-session').click();
  await expect(page.getByTestId('new-tab-launcher')).toBeVisible();
  await page.getByTestId('launcher-action-split-browser').click();
  await expect(page.getByTestId('browser-tab')).toBeVisible();
  const addressInput = page.getByLabel('页面地址');
  await addressInput.fill('localhost:5173');
  await addressInput.press('Enter');
  await expect(addressInput).toHaveValue('http://localhost:5173');
}

test('embedded BrowserTab Web/Headless mode: Antigravity single-row toolbar, navigation, validation, and bilingual labels', async ({
  page,
}) => {
  server = await startGoServer({ workspaceFiles: DEFAULT_WORKSPACE_FILES });
  await seedStandardWorkspace(server, { createAclSession: true });
  const failures = trackBrowserErrors(page, server.url);

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectAndOpenBrowser(page, server.url, server.token);

  // Honest Headless fallback mode & Antigravity single-row toolbar (exactly 3 right actions, zero jargon)
  const browserTab = page.getByTestId('browser-tab');
  await expect(browserTab).toHaveAttribute('data-browser-mode', 'headless');
  await expect(
    page.getByTestId('browser-toolbar-actions').getByRole('button'),
  ).toHaveCount(3);
  await expect(page.getByText('Your Bots, one workbench')).toBeHidden();
  await expect(page.getByText(/persist:ello-profile/)).toBeHidden();

  // Navigate via URL bar + Back/Forward history
  const urlInput = page.getByLabel('页面地址');
  await expect(urlInput).toHaveValue('http://localhost:5173');
  await urlInput.fill('example.com/guide');
  await urlInput.press('Enter');
  await expect(urlInput).toHaveValue('https://example.com/guide');
  await expect(page.getByLabel('HTTPS 安全连接')).toBeVisible();

  await browserTab.getByRole('button', { name: '后退' }).click();
  await expect(urlInput).toHaveValue('http://localhost:5173');
  await browserTab.getByRole('button', { name: '前进' }).click();
  await expect(urlInput).toHaveValue('https://example.com/guide');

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

  // Switch to English and verify full bilingual labels
  await switchLocaleViaSettings(page, 'en');
  await expect(page.getByLabel('Page URL')).toBeVisible();
  await expect(
    page.getByRole('button', { name: 'Inspect element to comment' }),
  ).toBeVisible();
  await expect(
    page.getByRole('button', { name: 'Add screenshot to conversation' }),
  ).toBeVisible();
  const moreBtn = browserTab.getByRole('button', { name: 'More actions' });
  await expect(moreBtn).toBeVisible();
  await moreBtn.click();
  await expect(
    page.getByRole('menuitem', { name: 'Open in external browser' }),
  ).toBeVisible();
  await expect(
    page.getByRole('menuitem', { name: 'Open detached DevTools' }),
  ).toBeVisible();
  await page.keyboard.press('Escape');

  expect(failures).toEqual([]);
});

test('embedded BrowserTab Desktop mode: screenshot to composer, in-page comment bar in composer, overlay hide/restore, cursor and handoff', async ({
  page,
}) => {
  mockOpenAI = await startMockOpenAIServer(() => ({
    content: '已收到两条网页批注，正在按对齐与圆角要求优化样式。',
  }));
  server = await startGoServer({
    extraEnv: {
      OPENAI_API_KEY: 'sk-local-go-e2e-mock',
      OPENAI_BASE_URL: mockOpenAI.url,
      ELLO_OPENAI_MODEL: 'gpt-5.2',
    },
    workspaceFiles: DEFAULT_WORKSPACE_FILES,
  });
  const seeded = await seedStandardWorkspace(server, {
    createAclSession: true,
  });

  // Create a real server-backed browser tab so /v1/browser/tabs/:id/handoff/resume succeeds natively.
  const btabResp = await server.apiJson('POST', '/v1/browser/tabs', {
    profile_id: 'default',
    url: 'http://localhost:5173',
    title: 'Local Dev',
    session_id: seeded.aclSessionId,
    project_id: seeded.projectId,
  });
  expect(btabResp.status).toBe(201);
  const btabData = btabResp.data as { id?: string; browser_tab_id?: string };
  const serverBrowserTabId =
    btabData.browser_tab_id ?? btabData.id ?? 'btab_e2e_desktop';

  const failures = trackBrowserErrors(page, server.url);

  await page.addInitScript(
    ({
      pngDataUrl,
      bearerToken,
      defaultBrowserTabId,
    }: {
      pngDataUrl: string;
      bearerToken: string;
      defaultBrowserTabId: string;
    }) => {
      const cursorListeners: ((payload: unknown) => void)[] = [];
      const handoffListeners: ((payload: unknown) => void)[] = [];
      const tabUpdatedListeners: ((payload: unknown) => void)[] = [];
      const commentListeners: ((payload: unknown) => void)[] = [];
      const commentUpdatedListeners: ((payload: unknown) => void)[] = [];
      const commentDeletedListeners: ((payload: unknown) => void)[] = [];
      const proxySseListeners: ((payload: unknown) => void)[] = [];
      const proxySseControllers = new Map<string, AbortController>();
      let sseSeq = 0;
      const bytesToBase64 = (bytes: Uint8Array) => {
        let binary = '';
        for (const byte of bytes) {
          binary += String.fromCharCode(byte);
        }
        return btoa(binary);
      };
      const boundsCalls: unknown[] = [];
      const focusCalls: unknown[] = [];
      const freezeFrameCalls: string[] = [];
      let savedRemoteToken: string | null = null;
      let activeLocalTabId: string | null = null;
      const snap = (overrides: Record<string, unknown> = {}) => ({
        browser_tab_id: activeLocalTabId ?? defaultBrowserTabId,
        profile_id: 'default',
        partition_key: 'persist:ello-profile-default',
        url: 'http://localhost:5173',
        title: 'Local Dev',
        can_go_back: false,
        can_go_forward: false,
        devtools_open: false,
        inspect_mode: false,
        visible: true,
        bounds: { x: 0, y: 0, width: 480, height: 640 },
        ...overrides,
      });

      const w = window as unknown as Record<string, unknown>;
      w.__elloBoundsCalls = boundsCalls;
      w.__elloFocusCalls = focusCalls;
      w.__elloFreezeFrameCalls = freezeFrameCalls;
      w.__emitCursor = (payload: unknown) => {
        for (const cb of cursorListeners) cb(payload);
      };
      w.__emitHandoff = (payload: unknown) => {
        for (const cb of handoffListeners) cb(payload);
      };
      w.__emitTabUpdated = (payload: unknown) => {
        for (const cb of tabUpdatedListeners) cb(payload);
      };
      w.__emitComment = (payload: unknown) => {
        for (const cb of commentListeners) cb(payload);
      };

      w.elloDesktop = {
        isElectron: true,
        platform: 'darwin',
        setZoomFactor: (factor: number) =>
          Math.min(1.5, Math.max(0.75, Number.isFinite(factor) ? factor : 1)),
        getLocalApiPort: () => Promise.resolve(18421),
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
        saveRemoteToken: (token: string) => {
          savedRemoteToken = token;
          return Promise.resolve({ ok: true });
        },
        clearRemoteToken: () => {
          savedRemoteToken = null;
          return Promise.resolve({ ok: true });
        },
        proxyHasToken: () => Promise.resolve(true),
        proxyHttp: async (req: {
          source: 'local' | 'manual';
          baseUrl: string;
          method: string;
          path: string;
          headers?: Record<string, string>;
          body?: string;
          ephemeralToken?: string;
        }) => {
          const token =
            req.source === 'local'
              ? bearerToken
              : (req.ephemeralToken ?? savedRemoteToken ?? bearerToken);
          const headers = new Headers(req.headers);
          headers.set('Authorization', `Bearer ${token}`);
          const base = req.baseUrl.replace(/\/+$/, '');
          const routedPath =
            activeLocalTabId &&
            req.path.includes(`/v1/browser/tabs/${activeLocalTabId}/`)
              ? req.path.replace(
                  `/v1/browser/tabs/${activeLocalTabId}/`,
                  `/v1/browser/tabs/${defaultBrowserTabId}/`,
                )
              : req.path;
          const res = await fetch(`${base}${routedPath}`, {
            method: req.method,
            headers,
            body: req.body,
          });
          const buf = new Uint8Array(await res.arrayBuffer());
          const outHeaders: [string, string][] = [];
          res.headers.forEach((v, k) => outHeaders.push([k, v]));
          return {
            status: res.status,
            headers: outHeaders,
            bodyBase64: bytesToBase64(buf),
          };
        },
        proxySseStart: async (req: {
          source: 'local' | 'manual';
          baseUrl: string;
          path: string;
          headers?: Record<string, string>;
          ephemeralToken?: string;
        }) => {
          const token =
            req.source === 'local'
              ? bearerToken
              : (req.ephemeralToken ?? savedRemoteToken ?? bearerToken);
          const headers = new Headers(req.headers);
          headers.set('Authorization', `Bearer ${token}`);
          headers.set('Accept', 'text/event-stream');
          const controller = new AbortController();
          const streamId = `sse-${++sseSeq}`;
          proxySseControllers.set(streamId, controller);
          const base = req.baseUrl.replace(/\/+$/, '');
          const res = await fetch(`${base}${req.path}`, {
            method: 'GET',
            headers,
            signal: controller.signal,
          });
          const outHeaders: [string, string][] = [];
          res.headers.forEach((v, k) => outHeaders.push([k, v]));
          if (!res.ok || !res.body) {
            proxySseControllers.delete(streamId);
            const buf = new Uint8Array(await res.arrayBuffer());
            return {
              streamId,
              status: res.status,
              headers: outHeaders,
              bodyBase64: bytesToBase64(buf),
            };
          }
          const reader = res.body.getReader();
          void (async () => {
            try {
              while (!controller.signal.aborted) {
                const next = await reader.read();
                if (next.done) {
                  for (const cb of proxySseListeners) {
                    cb({ streamId, type: 'end' });
                  }
                  break;
                }
                if (next.value.byteLength > 0) {
                  const chunkBase64 = bytesToBase64(next.value);
                  for (const cb of proxySseListeners) {
                    cb({ streamId, type: 'data', chunkBase64 });
                  }
                }
              }
            } catch {
              // aborted
            } finally {
              proxySseControllers.delete(streamId);
            }
          })();
          return {
            streamId,
            status: res.status,
            headers: outHeaders,
            bodyBase64: null,
          };
        },
        proxySseStop: (streamId: string) => {
          const c = proxySseControllers.get(streamId);
          if (c) {
            proxySseControllers.delete(streamId);
            c.abort();
          }
          return Promise.resolve({ ok: true });
        },
        showNotification: () => Promise.resolve({ ok: true }),
        desktopLog: () => Promise.resolve({ ok: true }),
        createBrowserTab: (opts?: { browserTabId?: string; url?: string }) => {
          const resolvedId = opts?.browserTabId ?? defaultBrowserTabId;
          activeLocalTabId = resolvedId;
          return Promise.resolve(
            snap({
              browser_tab_id: resolvedId,
              url: opts?.url ?? 'http://localhost:5173',
            }),
          );
        },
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
        captureBrowserScreenshot: () =>
          Promise.resolve({
            dataUrl: pngDataUrl,
            width: 800,
            height: 600,
            url: 'http://localhost:5173',
            title: 'Local Dev',
          }),
        captureBrowserFreezeFrame: (id: string) => {
          freezeFrameCalls.push(id);
          return Promise.resolve({
            dataUrl: pngDataUrl,
            width: 800,
            height: 600,
          });
        },
        setBrowserInspectMode: (id: string, enabled: boolean) =>
          Promise.resolve(snap({ browser_tab_id: id, inspect_mode: enabled })),
        syncBrowserComments: (_id: string, comments: readonly unknown[]) =>
          Promise.resolve({ syncedCount: comments.length }),
        focusBrowserComment: (id: string, commentId: string) => {
          focusCalls.push({ id, commentId });
          return Promise.resolve({ focused: true });
        },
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
        onTabUpdated: (cb: (payload: unknown) => void) => {
          tabUpdatedListeners.push(cb);
          return () => {
            const idx = tabUpdatedListeners.indexOf(cb);
            if (idx >= 0) tabUpdatedListeners.splice(idx, 1);
          };
        },
        onElementCommentAdded: (cb: (payload: unknown) => void) => {
          commentListeners.push(cb);
          return () => {
            const idx = commentListeners.indexOf(cb);
            if (idx >= 0) commentListeners.splice(idx, 1);
          };
        },
        onElementCommentUpdated: (cb: (payload: unknown) => void) => {
          commentUpdatedListeners.push(cb);
          return () => {
            const idx = commentUpdatedListeners.indexOf(cb);
            if (idx >= 0) commentUpdatedListeners.splice(idx, 1);
          };
        },
        onElementCommentDeleted: (cb: (payload: unknown) => void) => {
          commentDeletedListeners.push(cb);
          return () => {
            const idx = commentDeletedListeners.indexOf(cb);
            if (idx >= 0) commentDeletedListeners.splice(idx, 1);
          };
        },
        onQuitHoldPrompt: () => () => undefined,
        onProxySseEvent: (cb: (payload: unknown) => void) => {
          proxySseListeners.push(cb);
          return () => {
            const idx = proxySseListeners.indexOf(cb);
            if (idx >= 0) proxySseListeners.splice(idx, 1);
          };
        },
        onNotificationClick: () => () => undefined,
      };
    },
    {
      pngDataUrl: SAMPLE_PNG_DATA_URL,
      bearerToken: server.token,
      defaultBrowserTabId: serverBrowserTabId,
    },
  );

  await page.setViewportSize({ width: 1440, height: 900 });
  await connectAndOpenBrowser(page, server.url, server.token);

  const browserTab = page.getByTestId('browser-tab');
  await expect(browserTab).toHaveAttribute('data-browser-mode', 'desktop');

  const desktopHost = page.locator('[data-browser-host="desktop"]:visible');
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

  // 1. Camera button attaches real thumbnail directly to left Composer; clicking thumbnail opens full-window Lightbox + hides WebContentsView
  await page.getByTestId('browser-screenshot-btn').click();
  await expect(page.locator('img[alt^="screenshot-localhost-"]')).toBeVisible();
  await page.getByTestId('composer-attachment-image-btn').first().click();
  await expect(page.getByTestId('image-lightbox-modal')).toBeVisible();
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
  await page.getByTestId('image-lightbox-close').click();
  await expect(page.getByTestId('image-lightbox-modal')).toBeHidden();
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

  // 2. Inspect toggle + multi-site in-page comments open grouped Popover, focus Edit pin, and render clean sent bubble
  const inspectBtn = page.getByTestId('browser-inspect-btn');
  await inspectBtn.click();
  await expect(inspectBtn).toHaveAttribute('aria-pressed', 'true');

  await page.evaluate(
    ({ activeTabId, pngDataUrl }) => {
      const w = window as unknown as {
        __emitTabUpdated: (p: unknown) => void;
        __emitComment: (p: unknown) => void;
      };
      w.__emitTabUpdated({
        browser_tab_id: activeTabId,
        profile_id: 'default',
        partition_key: 'persist:ello-profile-default',
        url: 'http://localhost:5173',
        title: 'Local Dev',
        can_go_back: false,
        can_go_forward: false,
        devtools_open: false,
        inspect_mode: false,
        visible: true,
        bounds: { x: 0, y: 0, width: 480, height: 640 },
      });
      w.__emitComment({
        id: 'bcmt_e2e_1',
        browser_tab_id: activeTabId,
        url: 'http://localhost:5173',
        pageTitle: 'Local Dev',
        faviconUrl: pngDataUrl,
        tagName: 'button',
        idAttr: 'cta',
        className: 'primary',
        cssSelector: 'button#cta',
        textSnippet: 'Start',
        rect: { x: 40, y: 80, width: 120, height: 36 },
        comment: '让主按钮与右侧对齐',
        screenshotDataUrl: pngDataUrl,
        createdAt: '2026-12-02T08:00:00.000Z',
      });
      w.__emitComment({
        id: 'bcmt_e2e_2',
        browser_tab_id: activeTabId,
        url: 'https://www.baidu.com/',
        pageTitle: '百度一下，你就知道',
        faviconUrl: pngDataUrl,
        tagName: 'input',
        idAttr: 'su',
        className: 'btn',
        cssSelector: '#su',
        textSnippet: '百度一下',
        rect: { x: 200, y: 120, width: 108, height: 44 },
        comment: '圆角改成 8px',
        screenshotDataUrl: pngDataUrl,
        createdAt: '2026-12-02T08:01:00.000Z',
      });
    },
    { activeTabId: tabId, pngDataUrl: SAMPLE_PNG_DATA_URL },
  );

  await expect(inspectBtn).toHaveAttribute('aria-pressed', 'false');
  const commentsToggle = page.getByTestId('composer-browser-comments-toggle');
  await expect(commentsToggle).toContainText('2 条网页批注');
  await commentsToggle.click();

  const popover = page.getByTestId('browser-comments-popover');
  await expect(popover).toBeVisible();
  const siteGroups = popover.getByTestId('browser-comment-site-group');
  await expect(siteGroups).toHaveCount(2);
  await expect(siteGroups.nth(0)).toContainText('Local Dev');
  await expect(siteGroups.nth(1)).toContainText('百度一下，你就知道');

  // Click Edit on first comment -> triggers focusBrowserComment IPC
  await popover.getByTestId('browser-comment-edit-btn').first().click();
  await expect
    .poll(async () =>
      page.evaluate(() => {
        const w = window as unknown as {
          __elloFocusCalls?: { commentId: string }[];
        };
        return w.__elloFocusCalls?.at(-1)?.commentId;
      }),
    )
    .toBe('bcmt_e2e_1');

  // Send message with browser comments + human text -> sent UserMessage hides raw protocol text and shows readable `2 条网页批注`
  const editor = page.locator('#composer');
  await editor.click();
  await editor.fill('请按这两条网页批注优化界面');
  await page.getByRole('button', { name: '发送' }).click();

  const lastUserMsg = page
    .getByTestId('user-message')
    .filter({ hasText: '请按这两条网页批注优化界面' })
    .last();
  await expect(lastUserMsg).toHaveAttribute('data-pending', 'false');
  await expect(
    lastUserMsg.getByTestId('user-message-browser-comments-trigger'),
  ).toContainText('2 条网页批注');
  await expect(lastUserMsg.getByTestId('user-message-body')).toContainText(
    '请按这两条网页批注优化界面',
  );
  await expect(lastUserMsg).not.toContainText('Comments on artifact URI:');

  // Clicking sent bubble's `2 条网页批注` opens read-only grouped Popover (zero Edit/Delete buttons)
  await lastUserMsg
    .getByTestId('user-message-browser-comments-trigger')
    .click();
  const sentPopover = page.getByTestId('browser-comments-popover');
  await expect(sentPopover).toBeVisible();
  await expect(
    sentPopover.getByTestId('browser-comment-site-group'),
  ).toHaveCount(2);
  await expect(sentPopover.getByTestId('browser-comment-edit-btn')).toHaveCount(
    0,
  );
  await page.keyboard.press('Escape');

  // 3a. Opening a modal dialog (Command Palette -> Shortcuts) captures freeze frame & hides WebContentsView; closing clears freeze frame & restores visible: true
  await page.getByTestId('chrome-nav-search').click();
  const paletteDialog = page.getByRole('dialog', { name: '命令面板' });
  await expect(paletteDialog).toBeVisible();
  await expect(page.getByTestId('browser-freeze-frame')).toBeVisible();
  await expect
    .poll(async () =>
      page.evaluate(() => {
        const w = window as unknown as {
          __elloFreezeFrameCalls?: string[];
          __elloBoundsCalls?: { bounds: { visible: boolean } }[];
        };
        return {
          freezeCount: w.__elloFreezeFrameCalls?.length ?? 0,
          visible: w.__elloBoundsCalls?.at(-1)?.bounds.visible,
        };
      }),
    )
    .toMatchObject({ visible: false });
  expect(
    await page.evaluate(
      () =>
        (window as unknown as { __elloFreezeFrameCalls?: string[] })
          .__elloFreezeFrameCalls?.length ?? 0,
    ),
  ).toBeGreaterThan(0);

  await page.keyboard.press('Escape');
  await expect(paletteDialog).toBeHidden();
  await expect(page.getByTestId('browser-freeze-frame')).toHaveCount(0);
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

  // 3b. Opening full-page Settings hides WebContentsView (visible: false), pressing Esc returns to session and restores visible: true
  await page.getByTestId('chrome-open-settings').click();
  await expect(page.getByTestId('settings-page')).toBeVisible();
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
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('settings-page')).toBeHidden();
  await expect(page.getByTestId('browser-tab')).toBeVisible();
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

  // 4. Trigger real server handoff takeover + browser.agent_cursor & browser.handoff_required via bridge
  const takeoverResp = await server.apiJson(
    'POST',
    `/v1/browser/tabs/${serverBrowserTabId}/handoff/takeover`,
    { reason: 'passkey' },
  );
  expect(takeoverResp.status).toBe(200);

  const currentTabId = await desktopHost.evaluate((el) =>
    el.getAttribute('data-browser-tab-id'),
  );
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
  }, currentTabId);

  await expect(page.getByTestId('browser-agent-cursor')).toContainText(
    'Sign in button',
  );
  const banner = page.getByTestId('browser-handoff-banner');
  await expect(banner).toBeVisible();
  await expect(banner).toContainText('需要你接管');
  await expect(banner).toContainText('github.com');
  await expect(banner).not.toContainText('https://github.com');

  await page.getByRole('button', { name: '继续执行' }).click();
  await expect(banner).toBeHidden();

  await server.waitForSessionIdle(seeded.aclSessionId ?? '');
  expect(failures).toEqual([]);
});
