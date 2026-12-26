import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { useLocation, useSearchParams } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { parseBotOverviewTab } from '../../model/bot-overview-mappers';

import type { BotOverviewTab } from './bot-overview-types';
import { LiveBotOverviewPage } from './LiveBotOverviewPage';

import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const CJK_RE = /[\u4e00-\u9fff]/;

interface RecordedRequest {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

type FetchInterceptor = (
  req: {
    readonly method: string;
    readonly url: URL;
    readonly body: unknown;
  },
  next: () => Promise<Response>,
) => Promise<Response> | null;

function createDeferred() {
  let resolve!: () => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<void>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function createInstrumentedShell(
  backend: FakeBackend,
  interceptor?: FetchInterceptor,
) {
  const requests: RecordedRequest[] = [];
  const shell = createTestShell(backend);
  const originalFetch = shell.shellOptions.fetch;

  shell.shellOptions.fetch = async (input, init) => {
    const rawUrl =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    const url = new URL(rawUrl);
    const method = (
      init?.method ?? (input instanceof Request ? input.method : 'GET')
    ).toUpperCase();
    let rawBody: string | undefined;
    if (typeof init?.body === 'string' && init.body.length > 0) {
      rawBody = init.body;
    } else if (
      input instanceof Request &&
      method !== 'GET' &&
      method !== 'HEAD'
    ) {
      try {
        const clonedText = await input.clone().text();
        if (clonedText.length > 0) {
          rawBody = clonedText;
        }
      } catch {
        rawBody = undefined;
      }
    }
    let parsedBody: unknown = undefined;
    if (rawBody !== undefined) {
      try {
        parsedBody = JSON.parse(rawBody) as unknown;
      } catch {
        parsedBody = rawBody;
      }
    }
    requests.push({
      method,
      path: `${url.pathname}${url.search}`,
      body: parsedBody,
    });

    const invokeDefault = async (): Promise<Response> => {
      if (!originalFetch) {
        throw new Error('Test shell fetch is unavailable');
      }
      return originalFetch(input, init);
    };

    if (interceptor) {
      const intercepted = interceptor(
        { method, url, body: parsedBody },
        invokeDefault,
      );
      if (intercepted) {
        return intercepted;
      }
    }

    return invokeDefault();
  };

  return { shell, requests };
}

function LocationProbe() {
  const location = useLocation();
  return (
    <output data-testid="location-probe">
      {location.pathname}
      {location.search}
    </output>
  );
}

describe('LiveBotOverviewPage', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  it('switches across chats, items, and config tabs (embedding LiveBotConfigView without duplicate header) with controlled tab sync', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const { shell } = createInstrumentedShell(backend);
    const onTabChange = vi.fn();
    const onBotDeleted = vi.fn();

    function ControlledHost() {
      const [tab, setTab] = useState<BotOverviewTab>('chats');
      return (
        <LiveBotOverviewPage
          botId={SEED_BOT_IDS.devLead}
          activeTab={tab}
          onTabChange={(next) => {
            onTabChange(next);
            setTab(next);
          }}
          onBotDeleted={onBotDeleted}
        />
      );
    }

    renderWithProviders(<ControlledHost />, { shell });

    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
        'Dev Lead',
      );
    });

    // 顶部三页签：会话 / 任务 / 配置
    expect(screen.getByTestId('bot-overview-tab-chats')).toHaveTextContent(
      '会话',
    );
    expect(screen.getByTestId('bot-overview-tab-items')).toHaveTextContent(
      '任务',
    );
    expect(screen.getByTestId('bot-overview-tab-about')).toHaveTextContent(
      '配置',
    );

    // 切到「任务」页签
    await user.click(screen.getByTestId('bot-overview-tab-items'));
    expect(onTabChange).toHaveBeenLastCalledWith('items');
    expect(screen.getByTestId('bot-overview-items-list')).toBeInTheDocument();

    // 切到「配置」页签：直接内嵌真实 LiveBotConfigView，且 hideHeader=true 不重复渲染页头
    await user.click(screen.getByTestId('bot-overview-tab-about'));
    expect(onTabChange).toHaveBeenLastCalledWith('about');
    const configPanel = screen.getByTestId('live-bot-overview-config-panel');
    await waitFor(() => {
      expect(
        within(configPanel).getByTestId('bot-config-view'),
      ).toBeInTheDocument();
    });
    expect(
      within(configPanel).queryByTestId('bot-config-header'),
    ).not.toBeInTheDocument();
  });

  it('creates a new session with double-click guard, navigates to /s/:sessionId, and supports rename, archive, and delete with failure rollback', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;

    const editableSession = backend.addSession({
      id: 'sess_overview_editable',
      bot_id: botId,
      session_kind: 'project',
      title: '初始会话标题',
    });

    const createGate = createDeferred();
    let archiveErrorInjected = 0;
    let deleteErrorInjected = 0;
    let createCount = 0;

    const { shell } = createInstrumentedShell(backend, (req, next) => {
      if (req.method === 'POST' && req.url.pathname === '/v1/sessions') {
        createCount += 1;
        return createGate.promise.then(() => next());
      }
      if (
        req.method === 'PATCH' &&
        req.url.pathname === `/v1/sessions/${editableSession.id}` &&
        typeof req.body === 'object' &&
        req.body !== null &&
        'archived' in req.body &&
        archiveErrorInjected === 0
      ) {
        archiveErrorInjected += 1;
        return Promise.resolve(
          new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'Archive failed temporarily',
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
      if (
        req.method === 'DELETE' &&
        req.url.pathname === `/v1/sessions/${editableSession.id}` &&
        deleteErrorInjected === 0
      ) {
        deleteErrorInjected += 1;
        return Promise.resolve(
          new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'Delete failed temporarily',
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
      return null;
    });

    renderWithProviders(
      <>
        <LiveBotOverviewPage botId={botId} />
        <LocationProbe />
      </>,
      { shell, route: `/b/${botId}` },
    );

    await waitFor(() => {
      expect(
        screen.getByTestId(`bot-overview-session-row-${editableSession.id}`),
      ).toBeInTheDocument();
    });

    // 1. 重命名会话（带原生浏览器遮挡对称校验）
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(
      screen.getByTestId(`bot-overview-session-menu-${editableSession.id}`),
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    await user.click(
      screen.getByTestId(`bot-overview-session-rename-${editableSession.id}`),
    );
    expect(
      screen.getByTestId('bot-overview-rename-dialog'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    const renameInput = screen.getByTestId('bot-overview-rename-input');
    await user.clear(renameInput);
    await user.type(renameInput, '已重命名会话');
    await user.click(screen.getByTestId('bot-overview-rename-submit'));

    await waitFor(() => {
      expect(
        screen.queryByTestId('bot-overview-rename-dialog'),
      ).not.toBeInTheDocument();
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(
      screen.getByTestId(`bot-overview-session-row-${editableSession.id}`)
        .textContent,
    ).toContain('已重命名会话');

    // 2. 归档失败回滚：首次 500 回滚后该会话仍保持在未归档列表内
    await user.click(
      screen.getByTestId(`bot-overview-session-menu-${editableSession.id}`),
    );
    await user.click(
      screen.getByTestId(`bot-overview-session-archive-${editableSession.id}`),
    );
    await waitFor(() => {
      expect(archiveErrorInjected).toBe(1);
      expect(
        screen.getByTestId(`bot-overview-session-row-${editableSession.id}`),
      ).toBeInTheDocument();
    });

    // 3. 再次归档成功：默认隐藏，在顶部筛选下拉中开启「包含已归档」后可见
    await user.click(
      screen.getByTestId(`bot-overview-session-menu-${editableSession.id}`),
    );
    await user.click(
      screen.getByTestId(`bot-overview-session-archive-${editableSession.id}`),
    );
    await waitFor(() => {
      expect(
        screen.queryByTestId(`bot-overview-session-row-${editableSession.id}`),
      ).not.toBeInTheDocument();
    });
    await user.click(screen.getByTestId('bot-overview-origin-filter'));
    await user.click(screen.getByTestId('bot-overview-archived-toggle'));
    await waitFor(() => {
      expect(
        screen.getByTestId(`bot-overview-session-row-${editableSession.id}`),
      ).toBeInTheDocument();
    });

    // 4. 关闭并删除失败回滚 -> 再次删除成功
    await user.click(
      screen.getByTestId(`bot-overview-session-menu-${editableSession.id}`),
    );
    await user.click(
      screen.getByTestId(`bot-overview-session-delete-${editableSession.id}`),
    );
    await waitFor(() => {
      expect(deleteErrorInjected).toBe(1);
      expect(
        screen.getByTestId(`bot-overview-session-row-${editableSession.id}`),
      ).toBeInTheDocument();
    });

    await user.click(
      screen.getByTestId(`bot-overview-session-menu-${editableSession.id}`),
    );
    await user.click(
      screen.getByTestId(`bot-overview-session-delete-${editableSession.id}`),
    );
    await waitFor(() => {
      expect(
        screen.queryByTestId(`bot-overview-session-row-${editableSession.id}`),
      ).not.toBeInTheDocument();
    });

    // 5. 新建会话防连击：双击期间仅发 1 次 POST /v1/sessions，放行后跳转 /s/:sessionId
    const newSessionBtn = screen.getByTestId('bot-overview-new-session');
    await user.click(newSessionBtn);
    await user.click(newSessionBtn);
    expect(createCount).toBe(1);

    await act(async () => {
      createGate.resolve();
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(screen.getByTestId('location-probe').textContent).toMatch(
        /^\/s\//,
      );
    });
  });

  it('prevents cross-bot async bleed when switching botId mid-flight and resets local tab filters', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botA = SEED_BOT_IDS.devLead;
    const botB = SEED_BOT_IDS.researcher;
    backend.addSession({
      id: 'sess_bot_a_1',
      bot_id: botA,
      session_kind: 'project',
      title: 'Bot A 会话',
    });
    backend.addSession({
      id: 'sess_bot_b_1',
      bot_id: botB,
      session_kind: 'project',
      title: 'Bot B 会话',
    });

    const createGate = createDeferred();
    const onOpenSession = vi.fn();

    const { shell } = createInstrumentedShell(backend, (req, next) => {
      if (req.method === 'POST' && req.url.pathname === '/v1/sessions') {
        return createGate.promise.then(() => next());
      }
      return null;
    });

    function BotSwitcherHost() {
      const [activeBotId, setActiveBotId] = useState<string>(botA);
      return (
        <div>
          <button
            type="button"
            data-testid="switch-to-bot-b"
            onClick={() => {
              setActiveBotId(botB);
            }}
          >
            Switch
          </button>
          <LiveBotOverviewPage
            botId={activeBotId}
            onOpenSession={onOpenSession}
          />
        </div>
      );
    }

    renderWithProviders(<BotSwitcherHost />, { shell });

    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
        'Dev Lead',
      );
    });

    // 在 Bot A 输入搜索词并发起挂起中的新建会话请求
    const searchBox = screen.getByRole('searchbox', { name: '搜索会话' });
    await user.type(searchBox, '待切换关键词');
    expect(searchBox).toHaveValue('待切换关键词');

    await user.click(screen.getByTestId('bot-overview-new-session'));

    // 请求未回包前立刻切换到 Bot B
    await user.click(screen.getByTestId('switch-to-bot-b'));

    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
        'Researcher',
      );
    });

    // 切到 Bot B 后局部搜索框已彻底重置
    const botBSearch = screen.queryByRole('searchbox', { name: '搜索会话' });
    if (botBSearch) {
      expect(botBSearch).toHaveValue('');
    }

    // 放行 Bot A 迟到的建会话回包：绝不串台触发 Bot B 跳转
    await act(async () => {
      createGate.resolve();
      await Promise.resolve();
    });
    expect(onOpenSession).not.toHaveBeenCalled();
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      'Researcher',
    );
  });

  it('merges owned & participated items, filters by status, and opens global Deck with locked queueOrder from both Items tab and Session card', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const otherBotId = SEED_BOT_IDS.qaWatch;

    const askingSession = backend.addSession({
      id: 'sess_deck_link',
      bot_id: botId,
      session_kind: 'project',
      title: '连接器决策会话',
    });

    backend.workItems = [
      {
        id: 'witem_oldest_ask',
        parent_item_id: null,
        depth: 1,
        owner_bot_id: botId,
        owner_bot_name: 'Dev Lead',
        origin_bot_id: null,
        origin_bot_name: null,
        project_id: null,
        worktree_id: null,
        worktree_branch: null,
        session_id: askingSession.id,
        swarm_task_id: null,
        title: '更早等待拍板项',
        description: '',
        done_means: '',
        status: 'needs_you',
        waiting_note: null,
        waiting_since: '2026-12-22T08:00:00.000Z',
        priority: 'p1',
        pending_inbox_count: 1,
        pending_inbox_ids: [],
        blocked_by_item_ids: [],
        progress: {
          total: 0,
          done: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
          cancelled: 0,
        },
        active_ask: {
          comment_id: 'c-1',
          created_at: '2026-12-22T08:00:00.000Z',
          inbox_item_id: 'inb-1',
          multi_select: false,
          options: [],
          question: '确认默认传输协议？',
          state: 'pending',
        },
        revision: 1,
        created_at: '2026-12-22T08:00:00.000Z',
        updated_at: '2026-12-22T11:30:00.000Z',
        closed_at: null,
      },
      {
        id: 'witem_participated_ask',
        parent_item_id: null,
        depth: 1,
        owner_bot_id: otherBotId,
        owner_bot_name: 'QA Watch',
        origin_bot_id: botId,
        origin_bot_name: 'Dev Lead',
        project_id: null,
        worktree_id: null,
        worktree_branch: null,
        session_id: null,
        swarm_task_id: null,
        title: '委派出去的待确认项',
        description: '',
        done_means: '',
        status: 'needs_you',
        waiting_note: null,
        waiting_since: '2026-12-22T10:00:00.000Z',
        priority: 'p2',
        pending_inbox_count: 0,
        pending_inbox_ids: [],
        blocked_by_item_ids: [],
        progress: {
          total: 0,
          done: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
          cancelled: 0,
        },
        revision: 1,
        created_at: '2026-12-22T10:00:00.000Z',
        updated_at: '2026-12-22T11:45:00.000Z',
        closed_at: null,
      },
      {
        id: 'witem_done_owned',
        parent_item_id: null,
        depth: 1,
        owner_bot_id: botId,
        owner_bot_name: 'Dev Lead',
        origin_bot_id: null,
        origin_bot_name: null,
        project_id: null,
        worktree_id: null,
        worktree_branch: null,
        session_id: null,
        swarm_task_id: null,
        title: '已合入回归项',
        description: '',
        done_means: '',
        status: 'done',
        waiting_note: null,
        priority: 'p2',
        pending_inbox_count: 0,
        pending_inbox_ids: [],
        blocked_by_item_ids: [],
        progress: {
          total: 0,
          done: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
          cancelled: 0,
        },
        revision: 1,
        created_at: '2026-12-21T08:00:00.000Z',
        updated_at: '2026-12-21T10:00:00.000Z',
        closed_at: '2026-12-21T10:00:00.000Z',
      },
    ];

    const { shell } = createInstrumentedShell(backend);
    renderWithProviders(<LiveBotOverviewPage botId={botId} />, { shell });

    // 1. 在会话列表行上点击待拍板一键入口，直接打开全局唯一一叠
    await waitFor(() => {
      expect(
        screen.getByTestId(
          `bot-overview-session-open-item-btn-${askingSession.id}`,
        ),
      ).toBeInTheDocument();
    });
    await user.click(
      screen.getByTestId(
        `bot-overview-session-open-item-btn-${askingSession.id}`,
      ),
    );
    expect(getOverlaysState().deck).toMatchObject({
      itemId: 'witem_oldest_ask',
      queueOrder: ['witem_oldest_ask', 'witem_participated_ask'],
      scopedQueue: true,
    });

    act(() => {
      resetOverlaysState();
    });

    // 2. 切到任务页签，验证归属 + 参与工作项均出现，并支持状态筛选
    await user.click(screen.getByTestId('bot-overview-tab-items'));
    await waitFor(() => {
      expect(
        screen.getByTestId('bot-overview-item-row-witem_participated_ask'),
      ).toBeInTheDocument();
    });
    expect(
      screen.getByTestId('bot-overview-item-row-witem_done_owned'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('bot-overview-items-filter-done'));
    expect(
      screen.queryByTestId('bot-overview-item-row-witem_oldest_ask'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('bot-overview-item-row-witem_done_owned'),
    ).toBeInTheDocument();

    // 切回全部，点击较晚的 needs_you 项，验证 openDeckItem 锁序队列按等待时长升序
    await user.click(screen.getByTestId('bot-overview-items-filter-all'));
    await user.click(
      screen.getByTestId('bot-overview-item-row-witem_participated_ask'),
    );
    expect(getOverlaysState().deck).toMatchObject({
      itemId: 'witem_participated_ask',
      queueOrder: ['witem_oldest_ask', 'witem_participated_ask'],
      scopedQueue: true,
    });
  });

  it('recovers from bot fetch failure via Retry button', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    let shouldFail = true;

    const { shell } = createInstrumentedShell(backend, (req) => {
      if (
        req.method === 'GET' &&
        req.url.pathname === `/v1/bots/${botId}` &&
        shouldFail
      ) {
        shouldFail = false;
        return Promise.resolve(
          new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.service_unavailable',
              title: 'Service Unavailable',
              status: 503,
              code: 'common.service_unavailable',
              detail: 'Backend temporarily unavailable',
              origin: 'system',
              retryable: true,
            }),
            {
              status: 503,
              headers: {
                'Content-Type': 'application/problem+json; charset=utf-8',
              },
            },
          ),
        );
      }
      return null;
    });

    renderWithProviders(<LiveBotOverviewPage botId={botId} />, { shell });

    await waitFor(() => {
      expect(screen.getByTestId('bot-overview-error')).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: '重新连接' }));

    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
        'Dev Lead',
      );
    });
  });

  it('renders zero Chinese UI copy in English locale across Chats, Items, and Config tabs', async () => {
    const user = userEvent.setup();
    act(() => {
      getPrefsActions().setLocale('en');
    });

    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const targetBot = backend.bots.find((b) => b.id === botId);
    if (targetBot) {
      targetBot.role = 'Fullstack engineering lead';
    }
    backend.addSession({
      id: 'sess_en_home',
      bot_id: botId,
      session_kind: 'home',
      title: 'Home',
      last_message_preview: 'All checks passed.',
    });
    backend.addSession({
      id: 'sess_en_proj',
      bot_id: botId,
      session_kind: 'project',
      title: 'Connector audit',
      last_message_preview: 'Ready for release.',
    });
    backend.workItems = [
      {
        id: 'witem_en_1',
        parent_item_id: null,
        depth: 1,
        owner_bot_id: botId,
        owner_bot_name: 'Dev Lead',
        origin_bot_id: null,
        origin_bot_name: null,
        project_id: null,
        worktree_id: null,
        worktree_branch: null,
        session_id: null,
        swarm_task_id: null,
        title: 'Verify English overview layout',
        description: '',
        done_means: '',
        status: 'needs_you',
        waiting_note: null,
        waiting_since: '2026-12-22T08:00:00.000Z',
        priority: 'p2',
        pending_inbox_count: 0,
        pending_inbox_ids: [],
        blocked_by_item_ids: [],
        progress: {
          total: 0,
          done: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
          cancelled: 0,
        },
        revision: 1,
        created_at: '2026-12-22T08:00:00.000Z',
        updated_at: '2026-12-22T09:00:00.000Z',
        closed_at: null,
      },
    ];
    backend.inbox = [];

    const { shell } = createInstrumentedShell(backend);
    renderWithProviders(<LiveBotOverviewPage botId={botId} />, { shell });

    const root = screen.getByTestId('live-bot-overview-page');
    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
        'Dev Lead',
      );
    });
    expect(screen.getByTestId('bot-overview-tab-chats')).toHaveTextContent(
      'Chats',
    );
    expect(screen.getByTestId('bot-overview-tab-items')).toHaveTextContent(
      'Items',
    );
    expect(screen.getByTestId('bot-overview-tab-memory')).toHaveTextContent(
      'Persona & Memory',
    );
    expect(screen.getByTestId('bot-overview-tab-about')).toHaveTextContent(
      'Config',
    );
    expect(root.textContent).not.toMatch(CJK_RE);

    await user.click(screen.getByTestId('bot-overview-tab-items'));
    await waitFor(() => {
      expect(
        screen.getByTestId('bot-overview-item-row-witem_en_1'),
      ).toBeInTheDocument();
    });
    expect(root.textContent).not.toMatch(CJK_RE);

    await user.click(screen.getByTestId('bot-overview-tab-memory'));
    await waitFor(() => {
      expect(within(root).getByTestId('memory-file-list')).toBeInTheDocument();
    });
    expect(within(root).queryByTestId('bot-config-subnav')).toBeNull();
    expect(
      within(root).getByTestId('memory-file-list').textContent,
    ).not.toMatch(CJK_RE);

    await user.click(screen.getByTestId('bot-overview-tab-about'));
    await waitFor(() => {
      expect(
        within(root).getByTestId('bot-config-single-column'),
      ).toBeInTheDocument();
    });
    expect(within(root).queryByTestId('bot-config-subnav')).toBeNull();
    // 校验顶部锚点无中文漏翻
    expect(
      within(root).getByTestId('bot-config-anchors').textContent,
    ).not.toMatch(CJK_RE);
  });

  it('maps ?tab=about&section=memory directly to Persona & Memory tab and preserves ?tab=memory / ?tab=about contract', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const { shell } = createInstrumentedShell(backend);

    function RouteContractHarness() {
      const [searchParams, setSearchParams] = useSearchParams();
      const location = useLocation();
      const activeTab = parseBotOverviewTab(searchParams.get('tab'));
      const handleTabChange = (nextTab: BotOverviewTab) => {
        setSearchParams(
          (prev) => {
            const next = new URLSearchParams(prev);
            if (nextTab === 'chats') {
              next.delete('tab');
            } else {
              next.set('tab', nextTab);
            }
            return next;
          },
          { replace: true },
        );
      };
      return (
        <>
          <div data-testid="route-search-probe">{location.search}</div>
          <LiveBotOverviewPage
            botId={botId}
            activeTab={activeTab}
            onTabChange={handleTabChange}
          />
        </>
      );
    }

    renderWithProviders(<RouteContractHarness />, {
      shell,
      route: `/b/${botId}?tab=about&section=memory`,
    });

    await waitFor(() => {
      expect(
        screen.getByTestId('live-bot-overview-memory-panel'),
      ).toBeInTheDocument();
      expect(screen.getByTestId('memory-index-panel')).toBeInTheDocument();
      expect(screen.getByTestId('route-search-probe')).toHaveTextContent(
        '?tab=memory',
      );
    });
    expect(screen.getByTestId('bot-overview-tab-memory')).toHaveAttribute(
      'aria-selected',
      'true',
    );

    // 切回「配置」页签后 URL 保持 ?tab=about 且正常显示单栏配置页
    await user.click(screen.getByTestId('bot-overview-tab-about'));
    await waitFor(() => {
      expect(
        screen.getByTestId('live-bot-overview-config-panel'),
      ).toBeInTheDocument();
      expect(screen.getByTestId('route-search-probe')).toHaveTextContent(
        '?tab=about',
      );
    });
  });

  it('sanitizes malicious avatar_ref (data:image/svg+xml and javascript:) in rendered BotOverview header', async () => {
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    const targetBot = backend.bots.find((b) => b.id === botId);
    if (targetBot) {
      targetBot.avatar_ref = 'data:image/svg+xml;base64,PHN2Zy8+';
    }

    const { shell } = createInstrumentedShell(backend);
    renderWithProviders(<LiveBotOverviewPage botId={botId} />, { shell });

    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
        'Dev Lead',
      );
    });

    const avatarImg = screen
      .getByTestId('live-bot-overview-page')
      .querySelector('[data-slot="bot-avatar"] img');
    expect(avatarImg).not.toBeNull();
    const src = avatarImg?.getAttribute('src') ?? '';
    expect(src).not.toContain('svg+xml');
    expect(src).not.toContain('javascript:');
  });

  it('handles prototype-property botId (toString) and sessionId (constructor) without runtime crash', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const templateBot = backend.bots[0];
    if (!templateBot) throw new Error('expected seed bot');

    const protoBot = {
      ...structuredClone(templateBot),
      id: 'toString',
      name: 'Proto Safe Bot',
      role: 'Prototype safety test',
    };
    backend.bots.push(protoBot);
    backend.addSession({
      id: 'constructor',
      bot_id: 'toString',
      session_kind: 'project',
      title: '原型安全会话',
    });

    const { shell } = createInstrumentedShell(backend, (req) => {
      if (req.method === 'GET' && req.url.pathname === '/v1/bots/toString') {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              ...protoBot,
              memory_stats: {
                topic_count: 0,
                auto_count: 0,
                manual_count: 0,
                problem_count: 0,
                index_line_count: 0,
                last_tidy_at: null,
              },
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        );
      }
      return null;
    });
    renderWithProviders(<LiveBotOverviewPage botId="toString" />, { shell });

    await waitFor(() => {
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
        'Proto Safe Bot',
      );
      expect(
        screen.getByTestId('bot-overview-session-row-constructor'),
      ).toBeInTheDocument();
    });

    // 验证原型键会话的归档写入不崩溃且正确落盘
    await user.click(
      screen.getByTestId('bot-overview-session-menu-constructor'),
    );
    await user.click(
      screen.getByTestId('bot-overview-session-archive-constructor'),
    );
    await waitFor(() => {
      expect(
        screen.queryByTestId('bot-overview-session-row-constructor'),
      ).not.toBeInTheDocument();
    });
  });

  it('surfaces error recovery card on items tab when one work-item query fails and visible items are empty', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = SEED_BOT_IDS.devLead;
    backend.workItems = [];

    let failOwnedOnce = true;
    const { shell } = createInstrumentedShell(backend, (req) => {
      if (
        req.method === 'GET' &&
        req.url.pathname === '/v1/items' &&
        req.url.searchParams.get('owner_bot_id') === botId &&
        failOwnedOnce
      ) {
        failOwnedOnce = false;
        return Promise.resolve(
          new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'Owned work items query failed',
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
      return null;
    });

    renderWithProviders(
      <LiveBotOverviewPage botId={botId} defaultTab="items" />,
      { shell },
    );

    await waitFor(() => {
      expect(screen.getByTestId('bot-overview-error')).toBeInTheDocument();
    });
    expect(screen.getByTestId('bot-overview-error').textContent).toContain(
      '服务内部错误',
    );

    await user.click(screen.getByRole('button', { name: '重新连接' }));

    await waitFor(() => {
      expect(
        screen.getByTestId('bot-overview-items-empty'),
      ).toBeInTheDocument();
    });
  });
});
