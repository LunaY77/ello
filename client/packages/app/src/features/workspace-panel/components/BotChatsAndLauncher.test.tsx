import { fireEvent, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  classifyUrlTrust,
  formatCompactHost,
  parseBrowserAddress,
} from './browser-types';
import { BrowserTab } from './BrowserTab';
import { NewTabLauncher } from './NewTabLauncher';

import type { ElloDesktopBridge } from '@/lib/desktop';
import {
  botSpaceKey,
  buildPersistedWorkbenchSpaces,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  sanitizeWorkbenchSpacesSnapshot,
} from '@/store/workbench';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Wave 1 R2 B1: BrowserTab external URL sync, file:// address parsing, NewTabLauncher & Workbench persistence', () => {
  beforeEach(() => {
    resetWorkbenchState();
  });

  afterEach(() => {
    delete window.elloDesktop;
  });

  it('parses, classifies, and formats file:// URLs cleanly in browser-types', () => {
    expect(parseBrowserAddress('file:///tmp/demo-repo/index.html')).toBe(
      'file:///tmp/demo-repo/index.html',
    );
    expect(classifyUrlTrust('file:///tmp/demo-repo/index.html')).toBe('file');
    expect(formatCompactHost('file:///tmp/demo-repo/index.html')).toBe(
      'demo-repo/index.html',
    );
  });

  it('calls navigateDesktopBrowserTab when external url prop updates on a reused Electron BrowserTab', async () => {
    const createBrowserTab = vi.fn<ElloDesktopBridge['createBrowserTab']>(
      (opts) =>
        Promise.resolve({
          browser_tab_id: opts?.browserTabId ?? 'btab_reuse',
          profile_id: 'default',
          partition_key: 'persist:ello-profile-default',
          url: opts?.url ?? '',
          title: 'Page 1',
          can_go_back: false,
          can_go_forward: false,
          devtools_open: false,
          visible: true,
          bounds: { x: 0, y: 0, width: 800, height: 600 },
        }),
    );
    const navigateBrowserTab = vi.fn<ElloDesktopBridge['navigateBrowserTab']>(
      (id, url) =>
        Promise.resolve({
          browser_tab_id: id,
          profile_id: 'default',
          partition_key: 'persist:ello-profile-default',
          url,
          title: 'Page 2',
          can_go_back: true,
          can_go_forward: false,
          devtools_open: false,
          visible: true,
          bounds: { x: 0, y: 0, width: 800, height: 600 },
        }),
    );

    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      createBrowserTab,
      navigateBrowserTab,
      setBrowserTabBounds: vi.fn(() => Promise.resolve({} as never)),
      syncBrowserComments: vi.fn(() => Promise.resolve({ syncedCount: 0 })),
      onAgentCursor: vi.fn(() => () => undefined),
      onHandoffRequired: vi.fn(() => () => undefined),
      onTabUpdated: vi.fn(() => () => undefined),
      onElementCommentAdded: vi.fn(() => () => undefined),
      onElementCommentUpdated: vi.fn(() => () => undefined),
      onElementCommentDeleted: vi.fn(() => () => undefined),
    } as unknown as ElloDesktopBridge;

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
      expect(createBrowserTab).toHaveBeenCalledTimes(1);
    });
    expect(createBrowserTab.mock.calls[0]?.[0]).toMatchObject({
      browserTabId: 'btab_reuse',
      url: 'file:///tmp/repo/first.html',
      allowedLocalRoot: '/tmp/repo',
    });

    // External prop update on reused BrowserTab must invoke navigateBrowserTab!
    fireEvent.click(screen.getByTestId('switch-browser-url'));

    await waitFor(() => {
      expect(navigateBrowserTab).toHaveBeenCalledWith(
        'btab_reuse',
        'file:///tmp/repo/second.html',
        '/tmp/repo',
      );
    });
  });

  it('opens transient launcher tab without persisting it, promotes in-place, and drops legacy preview tabs on sanitize', () => {
    const actions = getWorkbenchActions();
    actions.activateBotSpace('bot_1', 'Home');
    const launcher = actions.openLauncherTab('bot_1', 'primary', '新标签页');
    expect(launcher.id).toBe('launcher:primary');
    expect(launcher.kind).toBe('launcher');

    // Persisted snapshot strips transient launcher tabs
    const persisted = buildPersistedWorkbenchSpaces(getWorkbenchState());
    expect(
      persisted.spacesByKey[botSpaceKey('bot_1')]?.primary.tabs.some(
        (t) => t.kind === 'launcher',
      ),
    ).toBe(false);

    // Promote launcher in-place keeps slot index cleanly
    actions.promoteLauncherTab('bot_1', launcher.id, {
      id: 'browser:btab_1',
      kind: 'browser',
      browserTabId: 'btab_1',
      title: 'index.html',
      url: 'file:///tmp/repo/index.html',
    });
    const tabs =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_1')]?.primary.tabs ?? [];
    expect(tabs.some((t) => t.kind === 'launcher')).toBe(false);
    expect(tabs[1]?.kind).toBe('browser');

    // Sanitizer drops stale 'preview' tabs and accepts 'chats' inspectorTab
    const hydrated = sanitizeWorkbenchSpacesSnapshot({
      version: 2,
      activeSpaceKey: 'bot:bot_1',
      lastBotSpaceKey: 'bot:bot_1',
      inspectorTab: 'chats',
      spacesByKey: {
        'bot:bot_1': {
          primary: {
            tabs: [
              { id: 'home:bot_1', kind: 'home', pinned: true, title: 'Home' },
              {
                id: 'preview:old.html',
                kind: 'preview',
                title: 'old.html',
                filePath: 'old.html',
              },
            ],
            activeTabId: 'preview:old.html',
          },
          secondary: null,
          splitRatio: 0.5,
          focusedPane: 'primary',
        },
      },
    });
    expect(hydrated.inspectorTab).toBe('chats');
    expect(
      hydrated.spacesByKey['bot:bot_1']?.primary.tabs.some(
        (t) => (t.kind as string) === 'preview',
      ),
    ).toBe(false);
  });

  it('NewTabLauncher shows Open URL row on URL input and promotes launcher to BrowserTab on Enter', () => {
    const actions = getWorkbenchActions();
    actions.activateBotSpace('bot_launch', 'Home');
    const launcher = actions.openLauncherTab(
      'bot_launch',
      'primary',
      '新标签页',
    );

    const shell = createTestShell();
    renderWithProviders(
      <NewTabLauncher
        botId="bot_launch"
        launcherTabId={launcher.id}
        targetPane="primary"
        worktreeId={null}
      />,
      { shell },
    );

    const input = screen.getByTestId('new-tab-launcher-input');
    fireEvent.change(input, { target: { value: 'localhost:5173' } });
    expect(screen.getByTestId('launcher-row-open-url')).toBeInTheDocument();

    fireEvent.keyDown(input, { key: 'Enter' });
    const tabs =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_launch')]?.primary
        .tabs ?? [];
    expect(tabs.some((t) => t.kind === 'launcher')).toBe(false);
    expect(
      tabs.some(
        (t) => t.kind === 'browser' && t.url === 'http://localhost:5173',
      ),
    ).toBe(true);
  });

  it('NewTabLauncher forwards contextSessionId and worktreeId to promoted File/Terminal tabs and preserves them across persistence', () => {
    const actions = getWorkbenchActions();
    actions.activateBotSpace('bot_wt', 'Home');
    actions.openSessionTab({
      botId: 'bot_wt',
      sessionId: 'sess_child_wt',
      title: 'Bound Child Session',
      pane: 'primary',
    });
    const launcher = actions.openLauncherTab('bot_wt', 'primary', '新标签页');
    expect(launcher.returnTabId).toBe('session:sess_child_wt');

    const shell = createTestShell();
    renderWithProviders(
      <NewTabLauncher
        botId="bot_wt"
        launcherTabId={launcher.id}
        targetPane="primary"
        contextSessionId="sess_child_wt"
        worktreeId="wt_demo_1"
        worktreePath="/tmp/demo-repo"
      />,
      { shell },
    );

    fireEvent.click(screen.getByTestId('launcher-row-open-file'));
    const promotedFile = getWorkbenchState().spacesByKey[
      botSpaceKey('bot_wt')
    ]?.primary.tabs.find((t) => t.kind === 'file');
    expect(promotedFile).toMatchObject({
      kind: 'file',
      sessionId: 'sess_child_wt',
      worktreeId: 'wt_demo_1',
    });

    // Persistence sanitize round-trip retains worktreeId & sessionId on tool tabs
    const persisted = buildPersistedWorkbenchSpaces(getWorkbenchState());
    const rehydrated = sanitizeWorkbenchSpacesSnapshot(persisted);
    const hydratedFile = rehydrated.spacesByKey[
      botSpaceKey('bot_wt')
    ]?.primary.tabs.find((t) => t.kind === 'file');
    expect(hydratedFile).toMatchObject({
      kind: 'file',
      sessionId: 'sess_child_wt',
      worktreeId: 'wt_demo_1',
    });

    // Even when a caller promotes launcher -> terminal without explicit sessionId,
    // promoteLauncherTab inherits sessionId from launcher.returnTabId automatically
    actions.openSessionTab({
      botId: 'bot_wt',
      sessionId: 'sess_child_wt',
      title: 'Bound Child Session',
      pane: 'primary',
    });
    const launcher2 = actions.openLauncherTab('bot_wt', 'primary', '新标签页');
    actions.promoteLauncherTab('bot_wt', launcher2.id, {
      id: 'term:term_1',
      kind: 'terminal',
      terminalId: 'term_1',
      title: 'Terminal',
      worktreeId: 'wt_demo_1',
    });
    const promotedTerm = getWorkbenchState().spacesByKey[
      botSpaceKey('bot_wt')
    ]?.primary.tabs.find((t) => t.id === 'term:term_1');
    expect(promotedTerm).toMatchObject({
      kind: 'terminal',
      sessionId: 'sess_child_wt',
      worktreeId: 'wt_demo_1',
    });
  });
});
