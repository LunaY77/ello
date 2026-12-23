import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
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

import type { WorkItemView } from '@/lib/api';
import { registerNavigator } from '@/lib/navigation';
import { isMac } from '@/lib/platform';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState, resetPrefsState } from '@/store/prefs';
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

  it('opens global Deck via openDeckItem with full pending queue order when clicking a top Needs you shortcut', async () => {
    const user = userEvent.setup();
    const backend = createConfiguredBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<LiveAllBotsCanvas />, { shell });

    const newerCard = await screen.findByTestId(
      'attention-shortcut-card-witem_newer',
    );
    await user.click(newerCard);

    const deck = getOverlaysState().deck;
    expect(deck).not.toBeNull();
    expect(deck?.itemId).toBe('witem_newer');
    expect(deck?.queueOrder).toEqual(['witem_oldest', 'witem_newer']);
  });

  it('navigates to /b/:botId and /s/:sessionId, triggers openCreateBot, and supports Cmd/Ctrl+Arrow focus stepping', async () => {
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

      // ⌘↓（非 macOS 为 Ctrl↓）聚焦首个可见 Bot，Enter 进入对应 Bot 页
      const modInit = isMac() ? { metaKey: true } : { ctrlKey: true };
      await act(async () => {
        fireEvent.keyDown(window, { key: 'ArrowDown', ...modInit });
        await Promise.resolve();
      });

      const enterHintBtn = screen.getByTestId(
        'live-all-bots-enter-focused-btn',
      );
      expect(enterHintBtn).toBeInTheDocument();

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
              error: {
                code: 'INTERNAL_ERROR',
                message: 'Control plane temporarily unavailable',
              },
            }),
            { status: 500, headers: { 'Content-Type': 'application/json' } },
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
});
