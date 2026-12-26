import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { toast } from 'sonner';
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
  type MockInstance,
} from 'vitest';

import { UNGROUPED_FOLDER_ID } from './all-bots-types';
import { LiveAllBotsCanvas } from './LiveAllBotsCanvas';

import { useConnection } from '@/features/connection';
import type { WorkItemView } from '@/lib/api';
import { registerNavigator } from '@/lib/navigation';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import {
  getPrefsActions,
  getPrefsState,
  resetPrefsState,
  type SavedHostProfile,
} from '@/store/prefs';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const CJK_RE = /[\u4e00-\u9fff]/;

function buildNeedsYouWorkItem(
  overrides: Partial<WorkItemView> & {
    readonly id: string;
    readonly owner_bot_id: string;
    readonly title: string;
    readonly waiting_since: string;
  },
): WorkItemView {
  return {
    active_ask: null,
    blocked_by_item_ids: [],
    closed_at: null,
    created_at: overrides.waiting_since,
    depth: 1,
    description: '',
    done_means: '',
    github_pr_snapshot: null,
    origin_bot_id: null,
    origin_bot_name: null,
    owner_bot_name: 'dev-lead',
    parent_item_id: null,
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    priority: 'p0',
    progress: {
      cancelled: 0,
      done: 0,
      in_progress: 0,
      needs_you: 1,
      total: 0,
      waiting: 0,
    },
    project_id: null,
    revision: 1,
    session_id: null,
    source: null,
    status: 'needs_you',
    swarm_task_id: null,
    updated_at: overrides.waiting_since,
    waiting_note: null,
    worktree_branch: null,
    worktree_id: null,
    ...overrides,
  };
}

function createConfiguredBackend(): FakeBackend {
  const backend = new FakeBackend();
  // 清空默认 inbox，确保测试数据精确可控
  backend.inbox = [];

  backend.seedBotFolder({
    id: 'bfld_eng',
    name: 'Engineering',
    position: 0,
    bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.qaWatch],
  });

  const leadSession = backend.addSession({
    bot_id: SEED_BOT_IDS.devLead,
    session_kind: 'project',
    title: 'Connector transport rollout',
    last_message_preview: 'Completed unit checks for WebSocket fallback',
  });

  backend.setWorkItems([
    buildNeedsYouWorkItem({
      id: 'witem_oldest',
      owner_bot_id: SEED_BOT_IDS.devLead,
      owner_bot_name: 'dev-lead',
      session_id: leadSession.id,
      title: 'Confirm transport default?',
      waiting_since: '2026-12-23T08:00:00.000Z',
    }),
    buildNeedsYouWorkItem({
      id: 'witem_newer',
      owner_bot_id: SEED_BOT_IDS.researcher,
      owner_bot_name: 'researcher',
      title: 'Approve weekly benchmark budget?',
      waiting_since: '2026-12-23T09:15:00.000Z',
    }),
  ]);

  return backend;
}

describe('LiveAllBotsCanvas', () => {
  let consoleErrorSpy: MockInstance<typeof console.error>;

  beforeEach(() => {
    resetPrefsState();
    resetOverlaysState();
    getPrefsActions().setLocale('zh-CN');
    consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
  });

  afterEach(() => {
    const actWarnings = consoleErrorSpy.mock.calls.filter((call) =>
      call.some(
        (arg) =>
          typeof arg === 'string' &&
          (arg.includes('not wrapped in act') || arg.includes('act(...)')),
      ),
    );
    expect(actWarnings).toEqual([]);
    consoleErrorSpy.mockRestore();
    vi.restoreAllMocks();
  });

  it('loads real bots/folders/sessions/attention data, toggles folder collapse, and filters cleanly with search', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<LiveAllBotsCanvas />, { shell });

    // 等待真实后端数据完成渲染
    const engFolder = await screen.findByTestId('all-bots-folder-bfld_eng');
    expect(
      within(engFolder).getByTestId(`bot-swimlane-${SEED_BOT_IDS.devLead}`),
    ).toBeInTheDocument();
    expect(
      within(engFolder).getByTestId(`bot-swimlane-${SEED_BOT_IDS.qaWatch}`),
    ).toBeInTheDocument();

    // 未分组 Bot 保留在未分组中（不因存在待处理项抽走）
    const ungroupedFolder = screen.getByTestId(
      `all-bots-folder-${UNGROUPED_FOLDER_ID}`,
    );
    expect(
      within(ungroupedFolder).getByTestId(
        `bot-swimlane-${SEED_BOT_IDS.researcher}`,
      ),
    ).toBeInTheDocument();

    // 折叠 Engineering 分组并写入持久化 prefs
    await user.click(screen.getByTestId('all-bots-folder-toggle-bfld_eng'));
    expect(
      screen.queryByTestId(`bot-swimlane-${SEED_BOT_IDS.devLead}`),
    ).not.toBeInTheDocument();
    expect(getPrefsState().collapsedFolderIds).toContain('bfld_eng');

    // 搜索命中已折叠分组中的会话内容时自动展开显示，且清空后恢复
    const searchInput = screen.getByTestId('live-all-bots-search');
    await user.type(searchInput, 'WebSocket fallback');
    expect(
      screen.getByTestId(`bot-swimlane-${SEED_BOT_IDS.devLead}`),
    ).toBeInTheDocument();
    expect(
      screen.queryByTestId(`bot-swimlane-${SEED_BOT_IDS.researcher}`),
    ).not.toBeInTheDocument();

    // 搜索无匹配时展示独立搜索空态，而非 0-Bot 首次引导空态
    await user.clear(searchInput);
    await user.type(searchInput, 'definitely-no-match-999');
    expect(
      screen.getByTestId('live-all-bots-search-empty'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('all-bots-zero-state')).not.toBeInTheDocument();

    await user.click(screen.getByTestId('live-all-bots-clear-search-btn'));
    expect(screen.getByTestId('all-bots-canvas')).toBeInTheDocument();
    expect(
      screen.getByTestId(`bot-swimlane-${SEED_BOT_IDS.researcher}`),
    ).toBeInTheDocument();
  });

  it('hides duplicate top AttentionShortcutStrip when sidebar is expanded and shows it to open global Deck when sidebar is collapsed (72px)', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);

    // 1. 展开态侧栏已展示「等你处理」，首页主区隐藏重复快捷条
    getPrefsActions().setSidebarCollapsed(false);
    const { rerender } = renderWithProviders(<LiveAllBotsCanvas />, { shell });
    await screen.findByTestId('all-bots-canvas');
    expect(screen.queryByTestId('all-bots-attention-strip')).toBeNull();

    // 2. 侧栏收起至 72px 窄态时，首页主区顶部显示快捷条且点击直接打开全局一叠（锁序队列）
    act(() => {
      getPrefsActions().setSidebarCollapsed(true);
    });
    rerender(<LiveAllBotsCanvas />);

    const newerCard = await screen.findByTestId(
      'attention-shortcut-card-witem_newer',
    );
    await user.click(newerCard);

    const deck = getOverlaysState().deck;
    expect(deck).not.toBeNull();
    expect(deck?.itemId).toBe('witem_newer');
    expect(deck?.queueOrder).toEqual(['witem_oldest', 'witem_newer']);
  });

  it('navigates to /b/:botId and /s/:sessionId, triggers openCreateBot, and supports unmodified Arrow and j/k focus stepping', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);
    const navigated: string[] = [];
    const unregister = registerNavigator((to) => {
      navigated.push(to);
    });

    try {
      renderWithProviders(<LiveAllBotsCanvas />, { shell });

      const devLeadHeader = await screen.findByTestId(
        `bot-swimlane-header-${SEED_BOT_IDS.devLead}`,
      );
      await user.click(devLeadHeader);
      expect(navigated[navigated.length - 1]).toBe(
        `/b/${encodeURIComponent(SEED_BOT_IDS.devLead)}`,
      );

      // 点击具体会话缩略图直达 /s/:sessionId
      const devLeadLane = screen.getByTestId(
        `bot-swimlane-${SEED_BOT_IDS.devLead}`,
      );
      const firstThumb = within(devLeadLane).getAllByTestId(
        /^session-thumbnail-card-/,
      )[0];
      expect(firstThumb).toBeDefined();
      const thumbTestId = firstThumb?.getAttribute('data-testid') ?? '';
      const expectedSessionId = thumbTestId.replace(
        /^session-thumbnail-card-/,
        '',
      );
      if (firstThumb) {
        await user.click(firstThumb);
      }
      expect(navigated[navigated.length - 1]).toBe(
        `/s/${encodeURIComponent(expectedSessionId)}`,
      );

      // 无修饰键 ↓（或 j）聚焦首个可见 Bot，Enter 进入对应 Bot 页（无常驻键盘教学条）
      expect(screen.queryByTestId('live-all-bots-focus-hint')).toBeNull();
      (document.activeElement as HTMLElement | null)?.blur();
      await act(async () => {
        fireEvent.keyDown(window, { key: 'ArrowDown' });
        await Promise.resolve();
      });

      const focusedArticle = screen
        .getAllByTestId(/^bot-swimlane-/)
        .find((el) => el.getAttribute('data-focused') === 'true');
      const focusedId = focusedArticle?.getAttribute('data-bot-id');
      expect(focusedId).toBeTruthy();

      await act(async () => {
        fireEvent.keyDown(window, { key: 'Enter' });
        await Promise.resolve();
      });
      expect(navigated[navigated.length - 1]).toBe(
        `/b/${encodeURIComponent(focusedId ?? '')}`,
      );

      // 点击「新建 Bot」默认触发全局 new-bot 弹窗
      await user.click(screen.getByTestId('live-all-bots-new-bot-btn'));
      expect(getOverlaysState().dialog).toBe('new-bot');
    } finally {
      unregister();
    }
  });

  it('creates, renames, assigns bots to, and ungroups folders with symmetric useNativeBrowserOcclusion counts', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);

    const { unmount } = renderWithProviders(<LiveAllBotsCanvas />, { shell });

    await screen.findByTestId('all-bots-folder-bfld_eng');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 1. 新建文件夹弹窗打开/提交，原生浏览器遮罩计数 0 -> 1 -> 0
    await user.click(screen.getByTestId('live-all-bots-new-folder-btn'));
    expect(
      screen.getByTestId('live-all-bots-create-folder-dialog'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.type(
      screen.getByTestId('live-all-bots-folder-name-input'),
      'Release Ops',
    );
    await user.click(screen.getByTestId('live-all-bots-folder-name-submit'));

    await waitFor(() => {
      expect(
        backend.botFolders.some((folder) => folder.name === 'Release Ops'),
      ).toBe(true);
    });
    const createdFolder = backend.botFolders.find(
      (folder) => folder.name === 'Release Ops',
    );
    expect(createdFolder).toBeDefined();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 2. 通过 Bot 分组菜单将 researcher 移入 Release Ops
    await user.click(
      screen.getByTestId(`bot-swimlane-folder-menu-${SEED_BOT_IDS.researcher}`),
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(
      screen.getByTestId(
        `bot-swimlane-move-${SEED_BOT_IDS.researcher}-to-${createdFolder?.id ?? ''}`,
      ),
    );
    await waitFor(() => {
      expect(
        backend.bots.find((bot) => bot.id === SEED_BOT_IDS.researcher)
          ?.folder_id,
      ).toBe(createdFolder?.id);
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 3. 重命名文件夹 Release Ops -> Delivery
    const createdId = createdFolder?.id ?? '';
    await user.click(screen.getByTestId(`all-bots-folder-menu-${createdId}`));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.click(screen.getByTestId(`all-bots-folder-rename-${createdId}`));

    const renameDialog = await screen.findByTestId(
      'live-all-bots-rename-folder-dialog',
    );
    expect(renameDialog).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    const renameInput = within(renameDialog).getByTestId(
      'live-all-bots-folder-name-input',
    );
    await user.clear(renameInput);
    await user.type(renameInput, 'Delivery');
    await user.click(
      within(renameDialog).getByTestId('live-all-bots-folder-name-submit'),
    );

    await waitFor(() => {
      expect(
        backend.botFolders.find((folder) => folder.id === createdId)?.name,
      ).toBe('Delivery');
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 4. 解散文件夹 Delivery -> 成员 Bot 回到未分组且零 Bot 被删除
    await user.click(screen.getByTestId(`all-bots-folder-menu-${createdId}`));
    await user.click(screen.getByTestId(`all-bots-folder-delete-${createdId}`));

    await waitFor(() => {
      expect(backend.botFolders.some((folder) => folder.id === createdId)).toBe(
        false,
      );
      expect(
        backend.bots.find((bot) => bot.id === SEED_BOT_IDS.researcher)
          ?.folder_id,
      ).toBeNull();
    });

    // 5. 弹窗打开中卸载组件也必须归零遮罩计数
    await user.click(screen.getByTestId('live-all-bots-new-folder-btn'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('renders 0-Bot onboarding state and invokes onCreateBot callback', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.bots = [];
    backend.botFolders = [];
    backend.inbox = [];
    backend.setWorkItems([]);
    const shell = createTestShell(backend);
    const onCreateBot = vi.fn();

    renderWithProviders(<LiveAllBotsCanvas onCreateBot={onCreateBot} />, {
      shell,
    });

    const zeroState = await screen.findByTestId('all-bots-zero-state');
    expect(zeroState).toBeInTheDocument();
    expect(
      screen.queryByTestId('live-all-bots-toolbar'),
    ).not.toBeInTheDocument();

    await user.click(screen.getByTestId('all-bots-create-first-btn'));
    expect(onCreateBot).toHaveBeenCalledTimes(1);
  });

  it('renders error retry state when GET /v1/bots fails and recovers on Retry', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);
    const baseFetch = shell.shellOptions.fetch;
    let shouldFailBots = true;

    shell.shellOptions.fetch = (input, init) => {
      const rawUrl =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const url = new URL(rawUrl);
      if (shouldFailBots && url.pathname === '/v1/bots') {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'Control plane temporarily unavailable',
              origin: 'system',
              retryable: false,
            }),
            {
              status: 500,
              headers: {
                'Content-Type': 'application/problem+json; charset=utf-8',
              },
            },
          ),
        );
      }
      return (baseFetch ?? fetch)(input, init);
    };

    renderWithProviders(<LiveAllBotsCanvas />, { shell });

    const errorView = await screen.findByTestId('live-all-bots-error');
    expect(errorView).toBeInTheDocument();

    shouldFailBots = false;
    await user.click(screen.getByTestId('live-all-bots-retry-btn'));

    expect(
      await screen.findByTestId('all-bots-folder-bfld_eng'),
    ).toBeInTheDocument();
  });

  it('renders zero Chinese leakage in English locale across ready canvas, dialogs, search empty, error, and zero-Bot states', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('en');
    getPrefsActions().setSidebarCollapsed(true);

    const backend = createConfiguredBackend();
    // 把测试夹具中的 Bot 名称与角色置为英文，严格验证所有 UI 壳层文案零漏中文
    for (const bot of backend.bots) {
      bot.name = bot.name.replace(/[\u4e00-\u9fff]+/g, 'Bot');
      bot.role = 'Engineering assistant';
    }
    const shell = createTestShell(backend);

    const { unmount } = renderWithProviders(<LiveAllBotsCanvas />, { shell });

    const canvas = await screen.findByTestId('all-bots-canvas');
    expect(canvas.textContent).toContain('Needs you 2');
    expect(canvas.textContent).toContain('New folder');
    expect(canvas.textContent).toContain('New Bot');
    expect(canvas.textContent).not.toMatch(CJK_RE);

    // 打开新建文件夹弹窗，核验英文无漏中文
    await user.click(screen.getByTestId('live-all-bots-new-folder-btn'));
    const dialog = screen.getByTestId('live-all-bots-create-folder-dialog');
    expect(dialog.textContent).toContain('New folder');
    expect(dialog.textContent).not.toMatch(CJK_RE);
    await user.keyboard('{Escape}');

    // 搜索零命中态
    await user.type(
      screen.getByTestId('live-all-bots-search'),
      'no-matching-bot',
    );
    const searchEmpty = screen.getByTestId('live-all-bots-search-empty');
    expect(searchEmpty.textContent).toContain('No matching bots or sessions');
    expect(searchEmpty.textContent).not.toMatch(CJK_RE);

    unmount();

    // 0-Bot 空态
    const emptyBackend = new FakeBackend();
    emptyBackend.bots = [];
    emptyBackend.botFolders = [];
    emptyBackend.inbox = [];
    emptyBackend.setWorkItems([]);
    renderWithProviders(<LiveAllBotsCanvas />, {
      shell: createTestShell(emptyBackend),
    });

    const zeroState = await screen.findByTestId('all-bots-zero-state');
    expect(zeroState.textContent).toContain('No bots yet');
    expect(zeroState.textContent).not.toMatch(CJK_RE);
  });

  it('roams focus strictly with unmodified ArrowUp/ArrowDown and j/k (never modified arrows reserved for global zoom) and guards editable targets, menus, alertdialogs, repeat, and IME keyCode 229', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const onOpenBot = vi.fn();
    renderWithProviders(
      <div>
        <LiveAllBotsCanvas onOpenBot={onOpenBot} />
        <textarea data-testid="external-textarea" />
        <div data-testid="external-xterm" className="xterm" tabIndex={0} />
      </div>,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('all-bots-folder-bfld_eng');
    expect(screen.queryByTestId('live-all-bots-focus-hint')).toBeNull();

    const getFocusedBotId = () =>
      screen
        .getAllByTestId(/^bot-swimlane-/)
        .find((el) => el.getAttribute('data-focused') === 'true')
        ?.getAttribute('data-bot-id') ?? null;

    // 带任意修饰键（⌘/Alt/Ctrl/Shift）的方向键归属全局变焦，严禁触发画布焦点漫游
    await act(async () => {
      fireEvent.keyDown(window, { key: 'ArrowDown', metaKey: true });
      fireEvent.keyDown(window, { key: 'ArrowUp', metaKey: true });
      fireEvent.keyDown(window, { key: 'ArrowDown', altKey: true });
      fireEvent.keyDown(window, { key: 'ArrowUp', altKey: true });
      fireEvent.keyDown(window, { key: 'ArrowDown', ctrlKey: true });
      fireEvent.keyDown(window, { key: 'j', metaKey: true });
      await Promise.resolve();
    });
    expect(getFocusedBotId()).toBeNull();

    // repeat: true 与 IME（isComposing / keyCode: 229）均被拦截
    await act(async () => {
      fireEvent.keyDown(window, { key: 'ArrowDown', repeat: true });
      fireEvent.keyDown(window, { key: 'ArrowDown', isComposing: true });
      fireEvent.keyDown(window, { key: 'ArrowDown', keyCode: 229 });
      fireEvent.keyDown(window, { key: 'j', keyCode: 229 });
      await Promise.resolve();
    });
    expect(getFocusedBotId()).toBeNull();

    // 在搜索输入框、textarea 与 .xterm 终端内按下 ↓ / j 均不被劫持
    const searchInput = screen.getByTestId('live-all-bots-search');
    searchInput.focus();
    await act(async () => {
      fireEvent.keyDown(searchInput, { key: 'ArrowDown' });
      fireEvent.keyDown(searchInput, { key: 'j' });
      await Promise.resolve();
    });
    expect(getFocusedBotId()).toBeNull();

    const textarea = screen.getByTestId('external-textarea');
    textarea.focus();
    await act(async () => {
      fireEvent.keyDown(textarea, { key: 'ArrowDown' });
      fireEvent.keyDown(textarea, { key: 'k' });
      await Promise.resolve();
    });
    expect(getFocusedBotId()).toBeNull();

    const xtermEl = screen.getByTestId('external-xterm');
    xtermEl.focus();
    await act(async () => {
      fireEvent.keyDown(xtermEl, { key: 'ArrowDown' });
      fireEvent.keyDown(xtermEl, { key: 'j' });
      await Promise.resolve();
    });
    expect(getFocusedBotId()).toBeNull();

    // 打开下拉菜单（[role="menu"] + nativeBrowserOccludedCount > 0）时拦截 ↓ / j
    xtermEl.blur();
    await user.click(screen.getByTestId('all-bots-folder-menu-bfld_eng'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await act(async () => {
      fireEvent.keyDown(window, { key: 'ArrowDown' });
      fireEvent.keyDown(window, { key: 'j' });
      await Promise.resolve();
    });
    expect(getFocusedBotId()).toBeNull();
    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 外部 [role="alertdialog"] 打开时拦截 ↓ / j
    const alertDialog = document.createElement('div');
    alertDialog.setAttribute('role', 'alertdialog');
    document.body.appendChild(alertDialog);
    try {
      await act(async () => {
        fireEvent.keyDown(window, { key: 'ArrowDown' });
        await Promise.resolve();
      });
      expect(getFocusedBotId()).toBeNull();
    } finally {
      alertDialog.remove();
    }

    // 正常画布态按下 j / k / ↓ / ↑ 漫游焦点，Enter 进入对应 Bot
    (document.activeElement as HTMLElement | null)?.blur();
    await act(async () => {
      fireEvent.keyDown(window, { key: 'j' });
      await Promise.resolve();
    });
    const firstFocused = getFocusedBotId();
    expect(firstFocused).toBeTruthy();

    await act(async () => {
      fireEvent.keyDown(window, { key: 'ArrowDown' });
      await Promise.resolve();
    });
    const secondFocused = screen
      .getAllByTestId(/^bot-swimlane-/)
      .find((el) => el.getAttribute('data-focused') === 'true')
      ?.getAttribute('data-bot-id');
    expect(secondFocused).toBeTruthy();
    expect(secondFocused).not.toBe(firstFocused);

    await act(async () => {
      fireEvent.keyDown(window, { key: 'k' });
      await Promise.resolve();
    });
    const backToFirst = screen
      .getAllByTestId(/^bot-swimlane-/)
      .find((el) => el.getAttribute('data-focused') === 'true')
      ?.getAttribute('data-bot-id');
    expect(backToFirst).toBe(firstFocused);

    // 带 repeat: true 的 Enter 不触发重复导航，正常 Enter 仅触发 1 次
    await act(async () => {
      fireEvent.keyDown(window, { key: 'Enter', repeat: true });
      await Promise.resolve();
    });
    expect(onOpenBot).not.toHaveBeenCalled();

    await act(async () => {
      fireEvent.keyDown(window, { key: 'Enter' });
      await Promise.resolve();
    });
    expect(onOpenBot).toHaveBeenCalledTimes(1);
    expect(onOpenBot).toHaveBeenCalledWith(firstFocused);
  });

  it('prevents double submission via synchronous ref locks and rolls back folder, member bots, and collapsed state on deleteFolder / moveBotToFolder failure', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);
    const baseFetch = shell.shellOptions.fetch;

    let releaseCreateFolder: (() => void) | null = null;
    let createFolderRequests = 0;
    let failDeleteAndRefetch = false;
    let failMoveBot = false;

    shell.shellOptions.fetch = async (input, init) => {
      const rawUrl =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const url = new URL(rawUrl);
      const method = (init?.method ?? 'GET').toUpperCase();

      if (method === 'POST' && url.pathname === '/v1/bot-folders') {
        createFolderRequests += 1;
        await new Promise<void>((resolve) => {
          releaseCreateFolder = resolve;
        });
      }

      if (
        failDeleteAndRefetch &&
        ((method === 'DELETE' && url.pathname === '/v1/bot-folders/bfld_eng') ||
          (method === 'GET' &&
            (url.pathname === '/v1/bot-folders' ||
              url.pathname === '/v1/bots')))
      ) {
        return new Response(
          JSON.stringify({
            type: 'urn:ello:error:common.internal_error',
            title: 'Internal Server Error',
            status: 500,
            code: 'common.internal_error',
            detail: 'Offline write failure',
            origin: 'system',
            retryable: false,
          }),
          {
            status: 500,
            headers: {
              'Content-Type': 'application/problem+json; charset=utf-8',
            },
          },
        );
      }

      if (
        failMoveBot &&
        method === 'PATCH' &&
        url.pathname === `/v1/bots/${SEED_BOT_IDS.researcher}`
      ) {
        return new Response(
          JSON.stringify({
            type: 'urn:ello:error:common.revision_conflict',
            title: 'Revision Conflict',
            status: 409,
            code: 'common.revision_conflict',
            detail: 'Revision conflict',
            origin: 'client',
            retryable: true,
          }),
          {
            status: 409,
            headers: {
              'Content-Type': 'application/problem+json; charset=utf-8',
            },
          },
        );
      }

      return (baseFetch ?? fetch)(input, init);
    };

    renderWithProviders(<LiveAllBotsCanvas />, { shell });
    await screen.findByTestId('all-bots-folder-bfld_eng');

    // 1. FolderNameDialog 同帧双提交仅发 1 次 POST /v1/bot-folders
    await user.click(screen.getByTestId('live-all-bots-new-folder-btn'));
    const createDialog = screen.getByTestId(
      'live-all-bots-create-folder-dialog',
    );
    const form = createDialog.querySelector('form');
    expect(form).not.toBeNull();
    await user.type(
      within(createDialog).getByTestId('live-all-bots-folder-name-input'),
      'Locked Folder',
    );

    act(() => {
      if (form) {
        fireEvent.submit(form);
        fireEvent.submit(form);
      }
    });
    await waitFor(() => {
      expect(createFolderRequests).toBe(1);
    });
    expect(createFolderRequests).toBe(1);

    await act(async () => {
      releaseCreateFolder?.();
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(backend.botFolders.some((f) => f.name === 'Locked Folder')).toBe(
        true,
      );
    });
    expect(createFolderRequests).toBe(1);

    // 2. 折叠 bfld_eng 后解散失败（且后续重拉也失败）：文件夹、全部成员 Bot 的 folder_id 及原折叠态 100% 同步回滚
    await user.click(screen.getByTestId('all-bots-folder-toggle-bfld_eng'));
    expect(getPrefsState().collapsedFolderIds).toContain('bfld_eng');

    failDeleteAndRefetch = true;
    await user.click(screen.getByTestId('all-bots-folder-menu-bfld_eng'));
    await user.click(screen.getByTestId('all-bots-folder-delete-bfld_eng'));

    await waitFor(() => {
      const restoredFolder = screen.getByTestId('all-bots-folder-bfld_eng');
      expect(restoredFolder).toHaveAttribute('data-collapsed', 'true');
    });
    expect(getPrefsState().collapsedFolderIds).toContain('bfld_eng');

    // 展开确认成员 Bot 均已同步恢复归属 bfld_eng，未滞留未分组
    failDeleteAndRefetch = false;
    await user.click(screen.getByTestId('all-bots-folder-toggle-bfld_eng'));
    const engFolder = screen.getByTestId('all-bots-folder-bfld_eng');
    expect(
      within(engFolder).getByTestId(`bot-swimlane-${SEED_BOT_IDS.devLead}`),
    ).toBeInTheDocument();
    expect(
      within(engFolder).getByTestId(`bot-swimlane-${SEED_BOT_IDS.qaWatch}`),
    ).toBeInTheDocument();

    // 3. 折叠目标文件夹后移动 Bot 失败：Bot 归回未分组且目标文件夹还原折叠态
    await user.click(screen.getByTestId('all-bots-folder-toggle-bfld_eng'));
    expect(getPrefsState().collapsedFolderIds).toContain('bfld_eng');

    failMoveBot = true;
    await user.click(
      screen.getByTestId(`bot-swimlane-folder-menu-${SEED_BOT_IDS.researcher}`),
    );
    await user.click(
      screen.getByTestId(
        `bot-swimlane-move-${SEED_BOT_IDS.researcher}-to-bfld_eng`,
      ),
    );

    await waitFor(() => {
      expect(getPrefsState().collapsedFolderIds).toContain('bfld_eng');
    });
    const ungroupedFolder = screen.getByTestId(
      `all-bots-folder-${UNGROUPED_FOLDER_ID}`,
    );
    expect(
      within(ungroupedFolder).getByTestId(
        `bot-swimlane-${SEED_BOT_IDS.researcher}`,
      ),
    ).toBeInTheDocument();
  });

  it('resets search, focus, dialogs, and in-flight locks on cross-host switch and suppresses stale host settlements from mutating prefs or toasts', async () => {
    const user = userEvent.setup();
    const toastErrorSpy = vi.spyOn(toast, 'error').mockImplementation(() => '');

    const hostABackend = createConfiguredBackend();
    const hostBBackend = new FakeBackend();
    hostBBackend.inbox = [];
    hostBBackend.setWorkItems([]);
    hostBBackend.bots = hostBBackend.bots.slice(0, 1).map((bot) => ({
      ...bot,
      id: 'bot_host_b_only',
      name: 'HostB-Bot',
      folder_id: null,
    }));

    const hostBUrl = 'http://127.0.0.1:8766';
    const hostBProfile: SavedHostProfile = {
      id: 'host_prof_b',
      name: 'Remote Host B',
      source: 'manual',
      baseUrl: hostBUrl,
    };

    let releaseHostACreate: (() => void) | null = null;
    const shell = createTestShell(hostABackend);
    shell.credentials.tokens.set(hostBUrl, hostBBackend.token);

    shell.shellOptions.fetch = async (input, init) => {
      const rawUrl =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const url = new URL(rawUrl);
      const method = (init?.method ?? 'GET').toUpperCase();

      if (url.origin === hostBUrl) {
        return hostBBackend.fetch(input, init);
      }

      if (method === 'POST' && url.pathname === '/v1/bot-folders') {
        await new Promise<void>((resolve) => {
          releaseHostACreate = resolve;
        });
        return new Response(
          JSON.stringify({
            id: 'bfld_stale_host_a',
            name: 'Stale Host A Folder',
            position: 9,
            revision: 1,
            created_at: '2026-12-23T10:00:00.000Z',
            updated_at: '2026-12-23T10:00:00.000Z',
          }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }

      return hostABackend.fetch(input, init);
    };

    let triggerSwitchHost: (() => Promise<void>) | null = null;

    function HostSwitchHarness() {
      const { switchProfile } = useConnection();
      triggerSwitchHost = async () => {
        await switchProfile?.(hostBProfile);
      };
      return <LiveAllBotsCanvas />;
    }

    renderWithProviders(<HostSwitchHarness />, { shell });
    await screen.findByTestId('all-bots-folder-bfld_eng');

    // 在 Host A 上填写搜索词、聚焦 Bot、打开新建文件夹弹窗并挂起在途 POST
    await user.type(screen.getByTestId('live-all-bots-search'), 'dev');
    (document.activeElement as HTMLElement | null)?.blur();
    await act(async () => {
      fireEvent.keyDown(window, { key: 'ArrowDown' });
      await Promise.resolve();
    });
    expect(
      screen
        .getAllByTestId(/^bot-swimlane-/)
        .some((el) => el.getAttribute('data-focused') === 'true'),
    ).toBe(true);

    await user.click(screen.getByTestId('live-all-bots-new-folder-btn'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.type(
      screen.getByTestId('live-all-bots-folder-name-input'),
      'Stale Host A Folder',
    );
    await user.click(screen.getByTestId('live-all-bots-folder-name-submit'));
    await waitFor(() => {
      expect(releaseHostACreate).not.toBeNull();
    });

    // 切换至 Host B：旧弹窗立即关闭、遮罩归零、搜索词与焦点清空、加载 Host B 数据
    await act(async () => {
      await triggerSwitchHost?.();
    });

    await screen.findByTestId('bot-swimlane-bot_host_b_only');
    expect(
      screen.queryByTestId('live-all-bots-create-folder-dialog'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(screen.getByTestId('live-all-bots-search')).toHaveValue('');
    expect(
      screen
        .getAllByTestId(/^bot-swimlane-/)
        .some((el) => el.getAttribute('data-focused') === 'true'),
    ).toBe(false);

    // 释放旧主机晚到回包：不得污染 Host B 文件夹列表、全局 prefs 或弹错主机 Toast
    const prefsBefore = [...getPrefsState().collapsedFolderIds];
    toastErrorSpy.mockClear();
    await act(async () => {
      releaseHostACreate?.();
      await Promise.resolve();
    });

    expect(
      screen.queryByTestId('all-bots-folder-bfld_stale_host_a'),
    ).not.toBeInTheDocument();
    expect(getPrefsState().collapsedFolderIds).toEqual(prefsBefore);
    expect(toastErrorSpy).not.toHaveBeenCalled();

    // 验证新主机写锁已复位：切到 Host B 后可以正常新建文件夹
    await user.click(screen.getByTestId('live-all-bots-new-folder-btn'));
    await user.type(
      screen.getByTestId('live-all-bots-folder-name-input'),
      'Host B Folder',
    );
    await user.click(screen.getByTestId('live-all-bots-folder-name-submit'));
    await waitFor(() => {
      expect(
        hostBBackend.botFolders.some((f) => f.name === 'Host B Folder'),
      ).toBe(true);
    });
  });

  it('uses container-aware wrapping toolbar layout so narrow viewports never overlap search and action buttons', async () => {
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<LiveAllBotsCanvas />, { shell });

    const canvas = await screen.findByTestId('all-bots-canvas');
    expect(canvas.className).toContain('@container/all-bots');

    const toolbar = screen.getByTestId('live-all-bots-toolbar');
    expect(toolbar.className).toContain('flex-wrap');

    const searchInput = screen.getByTestId('live-all-bots-search');
    const searchWrapper = searchInput.parentElement;
    const leftGroup = searchWrapper?.parentElement;
    const newFolderBtn = screen.getByTestId('live-all-bots-new-folder-btn');
    const actionsGroup = newFolderBtn.parentElement;

    // Left flex item holds a positive wrap basis so flexbox wraps actions to row 2 at ~400px inner width
    expect(leftGroup?.className).toContain('flex-[1_1_220px]');
    expect(leftGroup?.className).toContain('min-w-[min(220px,100%)]');
    // Search wrapper shrinks safely inside its flex item without overflowing into adjacent buttons
    expect(searchWrapper?.className).toContain('min-w-0');
    expect(searchWrapper?.className).not.toContain('min-w-[200px]');
    expect(searchWrapper?.className).toContain(
      '@[520px]/all-bots:max-w-[240px]',
    );
    expect(screen.queryByTestId('live-all-bots-focus-hint')).toBeNull();
    expect(actionsGroup?.className).toContain('flex-wrap');
  });
});
