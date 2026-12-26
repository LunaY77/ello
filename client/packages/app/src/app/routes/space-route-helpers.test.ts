import { describe, expect, it } from 'vitest';

import {
  resolveCodeWorktreeId,
  resolveCompanionChatDraftKey,
  resolveSessionFileScopeRoots,
  resolveSessionRouteOwnership,
  resolveTabContextSessionId,
  resolveWorkspaceContextSessionId,
} from './space-route-helpers';

import type { Worktree } from '@/lib/api';
import type { BotSpaceLayout } from '@/store/workbench';

describe('space-route-helpers', () => {
  it('never falls back to bots[0] when /s/:sessionId is still loading on first frame', () => {
    const bots = [
      { id: 'bot_a', home_session_id: 'home_a' },
      { id: 'bot_b', home_session_id: 'home_b' },
    ];

    // Unknown session still loading -> strictly botId: null (must NOT pollute bot_a)
    expect(
      resolveSessionRouteOwnership({
        routeSessionId: 'sess_b_side_unloaded',
        routeSession: undefined,
        cachedSessions: [],
        bots,
      }),
    ).toEqual({ botId: null, isHome: false, title: null });

    // Bot B home session resolved synchronously via bots[].home_session_id before useSession returns
    expect(
      resolveSessionRouteOwnership({
        routeSessionId: 'home_b',
        routeSession: undefined,
        cachedSessions: [],
        bots,
      }),
    ).toEqual({ botId: 'bot_b', isHome: true, title: null });

    // Bot B session resolved synchronously via cachedSessions with session_kind === 'home'
    expect(
      resolveSessionRouteOwnership({
        routeSessionId: 'home_b_2',
        routeSession: undefined,
        cachedSessions: [
          {
            id: 'home_b_2',
            bot_id: 'bot_b',
            session_kind: 'home',
            title: 'Beta Home',
          },
        ],
        bots,
      }),
    ).toEqual({ botId: 'bot_b', isHome: true, title: 'Beta Home' });
  });

  it('returns null worktreeId for an unbound bot instead of falling back to bootstrapWorktrees[0]', () => {
    const worktrees: Pick<Worktree, 'id' | 'project_id' | 'is_primary'>[] = [
      { id: 'wt_repo_1', project_id: 'proj_1', is_primary: true },
      { id: 'wt_repo_2', project_id: 'proj_2', is_primary: true },
    ];
    const bots = [
      { id: 'bot_unbound', project_ids: [] },
      { id: 'bot_bound', project_ids: ['proj_2'] },
    ];

    // Unbound bot must get null so CodeBrowserPanel renders "Bind working directory" empty state
    expect(
      resolveCodeWorktreeId({
        contextSession: { worktree_id: null, project_id: null },
        botId: 'bot_unbound',
        bots,
        bootstrapWorktrees: worktrees,
      }),
    ).toBeNull();

    // Bound bot resolves its project's primary worktree
    expect(
      resolveCodeWorktreeId({
        contextSession: { worktree_id: null, project_id: null },
        botId: 'bot_bound',
        bots,
        bootstrapWorktrees: worktrees,
      }),
    ).toBe('wt_repo_2');

    // Explicit session worktree_id wins over bot default
    expect(
      resolveCodeWorktreeId({
        contextSession: { worktree_id: 'wt_repo_1', project_id: 'proj_1' },
        botId: 'bot_bound',
        bots,
        bootstrapWorktrees: worktrees,
      }),
    ).toBe('wt_repo_1');

    // Unbound Home Chat MUST NOT silently fall back to unrelated bot.project_ids[0]
    expect(
      resolveCodeWorktreeId({
        contextSession: {
          id: 'sess_home_1',
          session_kind: 'home',
          worktree_id: null,
          project_id: null,
        },
        botId: 'bot_bound',
        bots,
        bootstrapWorktrees: worktrees,
      }),
    ).toBeNull();

    // Explicit session file-scope root priority order
    expect(
      resolveSessionFileScopeRoots({
        contextSession: {
          id: 'sess_home_1',
          session_kind: 'home',
          worktree_id: null,
          project_id: null,
        },
        botId: 'bot_bound',
        bootstrapWorktrees: worktrees,
      }),
    ).toEqual(['bot_workspace:bot_bound', 'session_scratch:sess_home_1']);

    expect(
      resolveSessionFileScopeRoots({
        contextSession: {
          id: 'sess_wt_1',
          session_kind: 'project',
          worktree_id: 'wt_repo_1',
          project_id: 'proj_1',
        },
        botId: 'bot_bound',
        bootstrapWorktrees: worktrees,
      }),
    ).toEqual([
      'worktree:wt_repo_1',
      'bot_workspace:bot_bound',
      'session_scratch:sess_wt_1',
    ]);
  });

  it('routes split BrowserTab comments to companion draft sub-session draftKey instead of Home', () => {
    const draftTab = {
      id: 'tab_draft_99',
      kind: 'draft' as const,
      title: '新对话',
      botId: 'bot_claude',
    };
    const browserTab = {
      id: 'tab_browser_1',
      kind: 'browser' as const,
      title: 'Preview',
      url: 'http://localhost:5173',
    };

    // Primary draft + secondary browser -> secondary browser binds draft:tab_draft_99
    expect(
      resolveCompanionChatDraftKey({
        pane: 'secondary',
        primaryActiveTab: draftTab,
        secondaryActiveTab: browserTab,
        botId: 'bot_claude',
        homeSessionId: 'sess_home_claude',
        contextSessionId: 'sess_home_claude',
      }),
    ).toBe('draft:tab_draft_99');

    // Symmetric: primary browser + secondary draft -> primary browser also binds draft:tab_draft_99
    expect(
      resolveCompanionChatDraftKey({
        pane: 'primary',
        primaryActiveTab: browserTab,
        secondaryActiveTab: draftTab,
        botId: 'bot_claude',
        homeSessionId: 'sess_home_claude',
        contextSessionId: 'sess_home_claude',
      }),
    ).toBe('draft:tab_draft_99');

    // Unmaterialized home tab binds new:bot:${botId}
    expect(
      resolveCompanionChatDraftKey({
        pane: 'secondary',
        primaryActiveTab: {
          id: 'tab_home',
          kind: 'home',
          title: 'Home',
          botId: 'bot_claude',
        },
        secondaryActiveTab: browserTab,
        botId: 'bot_claude',
        homeSessionId: null,
        contextSessionId: null,
      }),
    ).toBe('new:bot:bot_claude');
  });

  it('preserves bound child session context when primary pane opens NewTabLauncher or promotes to File/Terminal', () => {
    const homeTab = {
      id: 'home:bot_unbound',
      kind: 'home' as const,
      pinned: true,
      title: 'Home',
      botId: 'bot_unbound',
    };
    const childSessionTab = {
      id: 'session:sess_child_wt',
      kind: 'session' as const,
      title: 'Sub-session',
      botId: 'bot_unbound',
      sessionId: 'sess_child_wt',
    };
    const launcherTab = {
      id: 'launcher:primary',
      kind: 'launcher' as const,
      title: '新标签页',
      botId: 'bot_unbound',
      returnTabId: childSessionTab.id,
    };

    // 1) Primary `+` opened from bound child session -> follows returnTabId to sess_child_wt
    const launcherLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, childSessionTab, launcherTab],
        activeTabId: launcherTab.id,
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: launcherLayout,
        primaryActiveTab: launcherTab,
        secondaryActiveTab: null,
        lastActiveSessionId: null,
        homeSessionId: 'sess_home_unbound',
        cachedSessions: [
          { id: 'sess_home_unbound', worktree_id: null, project_id: null },
          { id: 'sess_child_wt', worktree_id: 'wt_repo_1', project_id: 'p1' },
        ],
      }),
    ).toBe('sess_child_wt');

    // 2) Promoted File tab in primary pane without sessionId/returnTabId (e.g. legacy reload)
    //    still resolves bound child session via lastActiveSessionId or open session scan
    const fileTab = {
      id: 'file:README.md',
      kind: 'file' as const,
      title: 'README.md',
      filePath: 'README.md',
    };
    const fileLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, childSessionTab, fileTab],
        activeTabId: fileTab.id,
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: fileLayout,
        primaryActiveTab: fileTab,
        secondaryActiveTab: null,
        lastActiveSessionId: 'sess_child_wt',
        homeSessionId: 'sess_home_unbound',
      }),
    ).toBe('sess_child_wt');

    // 3) Multiple open child sessions without lastActiveSessionId -> prefers bound worktree session
    const unboundChildTab = {
      id: 'session:sess_child_empty',
      kind: 'session' as const,
      title: 'Empty chat',
      botId: 'bot_unbound',
      sessionId: 'sess_child_empty',
    };
    const multiSessionLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, childSessionTab, unboundChildTab, fileTab],
        activeTabId: fileTab.id,
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: multiSessionLayout,
        primaryActiveTab: fileTab,
        secondaryActiveTab: null,
        lastActiveSessionId: null,
        homeSessionId: 'sess_home_unbound',
        cachedSessions: [
          { id: 'sess_home_unbound', worktree_id: null, project_id: null },
          { id: 'sess_child_empty', worktree_id: null, project_id: null },
          { id: 'sess_child_wt', worktree_id: 'wt_repo_1', project_id: 'p1' },
        ],
      }),
    ).toBe('sess_child_wt');

    // 4) Unbound bot with NO child sessions -> still falls back to homeSessionId (keeps F2 empty state)
    const homeOnlyLauncher = {
      ...launcherTab,
      returnTabId: homeTab.id,
    };
    const homeOnlyLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, homeOnlyLauncher],
        activeTabId: homeOnlyLauncher.id,
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: homeOnlyLayout,
        primaryActiveTab: homeOnlyLauncher,
        secondaryActiveTab: null,
        lastActiveSessionId: null,
        homeSessionId: 'sess_home_unbound',
      }),
    ).toBe('sess_home_unbound');

    // 5) Explicitly switching to Home tab stays on homeSessionId
    const homeActiveLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, childSessionTab],
        activeTabId: homeTab.id,
      },
      secondary: null,
      splitRatio: 0.52,
      focusedPane: 'primary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: homeActiveLayout,
        primaryActiveTab: homeTab,
        secondaryActiveTab: null,
        lastActiveSessionId: 'sess_child_wt',
        homeSessionId: 'sess_home_unbound',
      }),
    ).toBe('sess_home_unbound');
  });

  it('returns null contextSessionId when active or companion pane is a draft sub-session so draft comments never leak into Home', () => {
    const homeTab = {
      id: 'home:bot_dev',
      kind: 'home' as const,
      pinned: true,
      title: 'Home',
      botId: 'bot_dev',
    };
    const draftTab = {
      id: 'draft:bot_dev:1',
      kind: 'draft' as const,
      title: '新子会话',
      botId: 'bot_dev',
    };
    const fileTab = {
      id: 'file:README.md',
      kind: 'file' as const,
      title: 'README.md',
      filePath: 'README.md',
      worktreeId: 'wt_repo_1',
    };

    // 1) Primary focused on draft tab -> strictly null (must NOT fall back to homeSessionId)
    const primaryDraftLayout: BotSpaceLayout = {
      primary: { tabs: [homeTab, draftTab], activeTabId: draftTab.id },
      secondary: { tabs: [fileTab], activeTabId: fileTab.id },
      splitRatio: 0.5,
      focusedPane: 'primary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: primaryDraftLayout,
        primaryActiveTab: draftTab,
        secondaryActiveTab: fileTab,
        lastActiveSessionId: 'sess_home_dev',
        homeSessionId: 'sess_home_dev',
      }),
    ).toBeNull();

    // 2) Secondary focused on split CodeBrowserPanel while primary is draft -> strictly null
    const secondaryFileLayout: BotSpaceLayout = {
      ...primaryDraftLayout,
      focusedPane: 'secondary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: secondaryFileLayout,
        primaryActiveTab: draftTab,
        secondaryActiveTab: fileTab,
        lastActiveSessionId: 'sess_home_dev',
        homeSessionId: 'sess_home_dev',
      }),
    ).toBeNull();

    // 3) Single-pane file tab opened from draft via returnTabId -> null context & draft key preserved
    const singlePaneFileTab = { ...fileTab, returnTabId: draftTab.id };
    const singlePaneLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, draftTab, singlePaneFileTab],
        activeTabId: singlePaneFileTab.id,
      },
      secondary: null,
      splitRatio: 0.5,
      focusedPane: 'primary',
    };
    expect(
      resolveWorkspaceContextSessionId({
        layout: singlePaneLayout,
        primaryActiveTab: singlePaneFileTab,
        secondaryActiveTab: null,
        lastActiveSessionId: null,
        homeSessionId: 'sess_home_dev',
      }),
    ).toBeNull();
    expect(
      resolveCompanionChatDraftKey({
        pane: 'primary',
        primaryActiveTab: singlePaneFileTab,
        secondaryActiveTab: null,
        allTabs: singlePaneLayout.primary.tabs,
        botId: 'bot_dev',
        homeSessionId: 'sess_home_dev',
        contextSessionId: null,
      }),
    ).toBe('draft:draft:bot_dev:1');
  });

  it('always binds split file viewer code annotations to the active primary chat context instead of stale tab.sessionId', () => {
    const homeTab = {
      id: 'home:bot_dev',
      kind: 'home' as const,
      pinned: true,
      title: 'Home',
      botId: 'bot_dev',
    };
    const sideSessionTab = {
      id: 'session:sess_side_1',
      kind: 'session' as const,
      title: 'Materialized side chat',
      botId: 'bot_dev',
      sessionId: 'sess_side_1',
    };
    const draftTab = {
      id: 'draft:bot_dev:2',
      kind: 'draft' as const,
      title: 'New draft chat',
      botId: 'bot_dev',
    };
    // File tab originally opened from Home retains stale tab.sessionId = 'sess_home_dev'.
    const fileOpenedFromHome = {
      id: 'file:src/main.ts',
      kind: 'file' as const,
      title: 'main.ts',
      filePath: 'src/main.ts',
      sessionId: 'sess_home_dev',
      worktreeId: 'wt_repo_1',
    };

    // 1) User switches primary pane to materialized side chat -> both primary-focused and
    //    secondary-focused (clicking inside code viewer) resolve to sess_side_1, never Home.
    for (const focusedPane of ['primary', 'secondary'] as const) {
      const splitSideLayout: BotSpaceLayout = {
        primary: {
          tabs: [homeTab, sideSessionTab],
          activeTabId: sideSessionTab.id,
        },
        secondary: {
          tabs: [fileOpenedFromHome],
          activeTabId: fileOpenedFromHome.id,
        },
        splitRatio: 0.5,
        focusedPane,
      };
      const ctxSid = resolveWorkspaceContextSessionId({
        layout: splitSideLayout,
        primaryActiveTab: sideSessionTab,
        secondaryActiveTab: fileOpenedFromHome,
        lastActiveSessionId: 'sess_side_1',
        homeSessionId: 'sess_home_dev',
      });
      expect(ctxSid).toBe('sess_side_1');

      const companionKey = resolveCompanionChatDraftKey({
        pane: 'secondary',
        primaryActiveTab: sideSessionTab,
        secondaryActiveTab: fileOpenedFromHome,
        allTabs: [homeTab, sideSessionTab, fileOpenedFromHome],
        botId: 'bot_dev',
        homeSessionId: 'sess_home_dev',
        contextSessionId: ctxSid,
      });
      expect(
        resolveTabContextSessionId({
          tab: fileOpenedFromHome,
          contextSessionId: ctxSid,
          companionDraftKey: companionKey,
        }),
      ).toBe('sess_side_1');
    }

    // 2) User opens an unmaterialized draft tab in primary pane -> strictly null even with stale tab.sessionId.
    const splitDraftLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, draftTab],
        activeTabId: draftTab.id,
      },
      secondary: {
        tabs: [fileOpenedFromHome],
        activeTabId: fileOpenedFromHome.id,
      },
      splitRatio: 0.5,
      focusedPane: 'secondary',
    };
    const draftCtxSid = resolveWorkspaceContextSessionId({
      layout: splitDraftLayout,
      primaryActiveTab: draftTab,
      secondaryActiveTab: fileOpenedFromHome,
      lastActiveSessionId: 'sess_side_1',
      homeSessionId: 'sess_home_dev',
    });
    expect(draftCtxSid).toBeNull();
    const draftCompanionKey = resolveCompanionChatDraftKey({
      pane: 'secondary',
      primaryActiveTab: draftTab,
      secondaryActiveTab: fileOpenedFromHome,
      allTabs: [homeTab, draftTab, fileOpenedFromHome],
      botId: 'bot_dev',
      homeSessionId: 'sess_home_dev',
      contextSessionId: draftCtxSid,
    });
    expect(draftCompanionKey).toBe('draft:draft:bot_dev:2');
    expect(
      resolveTabContextSessionId({
        tab: fileOpenedFromHome,
        contextSessionId: draftCtxSid,
        companionDraftKey: draftCompanionKey,
      }),
    ).toBeNull();

    // 3) User switches primary pane back to Home -> follows back to sess_home_dev even if file had side sessionId.
    const fileOpenedFromSide = {
      ...fileOpenedFromHome,
      sessionId: 'sess_side_1',
    };
    const splitHomeLayout: BotSpaceLayout = {
      primary: {
        tabs: [homeTab, sideSessionTab],
        activeTabId: homeTab.id,
      },
      secondary: {
        tabs: [fileOpenedFromSide],
        activeTabId: fileOpenedFromSide.id,
      },
      splitRatio: 0.5,
      focusedPane: 'secondary',
    };
    const homeCtxSid = resolveWorkspaceContextSessionId({
      layout: splitHomeLayout,
      primaryActiveTab: homeTab,
      secondaryActiveTab: fileOpenedFromSide,
      lastActiveSessionId: 'sess_side_1',
      homeSessionId: 'sess_home_dev',
    });
    expect(homeCtxSid).toBe('sess_home_dev');
    expect(
      resolveTabContextSessionId({
        tab: fileOpenedFromSide,
        contextSessionId: homeCtxSid,
        companionDraftKey: resolveCompanionChatDraftKey({
          pane: 'secondary',
          primaryActiveTab: homeTab,
          secondaryActiveTab: fileOpenedFromSide,
          allTabs: [homeTab, sideSessionTab, fileOpenedFromSide],
          botId: 'bot_dev',
          homeSessionId: 'sess_home_dev',
          contextSessionId: homeCtxSid,
        }),
      }),
    ).toBe('sess_home_dev');
  });
});
