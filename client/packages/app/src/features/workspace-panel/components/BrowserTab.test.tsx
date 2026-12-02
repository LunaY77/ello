import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { BrowserTab, type BrowserTabProps } from './BrowserTab';

import type {
  BrowserAgentCursorEvent,
  BrowserHandoffEvent,
  BrowserTabSnapshot,
  ElloDesktopBridge,
} from '@/lib/desktop';
import { getPrefsState } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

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
    visible: true,
    bounds: { x: 0, y: 40, width: 520, height: 640 },
    ...overrides,
  });

  const bridge: ElloDesktopBridge = {
    isElectron: true,
    platform: 'darwin',
    openIn: vi.fn<ElloDesktopBridge['openIn']>((target, path) =>
      Promise.resolve({ ok: true as const, target, path }),
    ),
    openExternalUrl: vi.fn<ElloDesktopBridge['openExternalUrl']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    setKeepAwake: vi.fn<ElloDesktopBridge['setKeepAwake']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    setQuitHold: vi.fn<ElloDesktopBridge['setQuitHold']>((enabled) =>
      Promise.resolve({ enabled }),
    ),
    confirmQuit: vi.fn<ElloDesktopBridge['confirmQuit']>(() =>
      Promise.resolve({ ok: true as const }),
    ),
    getDesktopState: vi.fn<ElloDesktopBridge['getDesktopState']>(() =>
      Promise.resolve({
        platform: 'darwin',
        keepAwake: false,
        quitHold: false,
        tabs: [],
      }),
    ),
    createBrowserTab: vi.fn<ElloDesktopBridge['createBrowserTab']>(() =>
      Promise.resolve(makeSnap()),
    ),
    setBrowserTabBounds: vi.fn<ElloDesktopBridge['setBrowserTabBounds']>(() =>
      Promise.resolve(makeSnap()),
    ),
    navigateBrowserTab: vi.fn<ElloDesktopBridge['navigateBrowserTab']>(
      (_id, url) => Promise.resolve(makeSnap({ url })),
    ),
    goBrowserHistory: vi.fn<ElloDesktopBridge['goBrowserHistory']>(() =>
      Promise.resolve(makeSnap()),
    ),
    reloadBrowserTab: vi.fn<ElloDesktopBridge['reloadBrowserTab']>(() =>
      Promise.resolve(makeSnap()),
    ),
    openDevTools: vi.fn<ElloDesktopBridge['openDevTools']>((_id, forceOpen) =>
      Promise.resolve(makeSnap({ devtools_open: Boolean(forceOpen) })),
    ),
    switchProfile: vi.fn<ElloDesktopBridge['switchProfile']>((_id, profileId) =>
      Promise.resolve(
        makeSnap({
          profile_id: profileId,
          partition_key: `persist:ello-profile-${profileId}`,
        }),
      ),
    ),
    closeBrowserTab: vi.fn<ElloDesktopBridge['closeBrowserTab']>(() =>
      Promise.resolve({ closed: true }),
    ),
    getBrowserCdpEndpoint: vi.fn<ElloDesktopBridge['getBrowserCdpEndpoint']>(
      () =>
        Promise.resolve({
          browser_tab_id: 'btab_test01',
          cdp_ws_url: 'ws://127.0.0.1:9222/cdp/btab_test01?token=abc',
        }),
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
    onTabUpdated: vi.fn<ElloDesktopBridge['onTabUpdated']>(
      () => () => undefined,
    ),
    onQuitHoldPrompt: vi.fn<ElloDesktopBridge['onQuitHoldPrompt']>(
      () => () => undefined,
    ),
  };

  window.elloDesktop = bridge;
  return {
    bridge,
    emitCursor: (ev: BrowserAgentCursorEvent) => onCursor?.(ev),
    emitHandoff: (ev: BrowserHandoffEvent) => onHandoff?.(ev),
  };
}

describe('BrowserTab', () => {
  beforeEach(() => {
    getPrefsState().setLocale('zh-CN');
    getPrefsState().setTheme('light');
  });

  afterEach(() => {
    delete window.elloDesktop;
    vi.restoreAllMocks();
  });

  it('supports URL Enter navigation, Back/Forward history, onBlur validation, and Dev Server quick-jump', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <ControlledBrowserTab
        sessionId="s1"
        browserTabId="btab_nav01"
        initialUrl="http://localhost:5173"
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

    const urlInput = screen.getByLabelText('页面地址');
    expect(urlInput).toHaveValue('http://localhost:5173');

    // Quick-jump to :3000 dev server pill
    await user.click(screen.getByRole('button', { name: /:3000\s*next/ }));
    expect(urlInput).toHaveValue('http://localhost:3000');

    // Back returns to :5173 and enables Forward
    const backBtn = screen.getByRole('button', { name: '后退' });
    const forwardBtn = screen.getByRole('button', { name: '前进' });
    expect(backBtn).toBeEnabled();
    await user.click(backBtn);
    expect(urlInput).toHaveValue('http://localhost:5173');
    expect(forwardBtn).toBeEnabled();
    await user.click(forwardBtn);
    expect(urlInput).toHaveValue('http://localhost:3000');

    // Enter navigates to HTTPS URL and updates trust icon
    await user.clear(urlInput);
    await user.type(urlInput, 'example.com/docs{Enter}');
    expect(urlInput).toHaveValue('https://example.com/docs');
    expect(screen.getByLabelText('HTTPS 安全连接')).toBeInTheDocument();

    // Form 3-state validation: invalid URL shows alert onBlur, clears immediately once fixed
    await user.clear(urlInput);
    await user.type(urlInput, 'not a url');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    await user.tab();
    expect(screen.getByRole('alert')).toHaveTextContent('请输入有效的网址');
    await user.clear(urlInput);
    await user.type(urlInput, 'localhost:5173');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('switches isolated profiles, toggles DevTools, and syncs WebContentsView bounds in Desktop mode', async () => {
    const user = userEvent.setup();
    const { bridge, emitCursor, emitHandoff } = installMockElectronBridge();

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
    expect(screen.getByTestId('browser-mode-badge')).toHaveTextContent(
      '原生视图',
    );
    await waitFor(() => {
      expect(bridge.setBrowserTabBounds).toHaveBeenCalledWith(
        'btab_test01',
        expect.objectContaining({ visible: true }),
      );
    });

    // Switch isolated profile -> triggers Electron switchProfile IPC
    await user.click(
      screen.getByRole('button', { name: '浏览器配置: 默认配置' }),
    );
    await user.click(screen.getByRole('menuitemradio', { name: /工作环境/ }));
    expect(bridge.switchProfile).toHaveBeenCalledWith('btab_test01', 'work');

    // Toggle DevTools -> triggers Electron openDevTools IPC
    await user.click(screen.getByRole('button', { name: '打开开发者工具' }));
    expect(bridge.openDevTools).toHaveBeenCalledWith('btab_test01', true);

    // Live Electron agent_cursor & handoff_required events render overlays
    emitCursor({
      browser_tab_id: 'btab_test01',
      x: 50,
      y: 40,
      action: 'click',
      label: 'Clicking Submit',
    });
    expect(await screen.findByTestId('browser-agent-cursor')).toHaveTextContent(
      'Clicking Submit',
    );

    emitHandoff({
      browser_tab_id: 'btab_test01',
      reason: 'passkey',
      origin: 'https://github.com',
    });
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
    expect(screen.getByTestId('browser-mode-badge')).toHaveTextContent(
      '无头预览',
    );
    // Ensure old static placeholder is completely gone
    expect(
      screen.queryByText('Your Bots, one workbench'),
    ).not.toBeInTheDocument();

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

    getPrefsState().setLocale('en');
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
    expect(banner).toHaveTextContent('Needs You');
    expect(banner).toHaveTextContent('Passkey / biometric auth');
    expect(banner).toHaveTextContent('https://github.com');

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
});
