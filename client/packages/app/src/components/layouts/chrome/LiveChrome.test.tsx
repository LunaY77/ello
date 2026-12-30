import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState, type ReactNode } from 'react';
import { MemoryRouter, useLocation } from 'react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  ChromeLiveApiContext,
  type ChromeLiveApi,
} from './chrome-live-queries';
import { resetChromeHoverPeek } from './chrome-shell-state';
import { LiveAppSidebar } from './LiveAppSidebar';
import { LiveTopBar } from './LiveTopBar';

import { resolveToasterSafeOffset } from '@/components/ui/sonner';
import { TooltipProvider } from '@/components/ui/tooltip';
import {
  ApiClient,
  type Bot,
  type BotFolderView,
  type InboxItem,
  type Session,
  type WorkItemView,
} from '@/lib/api';
import type { ElloDesktopBridge } from '@/lib/desktop';
import { getConnectionActions, resetConnectionState } from '@/store/connection';
import {
  getNavHistoryActions,
  getNavHistoryState,
  resetNavHistoryState,
} from '@/store/nav-history';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import {
  getPrefsActions,
  getPrefsState,
  patchPrefsState,
  resetPrefsState,
  useSidebarPrefs,
} from '@/store/prefs';
import { resetWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';

const CJK_RE = /[\u4e00-\u9fff]/;

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="live-route-probe">{location.pathname}</div>;
}

function makeBot(overrides: Partial<Bot> & { id: string; name: string }): Bot {
  const now = '2026-12-23T09:00:00.000Z';
  return {
    allowed_skills: [],
    archived_at: null,
    avatar_ref: 'preset:lead',
    color: 'indigo',
    created_at: now,
    default_effort: 'medium',
    default_fast: false,
    default_harness_id: 'claude',
    default_model: 'claude-sonnet-4-5',
    default_permission_mode: 'accept_edits',
    enabled: true,
    fallback_model: null,
    folder_id: null,
    folder_position: 0,
    home_session_id: `sess-home-${overrides.id}`,
    icon: 'code',
    mem_tidy_config: {
      cron: '',
      enabled: false,
      stale_days: 30,
    },
    muted: false,
    notify_prefs: {
      ask: true,
      done: true,
      fail: true,
    },
    paused: false,
    project_ids: [],
    projects: [],
    revision: 1,
    role: 'Engineer',
    runtime_summary: {
      active_run_count: 0,
      last_active_at: now,
      next_scheduled_at: null,
      pending_inbox_count: 0,
      session_count: 1,
      unread_session_count: 0,
    },
    soul_revision: 'rev-1',
    updated_at: now,
    who_can_ask: 'owner_only',
    ...overrides,
  };
}

function makeSession(
  overrides: Partial<Session> & { id: string; bot_id: string; title: string },
): Session {
  const now = '2026-12-23T09:10:00.000Z';
  return {
    active_run: null,
    archived_at: null,
    bot_name: 'Lead',
    branch: null,
    cli_resume_command: null,
    context: {
      breakdown: {
        autocompact_buffer: 0,
        free_space: 180_000,
        memory_files: 0,
        messages: 12_000,
        precision: 'exact',
        skills: 0,
        system_prompt: 4_000,
        system_tools: 4_000,
      },
      prev_tokens: 18_000,
      tokens: 20_000,
      window: 200_000,
    },
    created_at: now,
    effective_config: {
      effort: 'medium',
      fallback_model: null,
      fast: false,
      model: 'claude-sonnet-4-5',
      permission_mode: 'accept_edits',
    },
    ephemeral: false,
    forked_at_node_id: null,
    forked_from_session_id: null,
    harness_id: 'claude',
    harness_ref_valid: true,
    last_message_preview: '',
    last_read_seq: 0,
    last_suggestion: null,
    latest_seq: 1,
    muted: false,
    origin_bot_id: null,
    origin_bot_name: null,
    origin_automation_id: null,
    origin_automation_name: null,
    overrides: {},
    parent_call_id: null,
    parent_session_id: null,
    pending_ask_count: 0,
    pending_inbox_count: 0,
    pinned: false,
    project_id: null,
    queued_count: 0,
    revision: 1,
    session_kind: 'project',
    side_chats: [],
    unread_count: 0,
    updated_at: now,
    work_item_count: 0,
    worktree_id: null,
    ...overrides,
  };
}

function makeWorkItem(
  overrides: Partial<WorkItemView> & {
    id: string;
    owner_bot_id: string;
    title: string;
  },
): WorkItemView {
  const now = '2026-12-23T08:20:00.000Z';
  return {
    active_ask: null,
    closed_at: null,
    created_at: now,
    description: '',
    done_means: '',
    github_pr_snapshot: null,
    origin_bot_id: null,
    origin_bot_name: null,
    owner_bot_name: 'Lead',
    pending_inbox_count: 1,
    pending_inbox_ids: [],
    priority: 'p1',
    progress: {
      cancelled: 0,
      done: 0,
      in_progress: 0,
      needs_you: 1,
      total: 1,
      waiting: 0,
    },
    project_id: null,
    revision: 1,
    session_id: null,
    source: null,
    status: 'needs_you',
    swarm_task_id: null,
    updated_at: now,
    waiting_note: null,
    waiting_since: now,
    worktree_branch: null,
    worktree_id: null,
    ...overrides,
  };
}

function makeInboxItem(
  overrides: Partial<InboxItem> & { id: string; bot_id: string; title: string },
): InboxItem {
  const now = '2026-12-23T08:45:00.000Z';
  return {
    args_hash: null,
    call_id: null,
    created_at: now,
    decided_via: null,
    expires_at: null,
    kind: 'choice',
    outcome: null,
    payload: {},
    resolution: null,
    resolved_at: null,
    revision: 1,
    run_id: null,
    session_id: null,
    state: 'pending',
    summary: '',
    ...overrides,
  };
}

function renderInChromeProviders(
  ui: ReactNode,
  options: {
    initialEntries?: string[];
    api?: ChromeLiveApi | null;
  } = {},
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        staleTime: Infinity,
      },
    },
  });
  const result = render(
    <QueryClientProvider client={queryClient}>
      <ChromeLiveApiContext.Provider value={options.api ?? null}>
        <TooltipProvider delayDuration={0}>
          <MemoryRouter initialEntries={options.initialEntries ?? ['/']}>
            {ui}
            <LocationProbe />
          </MemoryRouter>
        </TooltipProvider>
      </ChromeLiveApiContext.Provider>
    </QueryClientProvider>,
  );
  return { ...result, queryClient };
}

function createMockChromeApi(data: {
  bots: Bot[];
  folders: BotFolderView[];
  sessions: Session[];
  workItems: WorkItemView[];
  inbox: InboxItem[];
}): ChromeLiveApi {
  const foldersStore = [...data.folders];
  return {
    listBots: vi.fn(() =>
      Promise.resolve({
        items: data.bots,
        has_more: false,
        next_cursor: null,
      }),
    ),
    listBotFolders: vi.fn(() => Promise.resolve({ items: [...foldersStore] })),
    listSessions: vi.fn(() =>
      Promise.resolve({
        items: data.sessions,
        has_more: false,
        next_cursor: null,
        total: data.sessions.length,
      }),
    ),
    listWorkItems: vi.fn(() =>
      Promise.resolve({
        items: data.workItems,
        has_more: false,
        next_cursor: null,
      }),
    ),
    listInbox: vi.fn(() =>
      Promise.resolve({
        items: data.inbox,
        has_more: false,
        next_cursor: null,
      }),
    ),
    getSession: vi.fn((sid: string) => {
      const hit = data.sessions.find((s) => s.id === sid);
      if (!hit) return Promise.reject(new Error(`Session not found: ${sid}`));
      return Promise.resolve(hit);
    }),
    getBot: vi.fn((botId: string) => {
      const hit = data.bots.find((b) => b.id === botId);
      if (!hit) return Promise.reject(new Error(`Bot not found: ${botId}`));
      return Promise.resolve({
        ...hit,
        memory_stats: {
          inferred_count: 0,
          last_tidy_run: null,
          manual_topic_count: 0,
          problem_count: 0,
          topic_count: 0,
        },
      });
    }),
    createBotFolder: vi.fn((body: { name?: string }) => {
      const created: BotFolderView = {
        id: `fld-${foldersStore.length + 1}`,
        name: body.name ?? '',
        position: foldersStore.length,
        revision: 1,
        created_at: '2026-12-23T09:30:00.000Z',
        updated_at: '2026-12-23T09:30:00.000Z',
      };
      foldersStore.push(created);
      return Promise.resolve(created);
    }),
  };
}

describe('LiveAppSidebar & LiveTopBar', () => {
  const originalDesktop = window.elloDesktop;
  const originalInnerWidth = window.innerWidth;

  beforeEach(() => {
    Object.defineProperty(window, 'innerWidth', {
      configurable: true,
      writable: true,
      value: 1440,
    });
    resetPrefsState();
    resetOverlaysState();
    resetNavHistoryState();
    resetConnectionState();
    resetWorkbenchState();
    resetChromeHoverPeek();
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setSidebarCollapsed(false);
    getConnectionActions().markLive();
    delete (window as { elloDesktop?: ElloDesktopBridge }).elloDesktop;
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    Object.defineProperty(window, 'innerWidth', {
      configurable: true,
      writable: true,
      value: originalInnerWidth,
    });
    if (originalDesktop === undefined) {
      delete (window as { elloDesktop?: ElloDesktopBridge }).elloDesktop;
    } else {
      window.elloDesktop = originalDesktop;
    }
  });

  it('projects live bots, bot folders, active/cross-bot sessions, deduplicated Needs you items, unread badges, and quotaSlot', async () => {
    const user = userEvent.setup();
    const bots = [
      makeBot({
        id: 'bot-lead',
        name: '@主控',
        avatar_ref: 'preset:lead',
        runtime_summary: {
          active_run_count: 0,
          last_active_at: '2026-12-23T09:15:00.000Z',
          next_scheduled_at: null,
          pending_inbox_count: 1,
          session_count: 3,
          unread_session_count: 2,
        },
      }),
      makeBot({
        id: 'bot-fe',
        name: '前端',
        avatar_ref: 'preset:frontend',
        folder_id: 'fld-eng',
        folder_position: 0,
        runtime_summary: {
          active_run_count: 1,
          last_active_at: '2026-12-23T09:12:00.000Z',
          next_scheduled_at: null,
          pending_inbox_count: 0,
          session_count: 2,
          unread_session_count: 1,
        },
      }),
      makeBot({
        id: 'bot-be',
        name: '后端',
        avatar_ref: 'preset:backend',
        folder_id: 'fld-ops',
        folder_position: 0,
        runtime_summary: {
          active_run_count: 0,
          last_active_at: '2026-12-23T09:05:00.000Z',
          next_scheduled_at: null,
          pending_inbox_count: 1,
          session_count: 1,
          unread_session_count: 0,
        },
      }),
    ];

    const folders: BotFolderView[] = [
      {
        id: 'fld-eng',
        name: '产品研发',
        position: 0,
        revision: 1,
        created_at: '2026-12-23T08:00:00.000Z',
        updated_at: '2026-12-23T08:00:00.000Z',
      },
      {
        id: 'fld-ops',
        name: '运维保障',
        position: 1,
        revision: 1,
        created_at: '2026-12-23T08:00:00.000Z',
        updated_at: '2026-12-23T08:00:00.000Z',
      },
    ];

    const sessions = [
      makeSession({
        id: 'sess-home-bot-lead',
        bot_id: 'bot-lead',
        bot_name: '主控',
        session_kind: 'home',
        title: '主对话',
        unread_count: 1,
      }),
      makeSession({
        id: 'sess-lead-needs-you',
        bot_id: 'bot-lead',
        bot_name: '主控',
        session_kind: 'project',
        title: '排期评审会',
        unread_count: 3,
        active_run: {
          id: 'run-wait-1',
          status: 'waiting_for_user',
          started_at: '2026-12-23T09:10:00.000Z',
        },
      }),
      makeSession({
        id: 'sess-lead-quiet-unread',
        bot_id: 'bot-lead',
        bot_name: '主控',
        session_kind: 'project',
        title: '普通静默未读会话',
        unread_count: 4,
      }),
      makeSession({
        id: 'sess-fe-delegated',
        bot_id: 'bot-fe',
        bot_name: '前端',
        session_kind: 'delegation',
        origin_bot_id: 'bot-lead',
        origin_bot_name: '@主控',
        title: 'Chrome 接线任务',
        unread_count: 2,
        active_run: {
          id: 'run-1',
          status: 'running',
          started_at: '2026-12-23T09:11:00.000Z',
        },
      }),
      makeSession({
        id: 'sess-fe-closed-idle',
        bot_id: 'bot-fe',
        bot_name: '前端',
        session_kind: 'project',
        title: '已关闭历史会话',
        unread_count: 0,
      }),
    ];

    // WorkItem wi-1 关联 inb-linked，必须按 item_id 严格去重为 1 条；inb-standalone 为独立审批项 -> 共 2 条。
    const workItems = [
      makeWorkItem({
        id: 'wi-1',
        owner_bot_id: 'bot-lead',
        owner_bot_name: '@主控',
        title: '确认连接器发布窗口',
        pending_inbox_ids: ['inb-linked'],
        waiting_since: '2026-12-23T08:00:00.000Z',
      }),
    ];
    const inbox = [
      makeInboxItem({
        id: 'inb-linked',
        bot_id: 'bot-lead',
        title: '确认连接器发布窗口',
        payload: { work_item_id: 'wi-1' },
        created_at: '2026-12-23T08:01:00.000Z',
      }),
      makeInboxItem({
        id: 'inb-standalone',
        bot_id: 'bot-be',
        kind: 'cmd',
        title: '允许执行数据库迁移？',
        created_at: '2026-12-23T08:50:00.000Z',
      }),
    ];

    // 预折叠 fld-ops 分组以校验折叠态聚合待决角标
    getPrefsActions().setFolderCollapsed('fld-ops', true);

    const api = createMockChromeApi({
      bots,
      folders,
      sessions,
      workItems,
      inbox,
    });

    renderInChromeProviders(
      <LiveAppSidebar
        quotaSlot={({ collapsed }) => (
          <div data-testid="injected-quota-slot">
            {collapsed ? 'Quota Mini' : 'Quota Wide'}
          </div>
        )}
      />,
      { api },
    );

    // 1. 等待真实查询落地：去重后仅 2 条 Needs you（单行启动条展示「2 项」），主控名称零 @ 前缀
    expect(
      await screen.findByTestId('chrome-needs-you-count'),
    ).toHaveTextContent('2 项');
    const leadRow = screen.getByTestId('chrome-bot-row-bot-lead');
    expect(leadRow).toHaveTextContent('主控');
    expect(leadRow.textContent).not.toContain('@');

    // 2. 仅露出活态会话（waiting_for_user / running），静默未读与空闲历史不撑爆侧栏
    expect(
      screen.getByTestId('chrome-bot-session-sess-lead-needs-you'),
    ).toHaveTextContent('排期评审会');
    expect(
      screen.getByTestId('chrome-bot-session-dot-sess-lead-needs-you'),
    ).toHaveAttribute('data-dot-tone', 'amber');
    expect(
      screen.queryByTestId('chrome-bot-session-sess-lead-quiet-unread'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('chrome-bot-session-sess-fe-delegated'),
    ).toHaveTextContent('Chrome 接线任务');
    expect(
      screen.getByTestId('chrome-bot-session-origin-sess-fe-delegated'),
    ).toHaveTextContent('来自 主控');
    expect(
      screen.queryByTestId('chrome-bot-session-sess-fe-closed-idle'),
    ).not.toBeInTheDocument();

    // 2b. 点击 Bot 折叠钮持久化至 prefs.sidebarCollapsedBotIds，并切出阻塞待拍板微丸（不显示原始未读计数）
    await user.click(screen.getByTestId('chrome-bot-collapse-bot-lead'));
    expect(getPrefsState().sidebarCollapsedBotIds).toContain('bot-lead');
    expect(
      screen.queryByTestId('chrome-bot-session-sess-lead-needs-you'),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('chrome-bot-pending-bot-lead')).toHaveTextContent(
      '1',
    );
    await user.click(screen.getByTestId('chrome-bot-collapse-bot-lead'));
    expect(getPrefsState().sidebarCollapsedBotIds).not.toContain('bot-lead');
    expect(
      screen.getByTestId('chrome-bot-session-sess-lead-needs-you'),
    ).toBeInTheDocument();

    // 3. 折叠分组保留待决聚合角标
    expect(
      screen.getByTestId('chrome-group-pending-fld-ops'),
    ).toHaveTextContent('1');

    // 4. quotaSlot 渲染且响应收起/展开偏好持久化
    expect(screen.getByTestId('injected-quota-slot')).toHaveTextContent(
      'Quota Wide',
    );
    await user.click(screen.getByTestId('chrome-toggle-sidebar'));
    expect(getPrefsState().sidebar.collapsed).toBe(true);
    expect(screen.getByTestId('injected-quota-slot')).toHaveTextContent(
      'Quota Mini',
    );

    // 5. 切回展开并验证新建 Bot / 单行待办条唤起 Deck / 点 Bot 直达活跃会话 / + 与 ⚙ 动作
    act(() => {
      getPrefsActions().setSidebarCollapsed(false);
    });
    await user.click(screen.getByTestId('chrome-create-bot'));
    expect(getOverlaysState().dialog).toBe('new-bot');

    await user.click(screen.getByTestId('chrome-attn-launcher'));
    expect(getOverlaysState().deck?.itemId).toBe('wi-1');

    // 点击 Bot 行直接路由至其最近活跃会话（绝不跳 /b/:botId 中转厅）
    await user.click(screen.getByTestId('chrome-bot-row-bot-lead'));
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/s/sess-lead-needs-you',
    );

    // 点击 Bot 行右侧 + 新建并行话题，点击 ⚙ 进入 /b/:botId 档案配置页
    await user.click(screen.getByTestId('chrome-bot-new-session-bot-lead'));
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent('/new');

    await user.click(screen.getByTestId('chrome-bot-profile-bot-lead'));
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/b/bot-lead',
    );

    await user.click(screen.getByTestId('chrome-nav-tasks'));
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/mission-control',
    );

    await user.click(screen.getByTestId('chrome-open-settings'));
    expect(screen.getByTestId('live-route-probe').textContent).toMatch(
      /^\/settings/,
    );

    await user.click(
      screen.getByTestId('chrome-bot-session-sess-fe-delegated'),
    );
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/s/sess-fe-delegated',
    );
  });

  it('connects against real FakeBackend ApiClient, opens host switcher with balanced native browser occlusion, and cycles theme via footer button', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const api = new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: backend.token },
      backend.fetch,
    );

    const { unmount } = renderInChromeProviders(<LiveAppSidebar api={api} />);

    // FakeBackend 种子 Bot 真实返回并渲染
    const botRows = await screen.findAllByTestId(/^chrome-bot-row-/);
    expect(botRows.length).toBeGreaterThan(0);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(screen.queryByTestId('chrome-create-group')).toBeNull();

    // 底部主题切换按钮支持 light -> dark -> system 一键循环
    const themeBtn = screen.getByTestId('chrome-toggle-theme');
    act(() => {
      getPrefsActions().setTheme('light');
    });
    expect(themeBtn).toHaveAttribute('data-theme-mode', 'light');
    await user.click(themeBtn);
    expect(getPrefsState().theme).toBe('dark');
    await user.click(themeBtn);
    expect(getPrefsState().theme).toBe('system');
    await user.click(themeBtn);
    expect(getPrefsState().theme).toBe('light');

    // 1. 打开主机切换器弹层 -> 遮罩计数 +1，Escape 关闭 -> 严格归零
    await user.click(screen.getByTestId('chrome-host-switcher'));
    expect(
      screen.getByTestId('chrome-host-switcher-popover'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.keyboard('{Escape}');
    expect(
      screen.queryByTestId('chrome-host-switcher-popover'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 2. 弹层打开时直接卸载组件也必须归零，绝不泄漏遮罩计数
    await user.click(screen.getByTestId('chrome-host-switcher'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('auto-collapses sidebar at <1180px and at <1440px with >=3 panes, keeps prefs/TopBar/Toaster/Cmd+B strictly in sync on manual expand, and re-evaluates across breakpoints', () => {
    const setViewport = (width: number) => {
      Object.defineProperty(window, 'innerWidth', {
        configurable: true,
        writable: true,
        value: width,
      });
      act(() => {
        window.dispatchEvent(new Event('resize'));
      });
    };

    function ToasterOffsetProbe() {
      const sidebarPrefs = useSidebarPrefs();
      const offset = resolveToasterSafeOffset(sidebarPrefs.collapsed);
      return (
        <div
          data-testid="toaster-offset-probe"
          data-offset-left={String(offset.left)}
        />
      );
    }

    let setPaneCountExternal!: (next: number) => void;
    function ResponsiveHarness() {
      const [paneCount, setPaneCount] = useState(1);
      setPaneCountExternal = setPaneCount;
      return (
        <div className="flex">
          <LiveAppSidebar
            bots={[]}
            folders={[]}
            sessions={[]}
            paneCount={paneCount}
          />
          <LiveTopBar bots={[]} sessions={[]} hasLeadingSidebar />
          <ToasterOffsetProbe />
        </div>
      );
    }

    renderInChromeProviders(<ResponsiveHarness />);

    const sidebar = screen.getByTestId('chrome-sidebar');
    // >= 1440px 默认展开 260px
    expect(sidebar).toHaveAttribute('data-visual-state', 'pinned');
    expect(sidebar.className).toContain('w-[260px]');
    expect(getPrefsState().sidebar.collapsed).toBe(false);
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '272',
    );

    // 缩至 1280px（1..2 格仍展开），切到 3 格自动收起为 56px 窄轨
    setViewport(1280);
    expect(sidebar).toHaveAttribute('data-visual-state', 'pinned');

    act(() => {
      setPaneCountExternal(3);
    });
    expect(screen.getByTestId('chrome-sidebar')).toHaveAttribute(
      'data-visual-state',
      'collapsed',
    );
    expect(screen.getByTestId('chrome-sidebar').className).toContain(
      'w-[56px]',
    );
    expect(getPrefsState().sidebar.collapsed).toBe(true);
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '72',
    );

    // 在 1280px + 3 panes 断点区间内点击 TopBar Toggle 展开：
    // 严禁双 effect 竞态覆写回 collapsed=true，TopBar/Sidebar 同屏仅 1 个 Toggle，Toaster 左偏移同步为 272
    fireEvent.click(screen.getByTestId('chrome-toggle-sidebar'));
    expect(screen.getByTestId('chrome-sidebar')).toHaveAttribute(
      'data-visual-state',
      'pinned',
    );
    expect(getPrefsState().sidebar.collapsed).toBe(false);
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '272',
    );

    // 模拟 ⌘B（单次 toggleSidebar）：必须单次按压即刻收回 collapsed === true
    act(() => {
      getPrefsActions().toggleSidebar();
    });
    expect(getPrefsState().sidebar.collapsed).toBe(true);
    expect(screen.getByTestId('chrome-sidebar')).toHaveAttribute(
      'data-visual-state',
      'collapsed',
    );
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '72',
    );

    // 再次手动展开后跨断点缩至 <1180px（960px），必须自动重评收起为 56px 窄轨
    fireEvent.click(screen.getByTestId('chrome-toggle-sidebar'));
    expect(getPrefsState().sidebar.collapsed).toBe(false);
    setViewport(960);
    expect(screen.getByTestId('chrome-sidebar')).toHaveAttribute(
      'data-visual-state',
      'collapsed',
    );
    expect(screen.getByTestId('chrome-sidebar').className).toContain(
      'w-[56px]',
    );
    expect(getPrefsState().sidebar.collapsed).toBe(true);
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '72',
    );

    // 在 960px 窄断点内点击 TopBar Toggle 展开：store/Toggle/Toaster 100% 强一致，单次 ⌘B 即刻收回
    fireEvent.click(screen.getByTestId('chrome-toggle-sidebar'));
    expect(screen.getByTestId('chrome-sidebar')).toHaveAttribute(
      'data-visual-state',
      'pinned',
    );
    expect(getPrefsState().sidebar.collapsed).toBe(false);
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '272',
    );

    act(() => {
      getPrefsActions().toggleSidebar();
    });
    expect(getPrefsState().sidebar.collapsed).toBe(true);
    expect(screen.getByTestId('chrome-sidebar')).toHaveAttribute(
      'data-visual-state',
      'collapsed',
    );
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '72',
    );

    // 回到 >=1440px 自动重评恢复展开 260px
    setViewport(1500);
    expect(screen.getByTestId('chrome-sidebar')).toHaveAttribute(
      'data-visual-state',
      'pinned',
    );
    expect(screen.getByTestId('chrome-sidebar').className).toContain(
      'w-[260px]',
    );
    expect(getPrefsState().sidebar.collapsed).toBe(false);
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(screen.getByTestId('toaster-offset-probe')).toHaveAttribute(
      'data-offset-left',
      '272',
    );
  });

  it('maintains balanced native browser occlusion during sidebar hover-peek lifecycle and keyboard arrow navigation', () => {
    vi.useFakeTimers();
    getPrefsActions().setSidebarCollapsed(true);

    const bots = [
      makeBot({ id: 'bot-a', name: 'Alpha' }),
      makeBot({ id: 'bot-b', name: 'Beta' }),
    ];

    const { unmount } = renderInChromeProviders(
      <LiveAppSidebar bots={bots} folders={[]} sessions={[]} />,
    );

    const sidebar = screen.getByTestId('chrome-sidebar');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Hover-peek expands -> occlusion +1
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // Keyboard arrow navigation cycles focus across sidebar items
    const searchNav = screen.getByTestId('chrome-nav-search');
    searchNav.focus();
    fireEvent.keyDown(searchNav, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(screen.getByTestId('chrome-nav-tasks'));

    // Escape collapses hover-peek and pops occlusion cleanly back to 0
    fireEvent.keyDown(screen.getByTestId('chrome-nav-tasks'), {
      key: 'Escape',
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('renders 3-level live route breadcrumb, navigates all levels & ←/→ history, renders actionsSlot, and balances session menu occlusion', async () => {
    const user = userEvent.setup();
    const bots = [
      makeBot({
        id: 'bot-lead',
        name: '@主控',
        avatar_ref: 'preset:lead',
        runtime_summary: {
          active_run_count: 0,
          last_active_at: '2026-12-23T09:00:00.000Z',
          next_scheduled_at: null,
          pending_inbox_count: 0,
          session_count: 4,
          unread_session_count: 0,
        },
      }),
    ];
    const sessions = [
      makeSession({
        id: 'sess-home-bot-lead',
        bot_id: 'bot-lead',
        bot_name: '主控',
        session_kind: 'home',
        title: '主对话',
      }),
      makeSession({
        id: 'sess-42',
        bot_id: 'bot-lead',
        bot_name: '主控',
        session_kind: 'delegation',
        origin_bot_id: 'bot-ops',
        origin_bot_name: '@运维',
        title: '发布前检查清单',
      }),
    ];

    const { unmount } = renderInChromeProviders(
      <LiveTopBar
        bots={bots}
        sessions={sessions}
        actionsSlot={
          <button type="button" data-testid="slot-open-code">
            Code
          </button>
        }
      />,
      { initialEntries: ['/s/sess-42'] },
    );

    // Level 3: 全局舞台 › [Avatar] 主控 › 发布前检查清单 · 来自 运维
    expect(screen.getByTestId('chrome-zoom-all-bots')).toHaveTextContent(
      '全局舞台',
    );
    expect(screen.getByTestId('chrome-zoom-bot-sessions')).toHaveTextContent(
      '主控',
    );
    expect(
      screen.getByTestId('chrome-zoom-bot-sessions').textContent,
    ).not.toContain('的会话');
    expect(
      screen.getByTestId('chrome-zoom-bot-sessions').textContent,
    ).not.toContain('@');
    expect(screen.getByTestId('chrome-zoom-session-title')).toHaveTextContent(
      '发布前检查清单',
    );
    expect(screen.getByTestId('chrome-zoom-session-source')).toHaveTextContent(
      '来自 运维',
    );
    expect(screen.getByTestId('slot-open-code')).toBeInTheDocument();

    // Session menu popover symmetrically pushes and pops native browser occlusion
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(screen.getByTestId('chrome-session-menu-trigger'));
    expect(
      screen.getByTestId('chrome-session-menu-popover'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.keyboard('{Escape}');
    expect(
      screen.queryByTestId('chrome-session-menu-popover'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Click Level 2 breadcrumb -> /b/bot-lead
    await user.click(screen.getByTestId('chrome-zoom-bot-sessions'));
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/b/bot-lead',
    );
    expect(screen.getByTestId('chrome-zoom-bot-sessions')).toHaveAttribute(
      'aria-current',
      'page',
    );
    expect(
      screen.queryByTestId('chrome-zoom-session-title'),
    ).not.toBeInTheDocument();

    // Click Level 1 breadcrumb -> /
    await user.click(screen.getByTestId('chrome-zoom-all-bots'));
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent('/');
    expect(screen.getByTestId('chrome-zoom-all-bots')).toHaveAttribute(
      'aria-current',
      'page',
    );

    // ← / → history navigation walks back (/ -> /b/bot-lead -> /s/sess-42) and forward
    const backBtn = screen.getByTestId('chrome-nav-back');
    const forwardBtn = screen.getByTestId('chrome-nav-forward');
    expect(backBtn).not.toBeDisabled();
    expect(forwardBtn).toBeDisabled();

    await user.click(backBtn);
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/b/bot-lead',
    );
    expect(forwardBtn).not.toBeDisabled();

    await user.click(backBtn);
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/s/sess-42',
    );
    expect(backBtn).toBeDisabled();

    await user.click(forwardBtn);
    expect(screen.getByTestId('live-route-probe')).toHaveTextContent(
      '/b/bot-lead',
    );

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('enables macOS frameless traffic-light left inset only in Electron macOS non-fullscreen and omits it on browser, Windows, fullscreen, and paired-sidebar layouts', () => {
    const originalFullscreenDesc = Object.getOwnPropertyDescriptor(
      document,
      'fullscreenElement',
    );
    const setFullscreenElement = (value: Element | null) => {
      Object.defineProperty(document, 'fullscreenElement', {
        configurable: true,
        value,
      });
    };

    try {
      setFullscreenElement(null);

      // 1. Browser (window.elloDesktop undefined): no traffic-light inset
      const { unmount: unmountBrowser } = renderInChromeProviders(
        <LiveTopBar bots={[]} sessions={[]} />,
      );
      const browserBar = screen.getByTestId('chrome-topbar');
      expect(browserBar.className).toContain('h-[44px]');
      expect(browserBar).toHaveAttribute('data-mac-traffic-lights', 'false');
      expect(browserBar).toHaveAttribute('data-traffic-light-inset', 'false');
      expect(browserBar.className).not.toContain('pl-[76px]');
      unmountBrowser();

      // 2. Electron on Windows: no traffic-light inset
      window.elloDesktop = {
        isElectron: true,
        platform: 'win32',
      } as ElloDesktopBridge;
      const { unmount: unmountWin } = renderInChromeProviders(
        <LiveTopBar bots={[]} sessions={[]} />,
      );
      const winBar = screen.getByTestId('chrome-topbar');
      expect(winBar).toHaveAttribute('data-mac-traffic-lights', 'false');
      expect(winBar).toHaveAttribute('data-traffic-light-inset', 'false');
      expect(winBar.className).not.toContain('pl-[76px]');
      unmountWin();

      // 3. Electron on macOS frameless window (standalone / narrow): enables pl-[76px] inset
      window.elloDesktop = {
        isElectron: true,
        platform: 'darwin',
      } as ElloDesktopBridge;
      const { unmount: unmountMac } = renderInChromeProviders(
        <LiveTopBar bots={[]} sessions={[]} />,
      );
      const macBar = screen.getByTestId('chrome-topbar');
      expect(macBar).toHaveAttribute('data-mac-traffic-lights', 'true');
      expect(macBar).toHaveAttribute('data-traffic-light-inset', 'true');
      expect(macBar.className).toContain('pl-[76px]');
      unmountMac();

      // 4. Electron on macOS fullscreen: omits traffic-light inset
      setFullscreenElement(document.documentElement);
      const { unmount: unmountFullscreen } = renderInChromeProviders(
        <LiveTopBar bots={[]} sessions={[]} />,
      );
      const fullscreenBar = screen.getByTestId('chrome-topbar');
      expect(fullscreenBar).toHaveAttribute('data-mac-traffic-lights', 'false');
      expect(fullscreenBar).toHaveAttribute(
        'data-traffic-light-inset',
        'false',
      );
      expect(fullscreenBar.className).not.toContain('pl-[76px]');
      unmountFullscreen();

      // 5. Electron on macOS paired beside LiveAppSidebar (hasLeadingSidebar=true): avoids double inset
      setFullscreenElement(null);
      const { unmount: unmountPaired } = renderInChromeProviders(
        <LiveTopBar bots={[]} sessions={[]} hasLeadingSidebar />,
      );
      const pairedBar = screen.getByTestId('chrome-topbar');
      expect(pairedBar).toHaveAttribute('data-mac-traffic-lights', 'true');
      expect(pairedBar).toHaveAttribute('data-traffic-light-inset', 'false');
      expect(pairedBar.className).not.toContain('pl-[76px]');
      unmountPaired();
    } finally {
      if (originalFullscreenDesc) {
        Object.defineProperty(
          document,
          'fullscreenElement',
          originalFullscreenDesc,
        );
      } else {
        delete (document as { fullscreenElement?: Element | null })
          .fullscreenElement;
      }
    }
  });

  it('renders LiveAppSidebar and LiveTopBar in English locale with zero leaked CJK characters', async () => {
    getPrefsActions().setLocale('en');
    const user = userEvent.setup();

    const bots = [
      makeBot({
        id: 'bot-en',
        name: 'Lead',
        avatar_ref: 'preset:lead',
        runtime_summary: {
          active_run_count: 1,
          last_active_at: '2026-12-23T09:10:00.000Z',
          next_scheduled_at: null,
          pending_inbox_count: 1,
          session_count: 2,
          unread_session_count: 1,
        },
      }),
    ];
    const sessions = [
      makeSession({
        id: 'sess-en-1',
        bot_id: 'bot-en',
        bot_name: 'Lead',
        session_kind: 'delegation',
        origin_bot_id: 'bot-ops',
        origin_bot_name: 'Ops',
        title: 'Release Checklist',
        unread_count: 1,
        active_run: {
          id: 'run-en',
          status: 'running',
          started_at: '2026-12-23T09:09:00.000Z',
        },
      }),
    ];
    const workItems = [
      makeWorkItem({
        id: 'wi-en',
        owner_bot_id: 'bot-en',
        owner_bot_name: 'Lead',
        title: 'Confirm release target',
      }),
    ];

    const { container } = renderInChromeProviders(
      <div className="flex">
        <LiveAppSidebar
          bots={bots}
          folders={[
            {
              id: 'fld-en',
              name: 'Platform',
              position: 0,
              revision: 1,
              created_at: '2026-12-23T08:00:00.000Z',
              updated_at: '2026-12-23T08:00:00.000Z',
            },
          ]}
          sessions={sessions}
          needsYouWorkItems={workItems}
          pendingInbox={[]}
          attentionLoaded
          allSessionsLoaded
        />
        <LiveTopBar
          bots={bots}
          sessions={sessions}
          hasLeadingSidebar
          backgroundProcessCount={2}
        />
      </div>,
      { initialEntries: ['/s/sess-en-1'] },
    );

    expect(container.textContent).not.toMatch(CJK_RE);
    expect(screen.getByTestId('chrome-zoom-all-bots')).toHaveTextContent(
      'Command Stage',
    );
    expect(screen.getByTestId('chrome-zoom-bot-sessions')).toHaveTextContent(
      'Lead',
    );
    expect(
      screen.getByTestId('chrome-zoom-bot-sessions').textContent,
    ).not.toContain('chats');
    expect(screen.getByTestId('chrome-zoom-session-source')).toHaveTextContent(
      'from Ops',
    );

    // Open both built-in popovers in English mode and assert zero leaked Chinese
    await user.click(screen.getByTestId('chrome-host-switcher'));
    expect(document.body.textContent).not.toMatch(CJK_RE);
    await user.keyboard('{Escape}');

    await user.click(screen.getByTestId('chrome-session-menu-trigger'));
    expect(document.body.textContent).not.toMatch(CJK_RE);
    await user.keyboard('{Escape}');
  });

  it('uses prototype-safe host probe lookups, locks async host switching against double clicks, and surfaces switch failures without unhandled rejections', async () => {
    const user = userEvent.setup();
    const pendingProbe = new Promise<Response>(() => {});
    const probeFetch = vi.fn(() => pendingProbe);

    patchPrefsState({
      hostProfiles: [
        {
          id: 'host_local',
          name: 'This Mac',
          source: 'local',
          baseUrl: 'http://127.0.0.1:18421',
        },
        {
          id: 'toString',
          name: 'Proto ToString Host',
          source: 'manual',
          baseUrl: 'http://127.0.0.1:19421',
        },
        {
          id: 'constructor',
          name: 'Proto Constructor Host',
          source: 'manual',
          baseUrl: 'http://127.0.0.1:19422',
        },
      ],
      activeHostProfileId: 'host_local',
    });

    let rejectSwitch: ((reason?: unknown) => void) | null = null;
    const onSwitchHostProfile = vi.fn(
      () =>
        new Promise<void>((_resolve, reject) => {
          rejectSwitch = reject;
        }),
    );

    renderInChromeProviders(
      <LiveAppSidebar
        bots={[]}
        folders={[]}
        sessions={[]}
        probeFetchOverride={probeFetch}
        onSwitchHostProfile={onSwitchHostProfile}
      />,
    );

    await user.click(screen.getByTestId('chrome-host-switcher'));
    const toStringOpt = screen.getByTestId('chrome-host-option-toString');
    const constructorOpt = screen.getByTestId('chrome-host-option-constructor');

    // Prototype property names MUST default to probing (never misclassified as offline via Object.prototype)
    expect(toStringOpt).toHaveTextContent('探测中');
    expect(toStringOpt).not.toHaveTextContent('离线');
    expect(constructorOpt).toHaveTextContent('探测中');
    expect(constructorOpt).not.toHaveTextContent('离线');

    // Rapid double-click invokes async switch strictly once while in flight
    fireEvent.click(toStringOpt);
    fireEvent.click(constructorOpt);
    expect(onSwitchHostProfile).toHaveBeenCalledTimes(1);
    expect(toStringOpt).toBeDisabled();

    // Rejection surfaces inline error alert and keeps popover open without unhandled rejection
    act(() => {
      rejectSwitch?.(new Error('Host unreachable'));
    });
    expect(
      await screen.findByTestId('chrome-host-switch-error'),
    ).toHaveTextContent('Host unreachable');
    expect(
      screen.getByTestId('chrome-host-switcher-popover'),
    ).toBeInTheDocument();
  });

  it('renders global-page breadcrumbs for /mission-control, /automations, /connectors with clickable All Bots return, and omits occlusion when pinned+hoverPeek', async () => {
    const user = userEvent.setup();

    // Controlled pinned + hoverPeek MUST NOT hold native browser occlusion
    const { unmount: unmountPinned } = renderInChromeProviders(
      <LiveAppSidebar bots={[]} folders={[]} sessions={[]} pinned hoverPeek />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    unmountPinned();

    // Global routes: /mission-control, /automations, /connectors
    for (const entry of [
      { path: '/mission-control', label: '任务' },
      { path: '/automations', label: '自动化' },
      { path: '/connectors', label: '连接器' },
    ]) {
      const { unmount } = renderInChromeProviders(
        <LiveTopBar bots={[]} sessions={[]} />,
        { initialEntries: [entry.path] },
      );
      expect(screen.getByTestId('chrome-zoom-global-page')).toHaveTextContent(
        entry.label,
      );
      expect(screen.getByTestId('chrome-zoom-all-bots')).not.toHaveAttribute(
        'aria-current',
      );
      await user.click(screen.getByTestId('chrome-zoom-all-bots'));
      expect(screen.getByTestId('live-route-probe')).toHaveTextContent('/');
      unmount();
    }
  });

  it('gates nav-history validSessionIds on allSessionsLoaded, publishes empty Set for allBotsLoaded=[], copies /b/:botId for synthetic home session, and keeps narrow TopBar unclipped', async () => {
    const user = userEvent.setup();
    const bot = makeBot({
      id: 'bot-lead',
      name: 'Lead',
      home_session_id: 'sess-home-bot-lead',
    });

    // 1. Bots finish first while sessions are still pending -> validSessionIds MUST stay null so /s/sess-42 is NOT disabled
    let resolveSessions:
      | ((res: {
          items: Session[];
          has_more: boolean;
          next_cursor: string | null;
          total: number;
        }) => void)
      | null = null;
    const baseApi = createMockChromeApi({
      bots: [bot],
      folders: [],
      sessions: [],
      workItems: [],
      inbox: [],
    });
    const asyncApi: ChromeLiveApi = {
      ...baseApi,
      listSessions: vi.fn(
        () =>
          new Promise<{
            items: Session[];
            has_more: boolean;
            next_cursor: string | null;
            total: number;
          }>((resolve) => {
            resolveSessions = resolve;
          }),
      ),
    };

    // Seed history: /s/sess-42 -> /b/bot-lead
    getNavHistoryActions().record('/s/sess-42', 'PUSH');
    const { unmount: unmountAsync } = renderInChromeProviders(
      <LiveTopBar api={asyncApi} />,
      { initialEntries: ['/b/bot-lead'] },
    );

    await waitFor(() => {
      expect(getNavHistoryState().liveCatalog.validBotIds).not.toBeNull();
    });
    expect(getNavHistoryState().liveCatalog.validBotIds?.has('bot-lead')).toBe(
      true,
    );
    expect(getNavHistoryState().liveCatalog.validSessionIds).toBeNull();
    expect(screen.getByTestId('chrome-nav-back')).not.toBeDisabled();

    // 2. Sessions resolves with has_more=true (incomplete pagination) -> validSessionIds MUST still remain null
    act(() => {
      resolveSessions?.({
        items: [
          makeSession({
            id: 'sess-page-1',
            bot_id: 'bot-lead',
            title: 'Page 1',
          }),
        ],
        has_more: true,
        next_cursor: 'cursor-2',
        total: 2,
      });
    });
    await waitFor(() => {
      expect(asyncApi.listSessions).toHaveBeenCalledTimes(1);
    });
    expect(getNavHistoryState().liveCatalog.validSessionIds).toBeNull();
    expect(screen.getByTestId('chrome-nav-back')).not.toBeDisabled();
    unmountAsync();

    // 3. When allBotsLoaded=true with 0 bots, validBotIds MUST be an empty Set (NOT null) so deleted bots are skipped
    resetNavHistoryState();
    getNavHistoryActions().record('/b/bot-deleted', 'PUSH');
    const { unmount: unmountEmpty } = renderInChromeProviders(
      <LiveTopBar bots={[]} sessions={[]} allBotsLoaded allSessionsLoaded />,
      { initialEntries: ['/'] },
    );
    await waitFor(() => {
      expect(getNavHistoryState().liveCatalog.validBotIds).toBeInstanceOf(Set);
    });
    expect(getNavHistoryState().liveCatalog.validBotIds?.size).toBe(0);
    expect(screen.getByTestId('chrome-nav-back')).toBeDisabled();
    unmountEmpty();

    // 4. P2-2 + P2-4: synthetic home:${botId} copies /b/:botId (never /s/home%3A...) and narrow TopBar allows min-w-0 shrink
    const originalClipboardDesc = Object.getOwnPropertyDescriptor(
      navigator,
      'clipboard',
    );
    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });
    try {
      resetNavHistoryState();
      renderInChromeProviders(
        <LiveTopBar
          bots={[bot]}
          sessions={[]}
          zoomLevel="session"
          actionsSlot={
            <>
              <button type="button">Code</button>
              <button type="button">Terminal</button>
            </>
          }
        />,
        { initialEntries: ['/b/bot-lead'] },
      );

      const sessionTitleParent = screen.getByTestId(
        'chrome-zoom-session-title',
      ).parentElement;
      expect(sessionTitleParent?.className).toContain('min-w-0');
      expect(sessionTitleParent?.className).toContain('@[560px]:min-w-[80px]');

      await user.click(screen.getByTestId('chrome-session-menu-trigger'));
      await user.click(screen.getByTestId('chrome-session-menu-copy-link'));
      expect(writeText).toHaveBeenCalledWith('/b/bot-lead');
    } finally {
      if (originalClipboardDesc) {
        Object.defineProperty(navigator, 'clipboard', originalClipboardDesc);
      }
    }
  });

  it('validates duplicate folder names, prevents double-submit/close while creating, invalidates bot-folders, and localizes server errors', async () => {
    const user = userEvent.setup();
    const existingFolder: BotFolderView = {
      id: 'fld-core',
      name: 'Core Team',
      position: 0,
      revision: 1,
      created_at: '2026-12-23T09:00:00.000Z',
      updated_at: '2026-12-23T09:00:00.000Z',
    };
    const bot = makeBot({
      id: 'bot-lead',
      name: 'Lead',
      folder_id: existingFolder.id,
    });

    let resolveCreate: ((folder: BotFolderView) => void) | null = null;
    const baseApi = createMockChromeApi({
      bots: [bot],
      folders: [existingFolder],
      sessions: [],
      workItems: [],
      inbox: [],
    });
    let createCallCount = 0;
    const createBotFolder = vi.fn((body: { name?: string }) => {
      createCallCount += 1;
      if (createCallCount === 1) {
        return new Promise<BotFolderView>((resolve) => {
          resolveCreate = resolve;
        });
      }
      if (body.name === 'Boom') {
        return Promise.reject(new Error('folder quota reached'));
      }
      return baseApi.createBotFolder(body);
    });
    const api: ChromeLiveApi = {
      ...baseApi,
      createBotFolder,
    };

    const { queryClient } = renderInChromeProviders(
      <LiveAppSidebar api={api} />,
    );
    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');

    await screen.findByTestId('chrome-create-folder');
    await user.click(screen.getByTestId('chrome-create-folder'));
    const dialog = await screen.findByTestId('chrome-create-folder-dialog');
    expect(dialog).toBeInTheDocument();

    // 1. Empty / whitespace input keeps submit disabled
    const input = screen.getByTestId('chrome-folder-name-input');
    const submitBtn = screen.getByTestId('chrome-folder-name-submit');
    expect(submitBtn).toBeDisabled();
    await user.type(input, '   ');
    expect(submitBtn).toBeDisabled();

    // 2. Case-insensitive duplicate name blocks POST and renders alert error
    await user.clear(input);
    await user.type(input, '  core team  ');
    expect(submitBtn).toBeEnabled();
    await user.click(submitBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '已存在同名分组',
    );
    expect(api.createBotFolder).not.toHaveBeenCalled();

    // 3. Normal creation guards in-flight double-submit & closing, then invalidates ['bot-folders']
    await user.clear(input);
    await user.type(input, 'Quality Lab');
    await user.click(submitBtn);
    expect(api.createBotFolder).toHaveBeenCalledTimes(1);
    expect(api.createBotFolder).toHaveBeenCalledWith({ name: 'Quality Lab' });
    expect(submitBtn).toBeDisabled();
    expect(screen.getByRole('button', { name: '取消' })).toBeDisabled();
    // Pressing Escape while creating MUST NOT dismiss the dialog
    await user.keyboard('{Escape}');
    expect(
      screen.getByTestId('chrome-create-folder-dialog'),
    ).toBeInTheDocument();

    act(() => {
      resolveCreate?.({
        id: 'fld-quality',
        name: 'Quality Lab',
        position: 1,
        revision: 1,
        created_at: '2026-12-23T09:30:00.000Z',
        updated_at: '2026-12-23T09:30:00.000Z',
      });
    });

    await waitFor(() => {
      expect(
        screen.queryByTestId('chrome-create-folder-dialog'),
      ).not.toBeInTheDocument();
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bot-folders'] });

    // 4. Server failure surfaces localized error via describeError
    await user.click(screen.getByTestId('chrome-create-folder'));
    const input2 = await screen.findByTestId('chrome-folder-name-input');
    await user.type(input2, 'Boom');
    await user.click(screen.getByTestId('chrome-folder-name-submit'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'folder quota reached',
    );
    expect(
      screen.getByTestId('chrome-create-folder-dialog'),
    ).toBeInTheDocument();
  });
});
