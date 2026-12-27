import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createRef, useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { type BrowserHandoffApi } from './browser-handoff-api';
import { BrowserTab, type BrowserTabProps } from './BrowserTab';
import { BrowserViewportStage } from './BrowserViewportStage';

import { BrowserCommentsPopover } from '@/components/browser-comments/BrowserCommentsPopover';
import { PaneActiveContext } from '@/components/layouts';
import type {
  BrowserAgentCursorEvent,
  BrowserElementCommentDeletedEvent,
  BrowserElementCommentEvent,
  BrowserElementCommentUpdatedEvent,
  BrowserHandoffEvent,
  BrowserTabSnapshot,
  ElloDesktopBridge,
} from '@/lib/desktop';
import {
  draftKey,
  getComposerDraftsActions,
  getComposerDraftsState,
} from '@/store/composer-drafts';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const SAMPLE_PNG_DATA_URL =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

function ControlledBrowserTab({
  initialUrl,
  ...rest
}: Omit<BrowserTabProps, 'url' | 'onUrlChange'> & { initialUrl: string }) {
  const [url, setUrl] = useState(initialUrl);
  return <BrowserTab {...rest} url={url} onUrlChange={setUrl} />;
}

function installMockElectronBridge() {
  let onCursor: ((ev: BrowserAgentCursorEvent) => void) | null = null;
  let onHandoff: ((ev: BrowserHandoffEvent) => void) | null = null;
  let onTabUpdated: ((snap: BrowserTabSnapshot) => void) | null = null;
  let onElementCommentAdded: ((ev: BrowserElementCommentEvent) => void) | null =
    null;
  let onElementCommentUpdated:
    ((ev: BrowserElementCommentUpdatedEvent) => void) | null = null;
  let onElementCommentDeleted:
    ((ev: BrowserElementCommentDeletedEvent) => void) | null = null;

  const makeSnap = (
    overrides?: Partial<BrowserTabSnapshot>,
  ): BrowserTabSnapshot => ({
    browser_tab_id: 'btab_test01',
    profile_id: 'default',
    partition_key: 'persist:ello-profile-default',
    url: 'http://localhost:5173',
    title: 'Local Dev',
    can_go_back: false,
    can_go_forward: false,
    devtools_open: false,
    inspect_mode: false,
    is_loading: false,
    load_error: null,
    visible: true,
    bounds: { x: 0, y: 40, width: 520, height: 640 },
    ...overrides,
  });

  const bridge: ElloDesktopBridge = {
    isElectron: true,
    platform: 'darwin',
    setZoomFactor: vi.fn<ElloDesktopBridge['setZoomFactor']>(
      (factor) => factor,
    ),
    getLocalApiPort: vi.fn<ElloDesktopBridge['getLocalApiPort']>(() =>
      Promise.resolve(8765),
    ),
    openIn: vi.fn<ElloDesktopBridge['openIn']>((target, path) =>
      Promise.resolve({ ok: true as const, target, path }),
    ),
    openExternalUrl: vi.fn<ElloDesktopBridge['openExternalUrl']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    readLocalTextFile: vi.fn<ElloDesktopBridge['readLocalTextFile']>((req) =>
      Promise.resolve({
        ok: true as const,
        path: req.filePath,
        content: '# Local Preview',
        sizeBytes: 15,
        language: 'markdown',
      }),
    ),
    windowTitlebarDoubleClick: vi.fn<
      ElloDesktopBridge['windowTitlebarDoubleClick']
    >(() =>
      Promise.resolve({ ok: true as const, action: 'maximize' as const }),
    ),
    setKeepAwake: vi.fn<ElloDesktopBridge['setKeepAwake']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    setQuitHold: vi.fn<ElloDesktopBridge['setQuitHold']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    saveRemoteToken: vi.fn<ElloDesktopBridge['saveRemoteToken']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    clearRemoteToken: vi.fn<ElloDesktopBridge['clearRemoteToken']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    proxyHasToken: vi.fn<ElloDesktopBridge['proxyHasToken']>(() =>
      Promise.resolve(true),
    ),
    proxyHttp: vi.fn<ElloDesktopBridge['proxyHttp']>(() =>
      Promise.resolve({ status: 200, headers: [], bodyBase64: '' }),
    ),
    proxySseStart: vi.fn<ElloDesktopBridge['proxySseStart']>(() =>
      Promise.resolve({
        streamId: 's1',
        status: 200,
        headers: [],
        bodyBase64: null,
      }),
    ),
    proxySseStop: vi.fn<ElloDesktopBridge['proxySseStop']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    showNotification: vi.fn<ElloDesktopBridge['showNotification']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    desktopLog: vi.fn<ElloDesktopBridge['desktopLog']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    createBrowserTab: vi.fn<ElloDesktopBridge['createBrowserTab']>(() =>
      Promise.resolve(makeSnap()),
    ),
    setBrowserTabBounds: vi.fn<ElloDesktopBridge['setBrowserTabBounds']>(() =>
      Promise.resolve(makeSnap()),
    ),
    navigateBrowserTab: vi.fn<ElloDesktopBridge['navigateBrowserTab']>(
      (_id, url) => Promise.resolve(makeSnap({ url, can_go_back: true })),
    ),
    goBrowserHistory: vi.fn<ElloDesktopBridge['goBrowserHistory']>((_id, dir) =>
      Promise.resolve(
        makeSnap({
          url:
            dir === 'back' ? 'http://localhost:5173' : 'https://www.baidu.com/',
          can_go_back: dir === 'forward',
          can_go_forward: dir === 'back',
        }),
      ),
    ),
    reloadBrowserTab: vi.fn<ElloDesktopBridge['reloadBrowserTab']>(() =>
      Promise.resolve(makeSnap()),
    ),
    stopBrowserTab: vi.fn<ElloDesktopBridge['stopBrowserTab']>(() =>
      Promise.resolve(makeSnap({ is_loading: false })),
    ),
    openDevTools: vi.fn<ElloDesktopBridge['openDevTools']>((_id, forceOpen) =>
      Promise.resolve(makeSnap({ devtools_open: Boolean(forceOpen) })),
    ),
    closeBrowserTab: vi.fn<ElloDesktopBridge['closeBrowserTab']>(() =>
      Promise.resolve({ closed: true }),
    ),
    captureBrowserScreenshot: vi.fn<
      ElloDesktopBridge['captureBrowserScreenshot']
    >(() =>
      Promise.resolve({
        dataUrl: SAMPLE_PNG_DATA_URL,
        width: 800,
        height: 600,
        url: 'https://www.baidu.com/',
        title: '百度一下，你就知道',
      }),
    ),
    setBrowserInspectMode: vi.fn<ElloDesktopBridge['setBrowserInspectMode']>(
      (_id, enabled) => Promise.resolve(makeSnap({ inspect_mode: enabled })),
    ),
    syncBrowserComments: vi.fn<ElloDesktopBridge['syncBrowserComments']>(
      (_id, comments) => Promise.resolve({ syncedCount: comments.length }),
    ),
    focusBrowserComment: vi.fn<ElloDesktopBridge['focusBrowserComment']>(() =>
      Promise.resolve({ focused: true }),
    ),
    onAgentCursor: vi.fn<ElloDesktopBridge['onAgentCursor']>((cb) => {
      onCursor = cb;
      return () => {
        onCursor = null;
      };
    }),
    onHandoffRequired: vi.fn<ElloDesktopBridge['onHandoffRequired']>((cb) => {
      onHandoff = cb;
      return () => {
        onHandoff = null;
      };
    }),
    onTabUpdated: vi.fn<ElloDesktopBridge['onTabUpdated']>((cb) => {
      onTabUpdated = cb;
      return () => {
        onTabUpdated = null;
      };
    }),
    onElementCommentAdded: vi.fn<ElloDesktopBridge['onElementCommentAdded']>(
      (cb) => {
        onElementCommentAdded = cb;
        return () => {
          onElementCommentAdded = null;
        };
      },
    ),
    onElementCommentUpdated: vi.fn<
      ElloDesktopBridge['onElementCommentUpdated']
    >((cb) => {
      onElementCommentUpdated = cb;
      return () => {
        onElementCommentUpdated = null;
      };
    }),
    onElementCommentDeleted: vi.fn<
      ElloDesktopBridge['onElementCommentDeleted']
    >((cb) => {
      onElementCommentDeleted = cb;
      return () => {
        onElementCommentDeleted = null;
      };
    }),
    onQuitHoldPrompt: vi.fn<ElloDesktopBridge['onQuitHoldPrompt']>(
      () => () => undefined,
    ),
    onProxySseEvent: vi.fn<ElloDesktopBridge['onProxySseEvent']>(
      () => () => undefined,
    ),
    onNotificationClick: vi.fn<ElloDesktopBridge['onNotificationClick']>(
      () => () => undefined,
    ),
  };

  let currentHostRect = {
    x: 320,
    y: 84,
    left: 320,
    top: 84,
    right: 960,
    bottom: 804,
    width: 640,
    height: 720,
  };
  const setHostRect = (next: {
    left: number;
    top: number;
    width: number;
    height: number;
  }) => {
    currentHostRect = {
      x: next.left,
      y: next.top,
      left: next.left,
      top: next.top,
      right: next.left + next.width,
      bottom: next.top + next.height,
      width: next.width,
      height: next.height,
    };
  };
  const origGetBoundingClientRect = HTMLElement.prototype.getBoundingClientRect;
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
    function (this: HTMLElement): DOMRect {
      if (this.hasAttribute('data-browser-host')) {
        return {
          ...currentHostRect,
          toJSON: () => currentHostRect,
        };
      }
      return origGetBoundingClientRect.call(this);
    },
  );

  window.elloDesktop = bridge;
  return {
    bridge,
    makeSnap,
    setHostRect,
    emitCursor: (ev: BrowserAgentCursorEvent) => onCursor?.(ev),
    emitHandoff: (ev: BrowserHandoffEvent) => onHandoff?.(ev),
    emitTabUpdated: (snap: BrowserTabSnapshot) => onTabUpdated?.(snap),
    emitElementCommentAdded: (ev: BrowserElementCommentEvent) =>
      onElementCommentAdded?.(ev),
    emitElementCommentUpdated: (ev: BrowserElementCommentUpdatedEvent) =>
      onElementCommentUpdated?.(ev),
    emitElementCommentDeleted: (ev: BrowserElementCommentDeletedEvent) =>
      onElementCommentDeleted?.(ev),
  };
}

describe('BrowserTab', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
    getComposerDraftsActions().clearDraft(draftKey('s1'));
  });

  afterEach(() => {
    delete window.elloDesktop;
    getComposerDraftsActions().clearDraft(draftKey('s1'));
    vi.restoreAllMocks();
  });

  it('renders single-row Antigravity toolbar with exactly 3 right actions, no jargon, and Dev Server pills on empty state', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_nav01"
        initialUrl=""
        devServers={[
          {
            port: 5173,
            host: 'localhost',
            url: 'http://localhost:5173',
            processName: 'vite',
          },
          {
            port: 3000,
            host: 'localhost',
            url: 'http://localhost:3000',
            processName: 'next',
          },
        ]}
      />,
    );

    // Exactly 3 action buttons on the right of the single-row toolbar
    const rightActions = screen.getByTestId('browser-toolbar-actions');
    expect(within(rightActions).getAllByRole('button')).toHaveLength(3);
    expect(screen.queryByText(/persist:ello-profile/)).not.toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: /浏览器配置/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: /开发者工具/ }),
    ).not.toBeInTheDocument();

    // Empty state displays local Dev Server quick-jump pills
    await user.click(screen.getByRole('button', { name: /:3000\s*next/ }));
    const urlInput = screen.getByLabelText('页面地址');
    expect(urlInput).toHaveValue('http://localhost:3000');

    // Pure Web mode without headlessSnapshot shows honest guidance with actionable buttons and never exposes internal dev commands
    const webGuidance = screen.getByTestId('browser-web-guidance');
    expect(webGuidance).toHaveTextContent('http://localhost:3000');
    expect(webGuidance.textContent).not.toMatch(
      /\bpnpm\b|\bdesktop:dev\b|\bvite\b/i,
    );
    expect(
      within(webGuidance).getByRole('button', { name: '在新标签页打开' }),
    ).toBeInTheDocument();
    expect(
      within(webGuidance).getByRole('button', { name: '复制地址' }),
    ).toBeInTheDocument();

    // Enter navigates to HTTPS URL and updates trust icon; Back/Forward works
    fireEvent.change(urlInput, { target: { value: 'example.com/docs' } });
    fireEvent.keyDown(urlInput, { key: 'Enter' });
    expect(urlInput).toHaveValue('https://example.com/docs');
    expect(screen.getByLabelText('HTTPS 安全连接')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '后退' }));
    expect(urlInput).toHaveValue('http://localhost:3000');
    await user.click(screen.getByRole('button', { name: '前进' }));
    expect(urlInput).toHaveValue('https://example.com/docs');

    // Form 3-state validation: invalid URL shows alert onBlur, clears immediately once fixed
    await user.click(urlInput);
    fireEvent.change(urlInput, { target: { value: 'not a url' } });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    await user.tab();
    expect(screen.getByRole('alert')).toHaveTextContent('请输入有效的网址');
    fireEvent.change(urlInput, { target: { value: 'localhost:5173' } });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('attaches real screenshot directly to session draft and receives in-page element comments without polluting draft.text', async () => {
    const user = userEvent.setup();
    const {
      bridge,
      makeSnap,
      emitCursor,
      emitHandoff,
      emitTabUpdated,
      emitElementCommentAdded,
      emitElementCommentUpdated,
      emitElementCommentDeleted,
    } = installMockElectronBridge();

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_test01"
        initialUrl="http://localhost:5173"
      />,
    );

    expect(screen.getByTestId('browser-tab')).toHaveAttribute(
      'data-browser-mode',
      'desktop',
    );
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenCalledWith(
        'btab_test01',
        expect.objectContaining({ visible: true }),
      );
    });
    expect(bridge.createBrowserTab).toHaveBeenCalledTimes(1);

    // Navigate to baidu.com without recreating tab
    const urlInput = screen.getByLabelText('页面地址');
    fireEvent.change(urlInput, { target: { value: 'baidu.com' } });
    fireEvent.keyDown(urlInput, { key: 'Enter' });
    await waitFor(() => {
      expect(bridge.navigateBrowserTab).toHaveBeenCalledWith(
        'btab_test01',
        'https://baidu.com',
      );
    });
    expect(bridge.createBrowserTab).toHaveBeenCalledTimes(1);

    // Desktop Back invokes ONLY goBrowserHistory
    const navCallsBeforeBack = vi.mocked(bridge.navigateBrowserTab).mock.calls
      .length;
    await user.click(screen.getByRole('button', { name: '后退' }));
    await waitFor(() => {
      expect(bridge.goBrowserHistory).toHaveBeenCalledWith(
        'btab_test01',
        'back',
      );
    });
    expect(vi.mocked(bridge.navigateBrowserTab).mock.calls.length).toBe(
      navCallsBeforeBack,
    );

    // 1. Camera button captures PNG screenshot directly into session draft attachments (zero dialog)
    await user.click(screen.getByTestId('browser-screenshot-btn'));
    await waitFor(() => {
      expect(bridge.captureBrowserScreenshot).toHaveBeenCalledWith(
        'btab_test01',
        undefined,
      );
    });
    const draftAfterShot = getComposerDraftsState().drafts[draftKey('s1')];
    expect(draftAfterShot?.attachments).toHaveLength(1);
    expect(draftAfterShot?.attachments[0]?.kind).toBe('image');
    expect(draftAfterShot?.attachments[0]?.name).toMatch(
      /^screenshot-www\.baidu\.com-\d{6}\.png$/,
    );

    // 2. Inspect button activates Closed Shadow DOM picker with localized popover labels
    const inspectBtn = screen.getByTestId('browser-inspect-btn');
    await user.click(inspectBtn);
    await waitFor(() => {
      expect(bridge.setBrowserInspectMode).toHaveBeenCalledWith(
        'btab_test01',
        true,
        {
          placeholder: '添加批注…',
          cancelLabel: '取消',
          submitLabel: '添加批注',
          deleteLabel: '删除',
          saveLabel: '保存批注',
        },
      );
    });
    expect(inspectBtn).toHaveAttribute('aria-pressed', 'true');

    // Picking an element flips toolbar toggle immediately back to inactive
    act(() => {
      emitTabUpdated(makeSnap({ inspect_mode: false }));
    });
    expect(inspectBtn).toHaveAttribute('aria-pressed', 'false');

    // Submitting comment in-page pushes comment into draft.browserComments WITHOUT modifying draft.text
    act(() => {
      emitElementCommentAdded({
        id: 'bcmt_abc123',
        browser_tab_id: 'btab_test01',
        url: 'https://www.baidu.com/',
        pageTitle: '百度一下，你就知道',
        faviconUrl: 'https://www.baidu.com/favicon.ico',
        tagName: 'input',
        idAttr: 'su',
        className: 'bg s_btn',
        cssSelector: 'input#su',
        textSnippet: '百度一下',
        rect: { x: 420, y: 210, width: 108, height: 44 },
        comment: '把按钮改成圆角 8px',
        screenshotDataUrl: SAMPLE_PNG_DATA_URL,
        createdAt: '2026-12-02T08:00:00.000Z',
      });
    });

    const draftAfterComment = getComposerDraftsState().drafts[draftKey('s1')];
    expect(draftAfterComment?.text).toBe('');
    expect(draftAfterComment?.browserComments).toHaveLength(1);
    expect(draftAfterComment?.browserComments?.[0]?.cssSelector).toBe(
      'input#su',
    );
    expect(draftAfterComment?.browserComments?.[0]?.comment).toBe(
      '把按钮改成圆角 8px',
    );
    await waitFor(() => {
      expect(bridge.syncBrowserComments).toHaveBeenCalled();
    });

    // Requesting comment edit focuses pin; bidirectional update & delete sync back to store
    act(() => {
      getOverlaysActions().requestBrowserCommentEdit(
        'https://www.baidu.com/',
        'bcmt_abc123',
      );
    });
    await waitFor(() => {
      expect(bridge.focusBrowserComment).toHaveBeenCalledWith(
        'btab_test01',
        'bcmt_abc123',
        expect.objectContaining({ saveLabel: '保存批注' }),
      );
    });

    act(() => {
      emitElementCommentUpdated({
        browser_tab_id: 'btab_test01',
        id: 'bcmt_abc123',
        comment: '改成 12px 圆角',
      });
    });
    expect(
      getComposerDraftsState().drafts[draftKey('s1')]?.browserComments?.[0]
        ?.comment,
    ).toBe('改成 12px 圆角');

    act(() => {
      emitElementCommentDeleted({
        browser_tab_id: 'btab_test01',
        id: 'bcmt_abc123',
      });
    });
    expect(
      getComposerDraftsState().drafts[draftKey('s1')]?.browserComments,
    ).toHaveLength(0);

    // Native browser occlusion ref-count (e.g. Lightbox open/close) hides & restores WebContentsView
    act(() => {
      getOverlaysActions().pushNativeBrowserOcclusion();
    });
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_test01',
        expect.objectContaining({ visible: false }),
      );
    });
    act(() => {
      getOverlaysActions().popNativeBrowserOcclusion();
    });
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_test01',
        expect.objectContaining({ visible: true }),
      );
    });

    // 3. DOM dialog overlay hides native WebContentsView and restores on close
    const dialog = document.createElement('div');
    dialog.setAttribute('role', 'dialog');
    dialog.setAttribute('data-state', 'open');
    document.body.appendChild(dialog);
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_test01',
        expect.objectContaining({ visible: false }),
      );
    });
    dialog.remove();
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_test01',
        expect.objectContaining({ visible: true }),
      );
    });

    // 4. Live Electron agent_cursor & handoff_required events render overlays
    act(() => {
      emitCursor({
        browser_tab_id: 'btab_test01',
        x: 50,
        y: 40,
        action: 'click',
        label: 'Clicking Submit',
      });
      emitHandoff({
        browser_tab_id: 'btab_test01',
        reason: 'passkey',
        origin: 'https://github.com',
      });
    });
    expect(await screen.findByTestId('browser-agent-cursor')).toHaveTextContent(
      'Clicking Submit',
    );
    expect(await screen.findByTestId('browser-handoff-banner')).toHaveAttribute(
      'data-browser-tab-id',
      'btab_test01',
    );
  });

  it('renders honest Headless fallback viewport in Web mode with interactive snapshot elements', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_web01"
        initialUrl="http://localhost:5173"
        headlessSnapshot={{
          url: 'http://localhost:5173',
          title: 'Local App',
          capturedAt: '09:30:00',
          summary: 'Captured 1 interactive control.',
          elements: [
            {
              ref: 'e1',
              role: 'link',
              name: 'Open Settings',
              href: 'http://localhost:5173/settings',
            },
          ],
        }}
        onHeadlessElementSelect={onSelect}
      />,
    );

    expect(screen.getByTestId('browser-tab')).toHaveAttribute(
      'data-browser-mode',
      'headless',
    );
    await user.click(screen.getByRole('button', { name: /Open Settings/ }));
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(screen.getByLabelText('页面地址')).toHaveValue(
      'http://localhost:5173/settings',
    );
  });

  it('handles Needs You handoff Continue Agent and Cancel actions in both zh-CN and en', async () => {
    const user = userEvent.setup();
    const onContinue = vi.fn();
    const onCancel = vi.fn();

    getPrefsActions().setLocale('en');
    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_auth01"
        initialUrl="https://github.com/login"
        handoff={{
          browser_tab_id: 'btab_auth01',
          reason: 'passkey',
          origin: 'https://github.com',
        }}
        onHandoffContinue={onContinue}
        onHandoffCancel={onCancel}
      />,
    );

    const banner = screen.getByTestId('browser-handoff-banner');
    expect(banner.className).toContain('security-surface');
    expect(banner.className).not.toContain('warning-surface');
    expect(
      within(banner).getByTestId('browser-handoff-warning-dot').className,
    ).toContain('bg-warning-dot');
    expect(banner).toHaveTextContent('Needs You');
    expect(banner).toHaveTextContent('Passkey / biometric auth');
    expect(banner).toHaveTextContent('github.com');
    expect(banner.textContent).not.toContain('https://github.com');

    await user.click(screen.getByRole('button', { name: 'Continue Agent' }));
    expect(onContinue).toHaveBeenCalledWith(
      expect.objectContaining({
        browser_tab_id: 'btab_auth01',
        reason: 'passkey',
      }),
    );
    expect(
      screen.queryByTestId('browser-handoff-banner'),
    ).not.toBeInTheDocument();
  });

  it('handles Needs You handoff Cancel action cleanly', async () => {
    const user = userEvent.setup();
    const onCancel = vi.fn();

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_captcha01"
        initialUrl="https://checkout.example.com"
        handoff={{
          browser_tab_id: 'btab_captcha01',
          reason: 'captcha',
          origin: 'https://checkout.example.com',
        }}
        onHandoffCancel={onCancel}
      />,
    );

    expect(screen.getByTestId('browser-handoff-banner')).toHaveTextContent(
      '需要你接管',
    );
    await user.click(screen.getByRole('button', { name: '取消' }));
    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(
      screen.queryByTestId('browser-handoff-banner'),
    ).not.toBeInTheDocument();
  });

  it('keeps WebContentsView visible for data-ello-allow-native-browser popovers while hiding for regular dialogs', async () => {
    const { bridge } = installMockElectronBridge();

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_overlay_guard"
        initialUrl="https://example.com"
      />,
    );

    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenCalledWith(
        'btab_overlay_guard',
        expect.objectContaining({ visible: true }),
      );
    });
    vi.mocked(bridge.setBrowserTabBounds).mockClear();

    // Opening left-pane BrowserCommentsPopover (role="dialog" + data-ello-allow-native-browser="true") must NOT hide WebContentsView
    const popover = document.createElement('div');
    popover.setAttribute('role', 'dialog');
    popover.setAttribute('data-state', 'open');
    popover.setAttribute('data-ello-allow-native-browser', 'true');
    vi.useFakeTimers();
    try {
      document.body.appendChild(popover);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(30);
      });
    } finally {
      vi.useRealTimers();
    }
    expect(bridge.setBrowserTabBounds).not.toHaveBeenCalledWith(
      'btab_overlay_guard',
      expect.objectContaining({ visible: false }),
    );
    popover.remove();

    // Opening a regular full-window modal dialog MUST hide WebContentsView and restore it on close
    const modal = document.createElement('div');
    modal.setAttribute('role', 'dialog');
    modal.setAttribute('data-state', 'open');
    document.body.appendChild(modal);
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenCalledWith(
        'btab_overlay_guard',
        expect.objectContaining({ visible: false }),
      );
    });
    modal.remove();
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenCalledWith(
        'btab_overlay_guard',
        expect.objectContaining({ visible: true }),
      );
    });
  });

  it('keeps WebContentsView visible and nativeBrowserOccludedCount at 0 when real BrowserCommentsPopover opens', async () => {
    const user = userEvent.setup();
    const { bridge } = installMockElectronBridge();

    renderWithProviders(
      <div>
        <ControlledBrowserTab
          sessionId="s1"
          browserTabId="btab_real_comments_popover"
          initialUrl="https://example.com"
        />
        <BrowserCommentsPopover
          items={[
            {
              id: 'cmt-real-1',
              url: 'https://example.com/pricing',
              pageTitle: 'Pricing',
              cssSelector: 'button.cta',
              textSnippet: 'Start free trial',
              comment: 'Tighten button padding',
            },
          ]}
          trigger={
            <button type="button" data-testid="real-comments-trigger">
              Open comments
            </button>
          }
          onJumpToSite={vi.fn()}
        />
      </div>,
    );

    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenCalledWith(
        'btab_real_comments_popover',
        expect.objectContaining({ visible: true }),
      );
    });
    vi.mocked(bridge.setBrowserTabBounds).mockClear();

    await user.click(screen.getByTestId('real-comments-trigger'));

    const realPopover = await screen.findByTestId('browser-comments-popover');
    expect(realPopover).toHaveAttribute(
      'data-ello-allow-native-browser',
      'true',
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    vi.useFakeTimers();
    try {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(30);
      });
    } finally {
      vi.useRealTimers();
    }

    expect(bridge.setBrowserTabBounds).not.toHaveBeenCalledWith(
      'btab_real_comments_popover',
      expect.objectContaining({ visible: false }),
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('real-comments-trigger'));
    await waitFor(() => {
      expect(
        screen.queryByTestId('browser-comments-popover'),
      ).not.toBeInTheDocument();
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('toggles nativeBrowserOccludedCount symmetrically for toolbar more menu and exposes external open + detach DevTools', async () => {
    const user = userEvent.setup();
    const { bridge } = installMockElectronBridge();

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_menu01"
        initialUrl="http://localhost:5173"
      />,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('browser-more-btn'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByTestId('browser-menu-devtools'));
    await waitFor(() => {
      expect(bridge.openDevTools).toHaveBeenCalledWith('btab_menu01', true);
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('browser-more-btn'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.click(screen.getByTestId('browser-menu-external'));
    await waitFor(() => {
      expect(bridge.openExternalUrl).toHaveBeenCalledWith(
        'http://localhost:5173',
      );
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('supports multiple browser sub-tabs with browser_tab_id switching and closing', async () => {
    const user = userEvent.setup();
    const { bridge } = installMockElectronBridge();

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_primary"
        initialUrl="http://localhost:5173"
      />,
    );

    // Single tab hides sub-tab strip
    expect(screen.queryByTestId('browser-subtabs')).not.toBeInTheDocument();

    // Open a new sub-tab via toolbar more menu
    await user.click(screen.getByTestId('browser-more-btn'));
    await user.click(screen.getByTestId('browser-menu-new-tab'));

    const subTabsStrip = screen.getByTestId('browser-subtabs');
    const activeTabId = screen
      .getByTestId('browser-tab')
      .getAttribute('data-browser-tab-id');
    expect(activeTabId).toMatch(/^btab_/);
    expect(activeTabId).not.toBe('btab_primary');

    const primaryTabBtn = within(subTabsStrip).getByTestId(
      'browser-subtab-btab_primary',
    );
    const secondTabBtn = within(subTabsStrip).getByTestId(
      `browser-subtab-${activeTabId ?? ''}`,
    );
    expect(secondTabBtn).toHaveAttribute('aria-current', 'page');

    // Switch back to first sub-tab
    await user.click(primaryTabBtn);
    expect(screen.getByTestId('browser-tab')).toHaveAttribute(
      'data-browser-tab-id',
      'btab_primary',
    );
    expect(screen.getByLabelText('页面地址')).toHaveValue(
      'http://localhost:5173',
    );

    // Close second sub-tab
    await user.click(
      screen.getByTestId(`browser-subtab-close-${activeTabId ?? ''}`),
    );
    await waitFor(() => {
      expect(bridge.closeBrowserTab).toHaveBeenCalledWith(activeTabId);
    });
    expect(screen.queryByTestId('browser-subtabs')).not.toBeInTheDocument();
  });

  it('handles atomic takeover, 409 epoch conflict sync, and handoff resume via handoffApi', async () => {
    const user = userEvent.setup();
    const handoffApi: BrowserHandoffApi = {
      getTab: vi.fn(),
      takeover: vi.fn<BrowserHandoffApi['takeover']>().mockResolvedValueOnce({
        conflicted: true,
        tab: {
          browser_tab_id: 'btab_ctrl01',
          control_owner: 'human',
          control_epoch: 5,
          handoff_active: true,
          handoff_inbox_item_id: null,
        },
      }),
      resume: vi.fn<BrowserHandoffApi['resume']>().mockResolvedValueOnce({
        conflicted: false,
        tab: {
          browser_tab_id: 'btab_ctrl01',
          control_owner: 'agent',
          control_epoch: 6,
          handoff_active: false,
          handoff_inbox_item_id: null,
        },
        resolved_inbox_item_id: null,
      }),
    };

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_ctrl01"
        initialUrl="http://localhost:5173"
        initialControlOwner="agent"
        initialControlEpoch={2}
        agentActive
        handoffApi={handoffApi}
      />,
    );

    const agentBar = screen.getByTestId('browser-agent-control-bar');
    expect(agentBar).toHaveAttribute('data-control-owner', 'agent');
    expect(agentBar).toHaveAttribute('data-control-epoch', '2');

    // Click takeover -> returns 409 conflicted -> smoothly syncs to human + epoch 5
    await user.click(screen.getByTestId('browser-takeover-btn'));
    expect(handoffApi.takeover).toHaveBeenCalledWith({
      browserTabId: 'btab_ctrl01',
      expectedControlEpoch: 2,
    });

    const humanBanner = await screen.findByTestId('browser-handoff-banner');
    expect(humanBanner).toHaveAttribute('data-control-owner', 'human');
    expect(humanBanner).toHaveAttribute('data-control-epoch', '5');

    // Click resume -> hands back to agent + epoch 6
    await user.click(screen.getByTestId('browser-handoff-resume-btn'));
    expect(handoffApi.resume).toHaveBeenCalledWith({
      browserTabId: 'btab_ctrl01',
      action: 'completed',
      expectedControlEpoch: 5,
    });

    const syncedAgentBar = await screen.findByTestId(
      'browser-agent-control-bar',
    );
    expect(syncedAgentBar).toHaveAttribute('data-control-epoch', '6');
  });

  it('renders quiet recoverable empty states for port offline and renderer crash with terminal and change-url actions', async () => {
    const user = userEvent.setup();
    const onOpenTerminal = vi.fn();

    const first = renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_err01"
        initialUrl="http://localhost:4173"
        modeOverride="desktop"
        initialError={{
          code: 'ERR_CONNECTION_REFUSED',
          url: 'http://localhost:4173',
        }}
        onOpenTerminal={onOpenTerminal}
      />,
    );

    const errorStage = screen.getByTestId('browser-error-stage');
    expect(errorStage).toHaveAttribute('data-error-kind', 'port_offline');
    expect(errorStage).toHaveTextContent('本地服务尚未启动');

    await user.click(screen.getByTestId('browser-error-terminal-btn'));
    expect(onOpenTerminal).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('browser-error-change-url-btn'));
    expect(screen.getByLabelText('页面地址')).toHaveFocus();

    first.unmount();

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_err02"
        initialUrl="https://staging.ello.dev"
        modeOverride="desktop"
        initialError={{
          code: 'ERR_RENDERER_CRASHED',
          url: 'https://staging.ello.dev',
        }}
      />,
    );
    expect(screen.getByTestId('browser-error-stage')).toHaveAttribute(
      'data-error-kind',
      'crashed',
    );
    expect(screen.getByTestId('browser-error-stage')).toHaveTextContent(
      '页面进程已意外终止',
    );
  });

  it('hides native WebContentsView when usePaneActive() is false and restores when active again', async () => {
    const user = userEvent.setup();
    const { bridge } = installMockElectronBridge();

    function PaneToggleHarness() {
      const [active, setActive] = useState(true);
      return (
        <>
          <button
            type="button"
            data-testid="toggle-pane-active"
            onClick={() => {
              setActive((prev) => !prev);
            }}
          >
            toggle
          </button>
          <PaneActiveContext.Provider value={active}>
            <ControlledBrowserTab
              sessionId="s1"
              browserTabId="btab_pane01"
              initialUrl="http://localhost:5173"
            />
          </PaneActiveContext.Provider>
        </>
      );
    }

    renderWithProviders(<PaneToggleHarness />);

    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_pane01',
        expect.objectContaining({ visible: true }),
      );
    });

    await user.click(screen.getByTestId('toggle-pane-active'));
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_pane01',
        expect.objectContaining({ visible: false }),
      );
    });

    await user.click(screen.getByTestId('toggle-pane-active'));
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_pane01',
        expect.objectContaining({ visible: true }),
      );
    });
  });

  it('exits early and hides native WebContentsView when ResizeObserver reports zero width or height', async () => {
    const { bridge, setHostRect } = installMockElectronBridge();
    let observedCallback: ResizeObserverCallback | null = null;
    class MockResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        observedCallback = cb;
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal('ResizeObserver', MockResizeObserver);

    try {
      renderWithProviders(
        <ControlledBrowserTab
          sessionId="s1"
          browserTabId="btab_resize01"
          initialUrl="http://localhost:5173"
        />,
      );

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_resize01',
          expect.objectContaining({ visible: true }),
        );
      });

      const hostEl = document.querySelector('[data-browser-host]');
      expect(hostEl).not.toBeNull();
      setHostRect({ left: 320, top: 84, width: 0, height: 600 });

      act(() => {
        const entry = {
          target: hostEl,
          contentRect: { width: 0, height: 600 },
        } as unknown as ResizeObserverEntry;
        observedCallback?.([entry], {} as ResizeObserver);
      });

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_resize01',
          { x: 0, y: 0, width: 0, height: 0, visible: false },
        );
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('keeps native WebContentsView hidden when ResizeObserver fires during an active loadError state', async () => {
    const { bridge, makeSnap, emitTabUpdated } = installMockElectronBridge();
    let observedCallback: ResizeObserverCallback | null = null;
    class MockResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        observedCallback = cb;
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal('ResizeObserver', MockResizeObserver);

    try {
      renderWithProviders(
        <ControlledBrowserTab
          sessionId="s1"
          browserTabId="btab_err_resize"
          initialUrl="http://localhost:4173"
        />,
      );

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_err_resize',
          expect.objectContaining({ visible: true }),
        );
      });

      act(() => {
        emitTabUpdated(
          makeSnap({
            browser_tab_id: 'btab_err_resize',
            url: 'http://localhost:4173',
            load_error: {
              code: 'ERR_CONNECTION_REFUSED',
              message: 'Connection refused',
              url: 'http://localhost:4173',
            },
          }),
        );
      });

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_err_resize',
          { x: 0, y: 0, width: 0, height: 0, visible: false },
        );
      });

      vi.mocked(bridge.setBrowserTabBounds).mockClear();

      const hostEl = document.querySelector('[data-browser-host]');
      vi.useFakeTimers();
      try {
        act(() => {
          const entry = {
            target: hostEl,
            contentRect: { width: 480, height: 640 },
          } as unknown as ResizeObserverEntry;
          observedCallback?.([entry], {} as ResizeObserver);
        });

        // 错误态下即使宿主 ResizeObserver 触发并刷过多个 rAF 帧，也绝不错误恢复 visible: true
        await act(async () => {
          await vi.advanceTimersByTimeAsync(120);
        });
      } finally {
        vi.useRealTimers();
      }
      expect(bridge.setBrowserTabBounds).not.toHaveBeenCalledWith(
        'btab_err_resize',
        expect.objectContaining({ visible: true }),
      );
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('emits updated setBrowserTabBounds when hostEl shifts horizontally on sidebar collapse/expand with unchanged width/height, and zeroes bounds on unmount', async () => {
    const { bridge, setHostRect } = installMockElectronBridge();
    const observedElements: Element[] = [];
    let observedCallback: ResizeObserverCallback | null = null;
    class MockResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        observedCallback = cb;
      }
      observe(el: Element) {
        observedElements.push(el);
      }
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal('ResizeObserver', MockResizeObserver);

    getPrefsActions().setSidebarCollapsed(false);

    try {
      const rendered = renderWithProviders(
        <div data-testid="bots-workspace-pane">
          <aside data-landmark="sidebar" />
          <div data-landmark="main">
            <ControlledBrowserTab
              sessionId="s1"
              browserTabId="btab_drift01"
              initialUrl="http://localhost:5173"
            />
          </div>
        </div>,
      );

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_drift01',
          { x: 320, y: 84, width: 640, height: 720, visible: true },
        );
      });

      // 除 hostEl 自身外，亦必须监听左侧栏与文档根节点等布局容器
      const sidebarEl = document.querySelector('[data-landmark="sidebar"]');
      expect(sidebarEl).not.toBeNull();
      expect(observedElements).toContain(sidebarEl);
      expect(observedElements).toContain(document.documentElement);

      vi.mocked(bridge.setBrowserTabBounds).mockClear();

      // 模拟左侧栏折叠：hostEl 宽高仍为 640x720，仅 left 从 320 平移至 68
      setHostRect({ left: 68, top: 84, width: 640, height: 720 });
      act(() => {
        getPrefsActions().setSidebarCollapsed(true);
      });

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_drift01',
          { x: 68, y: 84, width: 640, height: 720, visible: true },
        );
      });

      // 模拟侧栏展开（仅 sidebar ResizeObserver 触发宽度变化，hostEl 宽高不变仅 left 移回 320）
      vi.mocked(bridge.setBrowserTabBounds).mockClear();
      setHostRect({ left: 320, top: 84, width: 640, height: 720 });
      act(() => {
        const sidebarEntry = {
          target: sidebarEl,
          contentRect: { width: 252, height: 800 },
        } as unknown as ResizeObserverEntry;
        observedCallback?.([sidebarEntry], {} as ResizeObserver);
      });

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_drift01',
          { x: 320, y: 84, width: 640, height: 720, visible: true },
        );
      });

      // 卸载时立即归零 bounds，绝不残留在对话区上方
      vi.mocked(bridge.setBrowserTabBounds).mockClear();
      rendered.unmount();
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_drift01',
        { x: 0, y: 0, width: 0, height: 0, visible: false },
      );
    } finally {
      getPrefsActions().setSidebarCollapsed(false);
      vi.unstubAllGlobals();
    }
  });

  it('guards handoff actions with synchronous lock, catches cancel errors, and preserves handoff banner on 409 when still active', async () => {
    const user = userEvent.setup();
    let resolveTakeover:
      | ((val: Awaited<ReturnType<BrowserHandoffApi['takeover']>>) => void)
      | null = null;
    const handoffApi: BrowserHandoffApi = {
      getTab: vi.fn(),
      takeover: vi.fn<BrowserHandoffApi['takeover']>(
        () =>
          new Promise((resolve) => {
            resolveTakeover = resolve;
          }),
      ),
      resume: vi
        .fn<BrowserHandoffApi['resume']>()
        .mockRejectedValueOnce(new Error('network blip'))
        .mockResolvedValueOnce({
          conflicted: true,
          tab: {
            browser_tab_id: 'btab_guard01',
            control_owner: 'human',
            control_epoch: 9,
            handoff_active: true,
            handoff_inbox_item_id: 'inb_still_pending',
          },
        }),
    };

    const first = renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_guard01"
        initialUrl="http://localhost:5173"
        initialControlOwner="agent"
        initialControlEpoch={1}
        agentActive
        handoffApi={handoffApi}
      />,
    );

    const takeoverBtn = screen.getByTestId('browser-takeover-btn');
    // Double-click in rapid succession should only invoke takeover once
    await user.click(takeoverBtn);
    await user.click(takeoverBtn);
    expect(handoffApi.takeover).toHaveBeenCalledTimes(1);

    act(() => {
      resolveTakeover?.({
        conflicted: false,
        tab: {
          browser_tab_id: 'btab_guard01',
          control_owner: 'human',
          control_epoch: 2,
          handoff_active: true,
          handoff_inbox_item_id: null,
        },
      });
    });

    await screen.findByTestId('browser-handoff-banner');

    // First cancel rejects -> handled gracefully without unhandled rejection, banner stays visible
    await user.click(screen.getByTestId('browser-handoff-cancel-btn'));
    await waitFor(() => {
      expect(handoffApi.resume).toHaveBeenCalledTimes(1);
    });
    expect(screen.getByTestId('browser-handoff-banner')).toBeInTheDocument();

    // Second resume returns 409 with handoff_active still true -> banner preserved and synced to epoch 9
    await user.click(screen.getByTestId('browser-handoff-resume-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('browser-handoff-banner')).toHaveAttribute(
        'data-control-epoch',
        '9',
      );
    });

    first.unmount();
  });

  it('routes element comments to draftKeyOverride (draft sub-session) without leaking to Home sessionId', async () => {
    const mock = installMockElectronBridge();
    const draftKey = 'draft:tab-sub-42';

    const { unmount } = renderWithProviders(
      <ControlledBrowserTab
        sessionId="sess_home_bot2"
        draftKeyOverride={draftKey}
        browserTabId="btab_draft42"
        initialUrl="http://localhost:5173"
      />,
    );

    await waitFor(() => {
      expect(mock.bridge.onElementCommentAdded).toHaveBeenCalled();
    });

    act(() => {
      mock.emitElementCommentAdded({
        browser_tab_id: 'btab_draft42',
        id: 'cmt-draft-1',
        url: 'http://localhost:5173',
        pageTitle: 'Draft Preview',
        faviconUrl: '',
        tagName: 'button',
        idAttr: 'cta',
        className: 'btn',
        cssSelector: '#cta',
        textSnippet: 'Start Now',
        rect: { x: 10, y: 20, width: 100, height: 32 },
        comment: '把这个按钮改成主色调',
        screenshotDataUrl: '',
        createdAt: '2026-12-12T10:00:00Z',
      });
    });

    const drafts = getComposerDraftsState().drafts;
    expect(drafts[draftKey]?.browserComments).toHaveLength(1);
    expect(drafts[draftKey]?.browserComments?.[0]?.comment).toBe(
      '把这个按钮改成主色调',
    );
    expect(drafts['sess_home_bot2']?.browserComments ?? []).toHaveLength(0);

    act(() => {
      mock.emitElementCommentUpdated({
        browser_tab_id: 'btab_draft42',
        id: 'cmt-draft-1',
        comment: '更新后的草稿批注',
      });
    });
    expect(
      getComposerDraftsState().drafts[draftKey]?.browserComments?.[0]?.comment,
    ).toBe('更新后的草稿批注');

    act(() => {
      mock.emitElementCommentDeleted({
        browser_tab_id: 'btab_draft42',
        id: 'cmt-draft-1',
      });
    });
    expect(
      getComposerDraftsState().drafts[draftKey]?.browserComments ?? [],
    ).toHaveLength(0);

    unmount();
  });

  it('displays compact bot/action/reason attribution without raw rule codes and renders BrowserDownloadBanner for agent downloads', async () => {
    const user = userEvent.setup();
    const onAllow = vi.fn();
    const onBlock = vi.fn();

    const { unmount } = renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_pay01"
        initialUrl="https://billing.stripe.com/checkout"
        handoff={{
          browser_tab_id: 'btab_pay01',
          reason: 'payment',
          category: 'payment',
          reason_label: 'RULE_PAYMENT_INTERCEPT_V2',
          trigger_action: 'click',
          initiated_by_bot_name: '@coder',
          domain: 'billing.stripe.com',
          origin: 'https://billing.stripe.com',
        }}
      />,
    );

    const banner = screen.getByTestId('browser-handoff-banner');
    expect(banner).toHaveClass('security-surface');
    expect(banner).toHaveTextContent('coder');
    expect(banner.textContent).not.toContain('@coder');
    expect(banner).toHaveTextContent('click');
    expect(banner).toHaveTextContent('命中支付确认规则');
    expect(banner.textContent).not.toContain('RULE_PAYMENT_INTERCEPT_V2');
    unmount();

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_dl01"
        initialUrl="https://github.com/releases"
        handoff={{
          browser_tab_id: 'btab_dl01',
          reason: 'permission',
          category: 'download',
          trigger_action: 'download',
          initiated_by_bot_name: '@coder',
          domain: 'github.com',
          origin: 'https://github.com',
          filename: 'report-2026.csv',
          size_bytes: 1_468_006,
        }}
        onHandoffContinue={onAllow}
        onHandoffCancel={onBlock}
      />,
    );

    const dlBanner = screen.getByTestId('browser-download-banner');
    expect(dlBanner).toHaveClass('security-surface');
    expect(dlBanner).toHaveTextContent('确认下载文件');
    expect(dlBanner).toHaveTextContent('coder');
    expect(dlBanner).toHaveTextContent('report-2026.csv');
    expect(dlBanner).toHaveTextContent('1.4 MB');
    await user.click(screen.getByTestId('browser-download-allow-btn'));
    expect(onAllow).toHaveBeenCalledTimes(1);
  });

  it('routes local desktop download allow/block to desktop IPC resolveBrowserDownload and never calls server /resume', async () => {
    const user = userEvent.setup();
    const resolveBrowserDownload = vi.fn().mockResolvedValue({
      ok: true,
      download_id: 'dl_local_1',
      decision: 'allow',
      reason: 'resolved',
    });
    const { bridge } = installMockElectronBridge();
    bridge.resolveBrowserDownload = resolveBrowserDownload;

    const handoffApi: BrowserHandoffApi = {
      getTab: vi.fn().mockResolvedValue({
        browser_tab_id: 'btab_dl_ipc',
        control_owner: 'agent',
        control_epoch: 0,
      }),
      takeover: vi.fn(),
      resume: vi.fn(),
    };

    const { unmount } = renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_dl_ipc"
        initialUrl="https://github.com/releases"
        handoffApi={handoffApi}
        handoff={{
          browser_tab_id: 'btab_dl_ipc',
          download_id: 'dl_local_1',
          reason: 'permission',
          category: 'download',
          trigger_action: 'download',
          initiated_by_bot_name: 'coder',
          domain: 'github.com',
          origin: 'https://github.com',
          filename: 'release.tar.gz',
          size_bytes: 2_048_000,
          inbox_item_id: null,
        }}
      />,
    );

    await user.click(screen.getByTestId('browser-download-allow-btn'));
    await waitFor(() => {
      expect(resolveBrowserDownload).toHaveBeenCalledWith(
        'btab_dl_ipc',
        'dl_local_1',
        'allow',
      );
    });
    expect(handoffApi.resume).not.toHaveBeenCalled();
    expect(
      screen.queryByTestId('browser-download-banner'),
    ).not.toBeInTheDocument();
    unmount();

    resolveBrowserDownload.mockResolvedValueOnce({
      ok: true,
      download_id: 'dl_local_2',
      decision: 'cancel',
      reason: 'resolved',
    });

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_dl_ipc"
        initialUrl="https://github.com/releases"
        handoffApi={handoffApi}
        handoff={{
          browser_tab_id: 'btab_dl_ipc',
          download_id: 'dl_local_2',
          reason: 'permission',
          category: 'download',
          trigger_action: 'download',
          initiated_by_bot_name: 'coder',
          domain: 'github.com',
          origin: 'https://github.com',
          filename: 'blocked.bin',
          size_bytes: 512,
          inbox_item_id: null,
        }}
      />,
    );

    await user.click(screen.getByTestId('browser-download-block-btn'));
    await waitFor(() => {
      expect(resolveBrowserDownload).toHaveBeenCalledWith(
        'btab_dl_ipc',
        'dl_local_2',
        'cancel',
      );
    });
    expect(handoffApi.resume).not.toHaveBeenCalled();
    expect(
      screen.queryByTestId('browser-download-banner'),
    ).not.toBeInTheDocument();
  });

  it('forces setBrowserTabBounds resync on fontSize changes across 12/13/14/15/18 even when CSS rect stays identical, and keeps hidden tab hidden', async () => {
    const { bridge, setHostRect } = installMockElectronBridge();
    getPrefsActions().setFontSize(14);
    setHostRect({ left: 817, top: 71, width: 524, height: 1073 });

    try {
      renderWithProviders(
        <ControlledBrowserTab
          sessionId="s1"
          browserTabId="btab_zoom_resync"
          initialUrl="http://localhost:5173"
        />,
      );

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_zoom_resync',
          { x: 817, y: 71, width: 524, height: 1073, visible: true },
        );
      });

      // 即使宿主 CSS 矩形数值巧合完全不变，切换 fontSize (15 -> 18 -> 13 -> 12 -> 14) 也必须清除去重缓存并强制重发
      for (const nextSize of [15, 18, 13, 12, 14]) {
        vi.mocked(bridge.setBrowserTabBounds).mockClear();
        act(() => {
          getPrefsActions().setFontSize(nextSize);
        });
        await waitFor(() => {
          expect(bridge.setBrowserTabBounds).toHaveBeenCalledWith(
            'btab_zoom_resync',
            { x: 817, y: 71, width: 524, height: 1073, visible: true },
          );
        });
      }

      // 遮挡隐藏态（如打开设置弹窗调字号）下切换 fontSize 绝不得误把原生视图重新显露出来
      act(() => {
        getOverlaysActions().pushNativeBrowserOcclusion();
      });
      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_zoom_resync',
          { x: 0, y: 0, width: 0, height: 0, visible: false },
        );
      });

      vi.mocked(bridge.setBrowserTabBounds).mockClear();
      act(() => {
        getPrefsActions().setFontSize(16);
      });
      expect(bridge.setBrowserTabBounds).not.toHaveBeenCalledWith(
        'btab_zoom_resync',
        expect.objectContaining({ visible: true }),
      );

      act(() => {
        getOverlaysActions().popNativeBrowserOcclusion();
      });
      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_zoom_resync',
          { x: 817, y: 71, width: 524, height: 1073, visible: true },
        );
      });
    } finally {
      getPrefsActions().setFontSize(14);
    }
  });

  it('renders a non-jittering absolute object-cover freeze frame slot in BrowserViewportStage only for valid image data URLs', async () => {
    const user = userEvent.setup();
    const noop = () => undefined;

    function FreezeFrameHarness() {
      const hostRef = createRef<HTMLDivElement>();
      const [freezeFrame, setFreezeFrame] = useState<string | null | undefined>(
        undefined,
      );
      return (
        <>
          <button
            type="button"
            data-testid="freeze-set-invalid"
            onClick={() => {
              setFreezeFrame('javascript:alert(1)');
            }}
          >
            invalid
          </button>
          <button
            type="button"
            data-testid="freeze-set-valid"
            onClick={() => {
              setFreezeFrame(SAMPLE_PNG_DATA_URL);
            }}
          >
            valid
          </button>
          <button
            type="button"
            data-testid="freeze-clear"
            onClick={() => {
              setFreezeFrame(null);
            }}
          >
            clear
          </button>
          <BrowserViewportStage
            hostRef={hostRef}
            browserTabId="btab_freeze_ui"
            mode="desktop"
            url="http://localhost:5173"
            loading={false}
            slowLoading={false}
            error={null}
            devServers={[]}
            agentCursor={null}
            headlessSnapshot={null}
            freezeFrameDataUrl={freezeFrame}
            onJumpToUrl={noop}
            onRetry={noop}
            onStopLoading={noop}
            onCopyUrl={noop}
            onOpenExternal={noop}
          />
        </>
      );
    }

    render(<FreezeFrameHarness />);

    // 1. 缺省不传 freezeFrameDataUrl 时完全向后兼容，不渲染冻结帧槽
    expect(
      screen.queryByTestId('browser-freeze-frame'),
    ).not.toBeInTheDocument();

    // 2. 非法协议或空白字符串安全忽略，不渲染潜在危险 src
    await user.click(screen.getByTestId('freeze-set-invalid'));
    expect(
      screen.queryByTestId('browser-freeze-frame'),
    ).not.toBeInTheDocument();

    // 3. 合法 data:image/* 冻结帧以脱离文档流的 absolute inset-0 object-cover 铺满呈现，避免布局抖动
    await user.click(screen.getByTestId('freeze-set-valid'));
    const freezeImg = screen.getByTestId('browser-freeze-frame');
    expect(freezeImg.tagName).toBe('IMG');
    expect(freezeImg).toHaveAttribute('src', SAMPLE_PNG_DATA_URL);
    expect(freezeImg).toHaveAttribute('alt', '');
    expect(freezeImg).toHaveAttribute('aria-hidden', 'true');
    expect(freezeImg).toHaveAttribute('decoding', 'sync');
    expect(freezeImg).toHaveAttribute('draggable', 'false');
    expect(freezeImg.className).toContain('absolute');
    expect(freezeImg.className).toContain('inset-0');
    expect(freezeImg.className).toContain('object-cover');
    expect(freezeImg.className).toContain('pointer-events-none');

    // 4. 动画结束清除 freezeFrameDataUrl 后立即卸载静态帧，宿主容器保持完整无抖动
    await user.click(screen.getByTestId('freeze-clear'));
    expect(
      screen.queryByTestId('browser-freeze-frame'),
    ).not.toBeInTheDocument();
  });

  it('captures Electron freeze frame before hiding WebContentsView on occlusion and cancels stale captures on restore', async () => {
    const { bridge } = installMockElectronBridge();
    let resolveCapture:
      | ((
          value: { dataUrl: string; width: number; height: number } | null,
        ) => void)
      | null = null;
    const captureBrowserFreezeFrame = vi.fn<
      NonNullable<ElloDesktopBridge['captureBrowserFreezeFrame']>
    >(
      () =>
        new Promise((resolve) => {
          resolveCapture = resolve;
        }),
    );
    bridge.captureBrowserFreezeFrame = captureBrowserFreezeFrame;

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_freeze_live"
        initialUrl="http://localhost:5173"
      />,
    );

    await waitFor(() => {
      expect(bridge.createBrowserTab).toHaveBeenCalledTimes(1);
    });
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_freeze_live',
        expect.objectContaining({ visible: true }),
      );
    });

    // 1. 遮挡开始（如侧栏 hover-peek / 全局一叠 / 弹窗）：先触发冻结帧 IPC，在截图完成前保持原生视图未被提前隐藏
    act(() => {
      getOverlaysActions().pushNativeBrowserOcclusion();
    });
    await waitFor(() => {
      expect(captureBrowserFreezeFrame).toHaveBeenCalledWith(
        'btab_freeze_live',
      );
    });
    expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
      'btab_freeze_live',
      expect.objectContaining({ visible: true }),
    );

    // 2. 冻结帧返回：渲染静态冻结帧图并随后隐藏原生 WebContentsView
    act(() => {
      resolveCapture?.({
        dataUrl: SAMPLE_PNG_DATA_URL,
        width: 520,
        height: 640,
      });
    });
    expect(await screen.findByTestId('browser-freeze-frame')).toHaveAttribute(
      'src',
      SAMPLE_PNG_DATA_URL,
    );
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_freeze_live',
        expect.objectContaining({ visible: false }),
      );
    });

    // 3. 解除遮挡：同步恢复原生 WebContentsView 并移除静态冻结帧
    act(() => {
      getOverlaysActions().popNativeBrowserOcclusion();
    });
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_freeze_live',
        expect.objectContaining({ visible: true }),
      );
    });
    expect(screen.queryByTestId('browser-freeze-frame')).toBeNull();

    // 4. 在途捕获未返回前就解除遮挡：迟到的捕获结果必须被忽略，绝不把已恢复的原生视图误隐藏
    resolveCapture = null;
    act(() => {
      getOverlaysActions().pushNativeBrowserOcclusion();
    });
    await waitFor(() => {
      expect(captureBrowserFreezeFrame).toHaveBeenCalledTimes(2);
    });
    act(() => {
      getOverlaysActions().popNativeBrowserOcclusion();
    });
    act(() => {
      resolveCapture?.({
        dataUrl: SAMPLE_PNG_DATA_URL,
        width: 520,
        height: 640,
      });
    });
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_freeze_live',
        expect.objectContaining({ visible: true }),
      );
    });
    expect(screen.queryByTestId('browser-freeze-frame')).toBeNull();
  });

  it('force-hides WebContentsView when tab deactivates during an in-flight freeze capture even after a dropped layout hide', async () => {
    const user = userEvent.setup();
    const { bridge, setHostRect } = installMockElectronBridge();
    let observedCallback: ResizeObserverCallback | null = null;
    class MockResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        observedCallback = cb;
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal('ResizeObserver', MockResizeObserver);

    let resolveCapture:
      | ((
          value: { dataUrl: string; width: number; height: number } | null,
        ) => void)
      | null = null;
    bridge.captureBrowserFreezeFrame = vi.fn<
      NonNullable<ElloDesktopBridge['captureBrowserFreezeFrame']>
    >(
      () =>
        new Promise((resolve) => {
          resolveCapture = resolve;
        }),
    );

    function Harness() {
      const [active, setActive] = useState(true);
      return (
        <>
          <button
            type="button"
            data-testid="deactivate-pane-btn"
            onClick={() => {
              setActive(false);
            }}
          >
            deactivate
          </button>
          <PaneActiveContext.Provider value={active}>
            <ControlledBrowserTab
              sessionId="s1"
              browserTabId="btab_freeze_switch"
              initialUrl="http://localhost:5173"
            />
          </PaneActiveContext.Provider>
        </>
      );
    }

    try {
      renderWithProviders(<Harness />);

      await waitFor(() => {
        expect(bridge.createBrowserTab).toHaveBeenCalledTimes(1);
        expect(bridge.setBrowserTabBounds).toHaveBeenCalledTimes(2);
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_freeze_switch',
          expect.objectContaining({ visible: true }),
        );
      });

      // 1. 遮挡触发在途冻结捕获
      act(() => {
        getOverlaysActions().pushNativeBrowserOcclusion();
      });
      await waitFor(() => {
        expect(bridge.captureBrowserFreezeFrame).toHaveBeenCalledTimes(1);
      });

      // 2. 捕获尚未返回时 ResizeObserver 报零尺寸触发中间隐藏（被在途保护拦截，但不能污染去重缓存）
      const hostEl = document.querySelector('[data-browser-host]');
      setHostRect({ left: 320, top: 84, width: 0, height: 600 });
      act(() => {
        const entry = {
          target: hostEl,
          contentRect: { width: 0, height: 600 },
        } as unknown as ResizeObserverEntry;
        observedCallback?.([entry], {} as ResizeObserver);
      });

      // 3. 在途期间直接切页（paneActive=false）：必须强制下发 visible: false，绝不被去重吞掉
      await user.click(screen.getByTestId('deactivate-pane-btn'));
      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_freeze_switch',
          { x: 0, y: 0, width: 0, height: 0, visible: false },
        );
      });

      // 4. 迟到的捕获返回也不得再污染状态
      act(() => {
        resolveCapture?.({
          dataUrl: SAMPLE_PNG_DATA_URL,
          width: 520,
          height: 640,
        });
      });
      expect(screen.queryByTestId('browser-freeze-frame')).toBeNull();
    } finally {
      while (getOverlaysState().nativeBrowserOccludedCount > 0) {
        getOverlaysActions().popNativeBrowserOcclusion();
      }
      vi.unstubAllGlobals();
    }
  });

  it('falls back to the 280ms timeout to hide WebContentsView when requestAnimationFrame is paused after freeze capture resolves', async () => {
    const { bridge } = installMockElectronBridge();
    let resolveCapture:
      | ((
          value: { dataUrl: string; width: number; height: number } | null,
        ) => void)
      | null = null;
    bridge.captureBrowserFreezeFrame = vi.fn<
      NonNullable<ElloDesktopBridge['captureBrowserFreezeFrame']>
    >(
      () =>
        new Promise((resolve) => {
          resolveCapture = resolve;
        }),
    );

    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_freeze_raf_paused"
        initialUrl="http://localhost:5173"
      />,
    );

    await waitFor(() => {
      expect(bridge.createBrowserTab).toHaveBeenCalledTimes(1);
      expect(bridge.setBrowserTabBounds).toHaveBeenCalledTimes(2);
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_freeze_raf_paused',
        expect.objectContaining({ visible: true }),
      );
    });

    const origRaf = globalThis.requestAnimationFrame;
    const origCancelRaf = globalThis.cancelAnimationFrame;
    // 模拟窗口休眠/后台标签下 rAF 暂停（只返回句柄永不回调）
    vi.stubGlobal('requestAnimationFrame', () => 9999);
    vi.stubGlobal('cancelAnimationFrame', () => undefined);
    vi.useFakeTimers();

    try {
      act(() => {
        getOverlaysActions().pushNativeBrowserOcclusion();
      });
      expect(bridge.captureBrowserFreezeFrame).toHaveBeenCalledTimes(1);

      await act(async () => {
        resolveCapture?.({
          dataUrl: SAMPLE_PNG_DATA_URL,
          width: 520,
          height: 640,
        });
        await Promise.resolve();
      });
      expect(screen.getByTestId('browser-freeze-frame')).toHaveAttribute(
        'src',
        SAMPLE_PNG_DATA_URL,
      );

      // 推进 280ms 兜底定时器：即使 rAF 未执行，原生视口仍必须按时隐藏
      await act(async () => {
        await vi.advanceTimersByTimeAsync(290);
      });
      expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
        'btab_freeze_raf_paused',
        { x: 0, y: 0, width: 0, height: 0, visible: false },
      );
    } finally {
      vi.useRealTimers();
      vi.stubGlobal('requestAnimationFrame', origRaf);
      vi.stubGlobal('cancelAnimationFrame', origCancelRaf);
      while (getOverlaysState().nativeBrowserOccludedCount > 0) {
        getOverlaysActions().popNativeBrowserOcclusion();
      }
    }
  });

  it('observes document.body without subtree:true so deep chat streaming mutations never trigger full-document overlay rescans while Radix portals still toggle visibility', async () => {
    const { bridge } = installMockElectronBridge();
    const observeCalls: Array<{
      target: Node;
      options: MutationObserverInit | undefined;
    }> = [];
    const OriginalMutationObserver = globalThis.MutationObserver;
    class TrackingMutationObserver extends OriginalMutationObserver {
      override observe(target: Node, options?: MutationObserverInit): void {
        observeCalls.push({ target, options });
        super.observe(target, options);
      }
    }
    vi.stubGlobal('MutationObserver', TrackingMutationObserver);

    const appRoot = document.createElement('div');
    appRoot.id = 'root';
    document.body.appendChild(appRoot);

    try {
      const rendered = renderWithProviders(
        <ControlledBrowserTab
          sessionId="s1"
          browserTabId="btab_narrow_mo"
          initialUrl="http://localhost:5173"
        />,
      );

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_narrow_mo',
          expect.objectContaining({ visible: true }),
        );
      });

      // document.body 绝不得开启 subtree: true 监听
      const bodyObserve = observeCalls.find(
        (call) => call.target === document.body,
      );
      expect(bodyObserve).toBeDefined();
      expect(bodyObserve?.options?.childList).toBe(true);
      expect(bodyObserve?.options?.subtree).not.toBe(true);

      const queryAllSpy = vi.spyOn(document.body, 'querySelectorAll');
      vi.mocked(bridge.setBrowserTabBounds).mockClear();

      // 模拟左栏 AI 流式输出高频向 #root 与组件容器内插入大量文本节点，绝不触发全站扫描或反复重算 bounds
      const chatPane = document.createElement('div');
      appRoot.appendChild(chatPane);
      for (let i = 0; i < 50; i += 1) {
        const span = document.createElement('span');
        span.textContent = `token-${i}`;
        chatPane.appendChild(span);
        const insideContainer = document.createElement('span');
        insideContainer.textContent = `local-${i}`;
        rendered.container.appendChild(insideContainer);
      }
      await new Promise((resolve) => {
        requestAnimationFrame(() => {
          resolve(undefined);
        });
      });

      expect(queryAllSpy).not.toHaveBeenCalled();
      expect(bridge.setBrowserTabBounds).not.toHaveBeenCalled();

      // 直接挂载于 document.body 的 Radix Portal 弹窗打开与 data-state 切换仍精准隐藏/恢复原生视图
      const portal = document.createElement('div');
      portal.setAttribute('data-radix-portal', '');
      const dialog = document.createElement('div');
      dialog.setAttribute('role', 'dialog');
      dialog.setAttribute('data-state', 'open');
      portal.appendChild(dialog);
      document.body.appendChild(portal);

      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_narrow_mo',
          expect.objectContaining({ visible: false }),
        );
      });

      dialog.setAttribute('data-state', 'closed');
      await waitFor(() => {
        expect(bridge.setBrowserTabBounds).toHaveBeenLastCalledWith(
          'btab_narrow_mo',
          expect.objectContaining({ visible: true }),
        );
      });

      portal.remove();
      queryAllSpy.mockRestore();
    } finally {
      appRoot.remove();
      vi.stubGlobal('MutationObserver', OriginalMutationObserver);
    }
  });

  it('calls navigateBrowserTab when external url prop updates on a reused Electron BrowserTab', async () => {
    const { bridge } = installMockElectronBridge();

    function Host() {
      const [currentUrl, setCurrentUrl] = useState(
        'file:///tmp/repo/first.html',
      );
      return (
        <>
          <button
            type="button"
            data-testid="switch-browser-url"
            onClick={() => {
              setCurrentUrl('file:///tmp/repo/second.html');
            }}
          >
            switch
          </button>
          <BrowserTab
            browserTabId="btab_reuse"
            sessionId="sess_1"
            url={currentUrl}
            allowedLocalRoot="/tmp/repo"
            onUrlChange={() => undefined}
          />
        </>
      );
    }

    const shell = createTestShell();
    renderWithProviders(<Host />, { shell });

    await waitFor(() => {
      expect(bridge.createBrowserTab).toHaveBeenCalledTimes(1);
    });
    expect(vi.mocked(bridge.createBrowserTab).mock.calls[0]?.[0]).toMatchObject(
      {
        browserTabId: 'btab_reuse',
        url: 'file:///tmp/repo/first.html',
        allowedLocalRoot: '/tmp/repo',
      },
    );

    fireEvent.click(screen.getByTestId('switch-browser-url'));

    await waitFor(() => {
      expect(bridge.navigateBrowserTab).toHaveBeenCalledWith(
        'btab_reuse',
        'file:///tmp/repo/second.html',
        '/tmp/repo',
      );
    });
  });
});
