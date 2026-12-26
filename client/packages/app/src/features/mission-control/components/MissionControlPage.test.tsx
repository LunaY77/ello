import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type {
  MissionControlBot,
  MissionControlItem,
} from './mission-control-types';
import { MissionControlPage } from './MissionControlPage';

import { TooltipProvider } from '@/components/ui/tooltip';
import type { DeckItem } from '@/features/approvals';
import type { WorkItemProgressSummary, WorkItemStatus } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';

const EMPTY_PROGRESS: WorkItemProgressSummary = {
  total: 0,
  done: 0,
  cancelled: 0,
  needs_you: 0,
  in_progress: 0,
  waiting: 0,
};

function makeItem(
  overrides: Partial<MissionControlItem> & {
    id: string;
    title: string;
    status: WorkItemStatus;
    owner_bot_id: string;
    owner_bot_name: string;
  },
): MissionControlItem {
  return {
    blocked_by_item_ids: [],
    created_at: '2026-12-23T08:00:00.000Z',
    depth: overrides.parent_item_id ? 1 : 0,
    description: '',
    done_means: '',
    pending_inbox_count: overrides.status === 'needs_you' ? 1 : 0,
    pending_inbox_ids:
      overrides.status === 'needs_you' ? [`inbox-${overrides.id}`] : [],
    priority: 'p1',
    progress: EMPTY_PROGRESS,
    revision: 1,
    updated_at: '2026-12-23T09:20:00.000Z',
    ...overrides,
  };
}

function buildFixture(lang: 'zh' | 'en' = 'zh') {
  const isEn = lang === 'en';
  const bots: MissionControlBot[] = [
    {
      id: 'bot-lead',
      name: isEn ? '@Lead' : '@主控',
      avatar_ref: 'preset:lead',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-backend',
      name: isEn ? 'Backend' : '后端',
      avatar_ref: 'preset:backend',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-frontend',
      name: isEn ? 'Frontend' : '前端',
      avatar_ref: 'preset:frontend',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-docs',
      name: isEn ? 'Docs' : '文档',
      avatar_ref: 'preset:studio',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-paused',
      name: isEn ? 'Archive Ops' : '归档运维',
      avatar_ref: 'preset:ops',
      enabled: true,
      paused: true,
    },
  ];

  const child112 = makeItem({
    id: 'wi-112',
    title: isEn ? 'Default OneBot transport?' : 'OneBot 默认用哪种连接？',
    done_means: isEn ? 'Pick default transport' : '确定默认连接协议',
    status: 'needs_you',
    parent_item_id: 'wi-101',
    parent_title: isEn ? 'Connector runtime split' : '连接器适配器拆分',
    owner_bot_id: 'bot-backend',
    owner_bot_name: isEn ? 'Backend' : '后端',
    origin_bot_id: 'bot-lead',
    origin_bot_name: isEn ? '@Lead' : '@主控',
    waiting_since: '2026-12-23T09:10:00.000Z',
  });

  const child113 = makeItem({
    id: 'wi-113',
    title: isEn ? '720px narrow breakpoint layout' : '720px 窄屏断点适配',
    status: 'done',
    parent_item_id: 'wi-101',
    owner_bot_id: 'bot-frontend',
    owner_bot_name: isEn ? 'Frontend' : '前端',
    origin_bot_id: 'bot-lead',
    origin_bot_name: isEn ? 'Lead' : '主控',
  });

  const item104 = makeItem({
    id: 'wi-104',
    title: isEn ? 'December release scope' : '12 月发布范围',
    done_means: isEn ? 'Lock 0.9.2 scope' : '锁定 0.9.2 发布范围',
    status: 'needs_you',
    owner_bot_id: 'bot-lead',
    owner_bot_name: isEn ? '@Lead' : '@主控',
    waiting_since: '2026-12-23T08:40:00.000Z',
  });

  const item109 = makeItem({
    id: 'wi-109',
    title: isEn ? 'Paused bot pending task' : '已暂停 Bot 待确认事项',
    status: 'needs_you',
    owner_bot_id: 'bot-paused',
    owner_bot_name: isEn ? 'Archive Ops' : '归档运维',
    waiting_since: '2026-12-23T09:15:00.000Z',
  });

  const item101 = makeItem({
    id: 'wi-101',
    title: isEn ? 'Connector runtime split' : '连接器适配器拆分',
    status: 'in_progress',
    owner_bot_id: 'bot-lead',
    owner_bot_name: isEn ? 'Lead' : '主控',
    progress: {
      ...EMPTY_PROGRESS,
      total: 2,
      done: 1,
      needs_you: 1,
    },
  });

  const item108 = makeItem({
    id: 'wi-108',
    title: isEn ? 'Wait for TestFlight review' : '等待 TestFlight 审核',
    status: 'waiting',
    waiting_note: isEn ? 'Review queue' : '苹果审核队列',
    blocked_by_item_ids: ['wi-104'],
    owner_bot_id: 'bot-frontend',
    owner_bot_name: isEn ? 'Frontend' : '前端',
  });

  const item115 = makeItem({
    id: 'wi-115',
    title: isEn ? 'Plan Android SSE sync' : '规划 Android SSE 同步',
    status: 'planned',
    owner_bot_id: 'bot-backend',
    owner_bot_name: isEn ? 'Backend' : '后端',
  });

  const doneRootItems = [
    makeItem({
      id: 'wi-098',
      title: isEn ? 'Completed smoke suite' : '已完成冒烟迁移',
      status: 'done',
      owner_bot_id: 'bot-backend',
      owner_bot_name: isEn ? 'Backend' : '后端',
    }),
  ];

  const deckItemsById: Record<string, DeckItem> = {
    'wi-104': {
      id: 'wi-104',
      title: item104.title,
      doneMeans: item104.done_means,
      status: 'needs_you',
      waitStartedAt: Date.parse('2026-12-23T08:40:00.000Z'),
      waitLabel: isEn ? '40m' : '40 分钟',
      bot: {
        id: 'bot-lead',
        name: isEn ? 'Lead' : '主控',
        avatar: 'preset:lead',
      },
      sessionId: 'sess-104',
      sessionTitle: isEn ? 'Main chat' : '主对话',
      activities: [],
      question: {
        askId: 'ask-104',
        prompt: isEn
          ? 'Ship settings update in Dec or Jan?'
          : '设置页方案放 12 月还是 1 月？',
        options: [
          {
            id: 'opt-jan',
            label: isEn ? 'Defer to January' : '挪到 1 月',
            recommended: true,
          },
          {
            id: 'opt-dec',
            label: isEn ? 'Ship in December' : '12 月一起发',
          },
        ],
        shortcutsEnabled: true,
      },
      sourceExcerpt: {
        sessionId: 'sess-104',
        sessionTitle: isEn ? 'Main chat' : '主对话',
        state: 'anchored',
        anchor: {
          sessionId: 'sess-104',
          nodeId: 'n-104',
          seq: 1,
          reachable: true,
        },
        messages: [
          {
            id: 'm-1',
            nodeId: 'n-104',
            seq: 1,
            role: 'assistant',
            content: isEn
              ? 'Connector split is ready to ship first.'
              : '连接器拆分已具备先发条件。',
          },
        ],
      },
    },
    'wi-112': {
      id: 'wi-112',
      title: child112.title,
      doneMeans: child112.done_means,
      status: 'needs_you',
      waitStartedAt: Date.parse('2026-12-23T09:10:00.000Z'),
      waitLabel: isEn ? '10m' : '10 分钟',
      bot: {
        id: 'bot-backend',
        name: isEn ? 'Backend' : '后端',
        avatar: 'preset:backend',
      },
      sessionId: 'sess-112',
      sessionTitle: isEn ? 'OneBot chat' : 'OneBot 对话',
      activities: [],
      question: {
        askId: 'ask-112',
        prompt: isEn ? 'Pick OneBot transport' : '选择 OneBot 协议',
        options: [
          {
            id: 'opt-ws',
            label: isEn ? 'Reverse WS' : '反向 WS',
            recommended: true,
          },
        ],
        shortcutsEnabled: true,
      },
      sourceExcerpt: {
        state: 'no_session',
        messages: [],
      },
    },
    'wi-109': {
      id: 'wi-109',
      title: item109.title,
      status: 'needs_you',
      waitStartedAt: Date.parse('2026-12-23T09:15:00.000Z'),
      waitLabel: isEn ? '5m' : '5 分钟',
      bot: {
        id: 'bot-paused',
        name: isEn ? 'Archive Ops' : '归档运维',
        avatar: 'preset:ops',
      },
      activities: [],
      question: {
        askId: 'ask-109',
        prompt: isEn ? 'Archive standby pipeline?' : '是否归档备用流水线？',
        options: [{ id: 'opt-yes', label: isEn ? 'Archive' : '归档' }],
        shortcutsEnabled: true,
      },
      sourceExcerpt: { state: 'no_session', messages: [] },
    },
  };

  return {
    bots,
    items: [item104, item109, item101, item108, item115],
    childrenByParent: { 'wi-101': [child112, child113] },
    needsYouChildren: [child112],
    doneRootItems,
    deckItemsById,
  };
}

function buildManyBots(
  baseBots: readonly MissionControlBot[],
  lang: 'zh' | 'en' = 'zh',
): MissionControlBot[] {
  const isEn = lang === 'en';
  return [
    ...baseBots,
    {
      id: 'bot-qa',
      name: isEn ? 'QA' : '验收',
      avatar_ref: 'preset:acceptance',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-reviewer',
      name: isEn ? 'Reviewer' : '审查',
      avatar_ref: 'preset:backend-reviewer',
      enabled: true,
      paused: false,
    },
  ];
}

function renderWithTooltip(ui: React.ReactElement) {
  return render(<TooltipProvider>{ui}</TooltipProvider>);
}

describe('MissionControlPage', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  afterEach(() => {
    cleanup();
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
    vi.restoreAllMocks();
  });

  it('renders flat list with flattened historical children, exact header-to-row count match, zero short-id hash codes, zero tree stems/progress rings, unified breathing dot, and single compact Bot dropdown', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');

    const { rerender } = renderWithTooltip(
      <MissionControlPage
        items={fixture.items}
        childrenByParent={fixture.childrenByParent}
        needsYouChildren={fixture.needsYouChildren}
        doneRootItems={fixture.doneRootItems}
        bots={fixture.bots}
        deckItemsById={fixture.deckItemsById}
      />,
    );

    // 1. Right drawer & "+ New Item" completely absent
    expect(screen.queryByTestId('mc-drawer-shell')).toBeNull();
    expect(screen.queryByText(/\+\s*New Item/i)).toBeNull();
    expect(screen.queryByTestId('deck-dialog')).toBeNull();

    // 2. Neutral --floor (--bot-chroma: 0)
    const root = screen.getByTestId('mission-control-page');
    expect(root.style.getPropertyValue('--bot-chroma')).toBe('0');

    // 3. Bucket order: needs_you -> in_progress -> waiting -> planned
    const groups = Array.from(
      root.querySelectorAll<HTMLElement>('[data-slot="mc-group"]'),
    ).map((el) => el.dataset.bucket);
    expect(groups).toEqual(['needs_you', 'in_progress', 'waiting', 'planned']);

    // 4. Zero '@' prefix, zero 4-char random short codes, zero Braille spinner characters
    expect(root.textContent).not.toContain('@主控');
    expect(root.textContent).not.toContain('@Lead');
    expect(root.textContent).not.toMatch(/#[A-Z0-9]{4}\b/);
    expect(root.textContent).not.toMatch(/[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]/);

    // 5. Flat list: historical item with parent_item_id (wi-112) is flattened (NOT dropped and NOT double-projected),
    // zero tree stems, zero expand chevrons, zero ProgressRing
    expect(root.querySelectorAll('[data-slot="mc-tree-stem"]')).toHaveLength(0);
    expect(root.querySelectorAll('[data-slot="mc-expand-btn"]')).toHaveLength(
      0,
    );
    expect(
      root.querySelectorAll('[data-slot="work-item-progress"]'),
    ).toHaveLength(0);
    expect(root.querySelectorAll('[data-row-variant="child"]')).toHaveLength(0);

    const flatChildRows = root.querySelectorAll('[data-item-id="wi-112"]');
    expect(flatChildRows).toHaveLength(1);
    expect(flatChildRows[0]).toHaveAttribute('data-row-key', 'item:wi-112');
    expect(flatChildRows[0]).toHaveAttribute('data-row-variant', 'flat');

    // Header count strictly equals exact rendered row count (5 roots + 1 active flattened child wi-112 = 6)
    const renderedRows = root.querySelectorAll('[data-slot="mc-row"]');
    expect(renderedRows).toHaveLength(6);
    expect(screen.getByTestId('mc-active-count')).toHaveTextContent('6 项任务');

    // Running row renders cool-blue running status glyph
    expect(
      root.querySelectorAll('[data-slot="mc-status-running"]').length,
    ).toBeGreaterThan(0);

    // 6. Single compact Bot dropdown always used (even for <= 6 bots), zero duplicate second-row chip strip
    expect(screen.getByTestId('mc-bot-trigger')).toBeInTheDocument();
    expect(screen.queryByTestId('mc-live-strip')).toBeNull();

    // 7. Switching to All keeps Done collapsed by default; expanding shows both done root and flattened done child
    await user.click(screen.getByTestId('mc-scope-all'));
    const doneToggle = screen.getByTestId('mc-done-toggle');
    expect(doneToggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('已完成冒烟迁移')).toBeNull();

    await user.click(doneToggle);
    expect(doneToggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('已完成冒烟迁移')).toBeInTheDocument();
    expect(screen.getByText('720px 窄屏断点适配')).toBeInTheDocument();

    // 8. Opening Bot Popover with a purely running bot renders unified cool-blue breathing dot (> 0)
    const runningOnlyItems = fixture.items.filter(
      (it) => it.status !== 'needs_you',
    );
    rerender(
      <TooltipProvider>
        <MissionControlPage
          key="running-breath-dot"
          items={runningOnlyItems}
          doneRootItems={fixture.doneRootItems}
          bots={buildManyBots(fixture.bots, 'zh')}
          deckItemsById={fixture.deckItemsById}
        />
      </TooltipProvider>,
    );
    expect(screen.getByTestId('mc-bot-trigger')).toBeInTheDocument();
    expect(screen.queryByTestId('mc-live-strip')).toBeNull();
    await user.click(screen.getByTestId('mc-bot-trigger'));
    const popover = screen.getByTestId('mc-bot-popover');
    expect(
      popover.querySelectorAll('[data-slot="mc-running-breath-dot"]').length,
    ).toBeGreaterThan(0);
  });

  it('opens real DeckDialog on click, sets inert on background list, submits & advances to next, and restores exact focus on Esc', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');
    const onDecisionSubmit = vi.fn();

    renderWithTooltip(
      <MissionControlPage
        items={fixture.items}
        bots={fixture.bots}
        deckItemsById={fixture.deckItemsById}
        onDecisionSubmit={onDecisionSubmit}
      />,
    );

    const listSurface = screen.getByTestId('mc-list-surface');
    expect(listSurface).not.toHaveAttribute('inert');

    // Click wi-104 row to open real DeckDialog (2 needs_you items -> stack depth 1, queue 1 / 2)
    const row104 = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-104"]',
    );
    expect(row104).not.toBeNull();
    if (row104) {
      await user.click(row104);
    }

    const deck = screen.getByTestId('deck-dialog');
    expect(deck).toHaveAttribute('data-item-id', 'wi-104');
    expect(deck).toHaveAttribute('data-stack-depth', '1');
    expect(screen.getByTestId('deck-queue-counter')).toHaveTextContent('1 / 2');
    expect(listSurface).toHaveAttribute('inert');
    expect(listSurface).toHaveAttribute('aria-hidden', 'true');

    // Background j/k/B must be ignored while Deck is open
    await user.keyboard('j');
    await user.keyboard('b');
    expect(screen.queryByTestId('mc-bot-popover')).toBeNull();
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-item-id',
      'wi-104',
    );

    // Submit decision option 1 inside real DeckDialog -> auto-focuses Next button
    await user.click(screen.getByText('挪到 1 月'));
    expect(onDecisionSubmit).toHaveBeenCalledWith(
      'wi-104',
      expect.objectContaining({
        mode: 'decide',
        selectedOptionIds: ['opt-jan'],
      }),
    );

    const nextBtn = screen.getByTestId('deck-next-primary-btn');
    expect(nextBtn).toHaveFocus();

    // Advance to next item (wi-109)
    await user.click(nextBtn);
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-item-id',
      'wi-109',
    );

    // Press Escape -> closes DeckDialog, clears inert, moves selectedRowKey & focus to wi-109 row
    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('deck-dialog')).toBeNull();
    expect(listSurface).not.toHaveAttribute('inert');

    const row109 = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-109"]',
    );
    expect(row109).not.toBeNull();
    expect(row109).toHaveAttribute('data-selected', 'true');
    expect(row109).toHaveFocus();
  });

  it('supports j/k/Enter/B///Cmd+Shift+U keyboard loop and enforces IME, repeat, editable, inert, and overlay guards', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');

    renderWithTooltip(
      <MissionControlPage
        items={fixture.items}
        bots={fixture.bots}
        deckItemsById={fixture.deckItemsById}
      />,
    );

    // Initial selection rests gently on first Needs you row without auto-opening Deck
    const firstRow = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-104"]',
    );
    expect(firstRow).toHaveAttribute('data-selected', 'true');

    // j moves down to wi-109, k moves back up to wi-104
    await user.keyboard('j');
    expect(
      document.querySelector('[data-row-key="item:wi-109"]'),
    ).toHaveAttribute('data-selected', 'true');
    await user.keyboard('k');
    expect(
      document.querySelector('[data-row-key="item:wi-104"]'),
    ).toHaveAttribute('data-selected', 'true');

    // event.repeat must be ignored
    fireEvent.keyDown(window, { key: 'j', repeat: true });
    expect(
      document.querySelector('[data-row-key="item:wi-104"]'),
    ).toHaveAttribute('data-selected', 'true');

    // IME composing & keyCode 229 must be ignored
    fireEvent.keyDown(window, { key: 'Enter', isComposing: true });
    fireEvent.keyDown(window, { key: 'Enter', keyCode: 229 });
    expect(screen.queryByTestId('deck-dialog')).toBeNull();

    // C and e shortcuts must never open Deck or mutate anything
    await user.keyboard('c');
    await user.keyboard('e');
    expect(screen.queryByTestId('deck-dialog')).toBeNull();

    // Foreground dialog blocks list shortcuts
    const fakeModal = document.createElement('div');
    fakeModal.setAttribute('role', 'dialog');
    document.body.appendChild(fakeModal);
    fireEvent.keyDown(window, { key: 'Enter' });
    expect(screen.queryByTestId('deck-dialog')).toBeNull();
    fakeModal.remove();

    // Enter opens real DeckDialog for focused row wi-104
    await user.keyboard('{Enter}');
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-item-id',
      'wi-104',
    );
    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('deck-dialog')).toBeNull();

    // B always opens searchable multi-select Bot Popover regardless of bot count (<= 6 included),
    // preserving paused active Bot & zero Braille spinner characters
    await user.keyboard('b');
    const popover = screen.getByTestId('mc-bot-popover');
    expect(within(popover).getByText(/归档运维/)).toBeInTheDocument();
    expect(within(popover).getByText(/已暂停/)).toBeInTheDocument();
    expect(popover.textContent).not.toMatch(/[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]/);

    // Clicking option keeps Popover open for multi-select
    await user.click(screen.getByTestId('mc-bot-option-bot-docs'));
    expect(screen.getByTestId('mc-bot-popover')).toBeInTheDocument();

    // Close popover via Escape, then verify single idle bot empty state -> Cmd+Shift+U urgent jump clears filter & opens Deck on oldest needs_you (wi-104)
    await user.keyboard('{Escape}');
    expect(screen.getByTestId('mc-empty')).toBeInTheDocument();

    fireEvent.keyDown(window, { key: 'u', metaKey: true, shiftKey: true });
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-item-id',
      'wi-104',
    );
    await user.keyboard('{Escape}');

    // '/' focuses search input; typing inside editable input does not trigger j/k/B/Enter
    await user.keyboard('/');
    const searchInput = screen.getByTestId('mc-search-input');
    expect(searchInput).toHaveFocus();
    await user.keyboard('b');
    expect(screen.queryByTestId('mc-bot-popover')).toBeNull();
    expect(searchInput).toHaveValue('b');
  });

  it('renders All clear strip, idle bot dual-button empty state, filtered empty state, loading, and error retry states', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');
    const onChatWithBot = vi.fn();
    const onRetry = vi.fn();

    // 1. All clear quiet strip (0 needs_you + running item) — bilingual zh/en + localized row age
    const recentIso = new Date(Date.now() - 2 * 60_000).toISOString();
    const nonNeedsYouItems = fixture.items
      .filter((i) => i.status !== 'needs_you')
      .map((i, idx) => (idx === 0 ? { ...i, updated_at: recentIso } : i));
    const { rerender } = renderWithTooltip(
      <MissionControlPage
        items={nonNeedsYouItems}
        bots={fixture.bots}
        onChatWithBot={onChatWithBot}
      />,
    );
    expect(screen.getByTestId('mc-all-clear')).toHaveTextContent('全部就绪');
    expect(screen.getByTestId('mc-all-clear').textContent).not.toContain(
      'All clear',
    );
    const zhAgeEl = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-101"] [data-slot="mc-row-age"]',
    );
    expect(zhAgeEl?.textContent).toBe('2 分钟前');

    // Switch to English locale and confirm All clear + compact English age
    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(screen.getByTestId('mc-all-clear')).toHaveTextContent('All clear');
    expect(
      document.querySelector<HTMLElement>(
        '[data-row-key="item:wi-101"] [data-slot="mc-row-age"]',
      )?.textContent,
    ).toBe('2m');
    act(() => {
      getPrefsActions().setLocale('zh-CN');
    });

    // Clicking non-needs_you row when 0 needs_you exist opens DeckDialog with no queue counter & stack depth 0
    const row101 = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-101"]',
    );
    if (row101) {
      await user.click(row101);
    }
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-stack-depth',
      '0',
    );
    expect(screen.queryByTestId('deck-queue-counter')).toBeNull();
    await user.keyboard('{Escape}');

    // 2. Single idle bot dual-button empty state
    rerender(
      <TooltipProvider>
        <MissionControlPage
          key="idle-bot"
          items={fixture.items}
          bots={fixture.bots}
          initialSelectedBotIds={['bot-docs']}
          onChatWithBot={onChatWithBot}
        />
      </TooltipProvider>,
    );
    expect(screen.getByTestId('mc-empty')).toHaveTextContent(
      '文档 当前无活跃工作项',
    );
    await user.click(screen.getByTestId('mc-chat-bot-btn'));
    expect(onChatWithBot).toHaveBeenCalledWith('bot-docs');
    await user.click(screen.getByTestId('mc-view-all-bots-btn'));
    expect(screen.queryByTestId('mc-empty')).toBeNull();

    // 3. Loading skeleton state
    rerender(
      <TooltipProvider>
        <MissionControlPage
          key="loading"
          items={[]}
          bots={fixture.bots}
          loading
        />
      </TooltipProvider>,
    );
    expect(screen.getByTestId('mc-loading')).toBeInTheDocument();

    // 4. Error retry state
    rerender(
      <TooltipProvider>
        <MissionControlPage
          key="error"
          items={[]}
          bots={fixture.bots}
          error="HTTP 503"
          onRetry={onRetry}
        />
      </TooltipProvider>,
    );
    expect(screen.getByRole('alert')).toHaveTextContent('HTTP 503');
    await user.click(screen.getByTestId('mc-retry-btn'));
    expect(onRetry).toHaveBeenCalledTimes(1);

    // 5. Search 150ms debounce to filtered empty & reset
    vi.useFakeTimers();
    try {
      rerender(
        <TooltipProvider>
          <MissionControlPage
            key="search"
            items={fixture.items}
            bots={fixture.bots}
          />
        </TooltipProvider>,
      );
      fireEvent.change(screen.getByTestId('mc-search-input'), {
        target: { value: 'no-match-xyz' },
      });
      act(() => {
        vi.advanceTimersByTime(160);
      });
      expect(screen.getByTestId('mc-empty')).toHaveTextContent(
        '未找到匹配的工作项',
      );
      fireEvent.click(screen.getByTestId('mc-reset-filters-btn'));
      expect(screen.queryByTestId('mc-empty')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('renders zero Chinese characters in en locale across list, Bot Popover, and real DeckDialog', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('en');
    const fixture = buildFixture('en');

    renderWithTooltip(
      <MissionControlPage
        items={fixture.items}
        doneRootItems={fixture.doneRootItems}
        bots={buildManyBots(fixture.bots, 'en')}
        deckItemsById={fixture.deckItemsById}
      />,
    );

    const cjkRe = /[\u4e00-\u9fff]/;
    expect(document.body.textContent).not.toMatch(cjkRe);

    // Open Bot Popover in en locale (> 6 bots)
    await user.click(screen.getByTestId('mc-bot-trigger'));
    expect(screen.getByTestId('mc-bot-popover')).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(cjkRe);
    await user.keyboard('{Escape}');

    // Open real DeckDialog in en locale
    const row104 = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-104"]',
    );
    if (row104) {
      await user.click(row104);
    }
    expect(screen.getByTestId('deck-dialog')).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(cjkRe);
  });

  it('scopes Deck queue strictly to single-Bot filter so answering never leaps to filtered-out bots', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');

    renderWithTooltip(
      <MissionControlPage
        items={fixture.items}
        bots={fixture.bots}
        deckItemsById={fixture.deckItemsById}
        initialSelectedBotIds={['bot-paused']}
      />,
    );

    // Only wi-109 belongs to bot-paused
    const row109 = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-109"]',
    );
    expect(row109).not.toBeNull();
    if (row109) {
      await user.click(row109);
    }

    const deck = screen.getByTestId('deck-dialog');
    expect(deck).toHaveAttribute('data-item-id', 'wi-109');
    expect(deck).toHaveAttribute('data-stack-depth', '0');
    // Single item in queue hides queue counter pill (only shown for multi-item queues)
    expect(screen.queryByTestId('deck-queue-counter')).toBeNull();

    // Submit decision -> must NOT leak filtered-out wi-104 as "next"
    await user.click(screen.getByText('归档'));
    expect(screen.queryByTestId('deck-next-primary-btn')).toBeNull();
    expect(screen.getByTestId('deck-done-close-btn')).toBeInTheDocument();
  });

  it('manages native browser occlusion for Bot Popover (> 6 bots), closes Popover before opening Deck, and restores focus on clear buttons', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');

    const { unmount } = renderWithTooltip(
      <MissionControlPage
        items={fixture.items}
        bots={buildManyBots(fixture.bots, 'zh')}
        deckItemsById={fixture.deckItemsById}
        initialSelectedBotIds={['bot-lead']}
        initialSearchText="发布"
      />,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 1. Search clear returns focus to search input (never document.body)
    await user.click(screen.getByTestId('mc-search-clear'));
    expect(screen.getByTestId('mc-search-input')).toHaveFocus();

    // 2. Inline Bot clear returns focus to Bot trigger (never document.body)
    await user.click(screen.getByTestId('mc-bot-clear'));
    expect(screen.getByTestId('mc-bot-trigger')).toHaveFocus();

    // 3. Opening Bot Popover increments occlusion count; Popover clear restores focus to popover search
    await user.click(screen.getByTestId('mc-bot-trigger'));
    expect(screen.getByTestId('mc-bot-popover')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByTestId('mc-bot-option-bot-lead'));
    await user.click(screen.getByTestId('mc-bot-popover-clear'));
    expect(screen.getByTestId('mc-bot-popover-search')).toHaveFocus();

    // 4. Clicking a row while Bot Popover is open closes Popover and cleanly opens Deck (Esc works without deadlock)
    const row104 = document.querySelector<HTMLElement>(
      '[data-row-key="item:wi-104"]',
    );
    expect(row104).not.toBeNull();
    if (row104) {
      fireEvent.click(row104);
    }
    expect(screen.queryByTestId('mc-bot-popover')).toBeNull();
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-item-id',
      'wi-104',
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('deck-dialog')).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 5. Unmounting while Bot Popover is open symmetrically resets occlusion count to 0
    await user.click(screen.getByTestId('mc-bot-trigger'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('prevents global Enter from hijacking focused buttons and guards Escape against IME and repeat in filter bar', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');

    renderWithTooltip(
      <MissionControlPage
        items={fixture.items}
        doneRootItems={fixture.doneRootItems}
        bots={fixture.bots}
        deckItemsById={fixture.deckItemsById}
      />,
    );

    // 1. Pressing Enter on focused scope button toggles All without opening DeckDialog
    const scopeAllBtn = screen.getByTestId('mc-scope-all');
    scopeAllBtn.focus();
    await user.keyboard('{Enter}');
    expect(scopeAllBtn).toHaveAttribute('aria-pressed', 'true');
    expect(screen.queryByTestId('deck-dialog')).toBeNull();

    // 2. Pressing Enter on focused Bot dropdown trigger opens Popover without opening DeckDialog
    const botTrigger = screen.getByTestId('mc-bot-trigger');
    botTrigger.focus();
    await user.keyboard('{Enter}');
    expect(screen.getByTestId('mc-bot-popover')).toBeInTheDocument();
    expect(screen.queryByTestId('deck-dialog')).toBeNull();
    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('mc-bot-popover')).toBeNull();

    // 3. Search input Escape respects IME composing & repeat, plain Escape blurs cleanly
    const searchInput = screen.getByTestId('mc-search-input');
    searchInput.focus();
    fireEvent.keyDown(searchInput, { key: 'Escape', isComposing: true });
    expect(searchInput).toHaveFocus();
    fireEvent.keyDown(searchInput, { key: 'Escape', keyCode: 229 });
    expect(searchInput).toHaveFocus();
    fireEvent.keyDown(searchInput, { key: 'Escape', repeat: true });
    expect(searchInput).toHaveFocus();
    fireEvent.keyDown(searchInput, { key: 'Escape' });
    expect(searchInput).not.toHaveFocus();

    // 4. Bot Popover Escape respects IME composing & repeat
    await user.click(screen.getByTestId('mc-bot-trigger'));
    const popoverSearch = screen.getByTestId('mc-bot-popover-search');
    fireEvent.keyDown(popoverSearch, { key: 'Escape', isComposing: true });
    fireEvent.keyDown(popoverSearch, { key: 'Escape', repeat: true });
    expect(screen.getByTestId('mc-bot-popover')).toBeInTheDocument();
  });

  it('handles prototype-chain item IDs, omits duplicate All clear strip on global empty, and renders cool-blue arc for in_progress', async () => {
    const user = userEvent.setup();
    const fixture = buildFixture('zh');

    // 1. Global 0-task empty state does NOT duplicate All clear strip
    const { rerender } = renderWithTooltip(
      <MissionControlPage items={[]} bots={fixture.bots} />,
    );
    expect(screen.getByTestId('mc-empty')).toBeInTheDocument();
    expect(screen.queryByTestId('mc-all-clear')).toBeNull();

    // 2. Prototype-chain IDs ("constructor", "hasOwnProperty") and cool-blue in_progress glyph
    const protoItem = makeItem({
      id: 'constructor',
      title: 'Prototype key task',
      status: 'needs_you',
      owner_bot_id: 'bot-lead',
      owner_bot_name: '主控',
    });
    const runningItem = makeItem({
      id: 'hasOwnProperty',
      title: 'Running blue arc task',
      status: 'in_progress',
      owner_bot_id: 'bot-backend',
      owner_bot_name: '后端',
    });

    rerender(
      <TooltipProvider>
        <MissionControlPage
          key="proto"
          items={[protoItem, runningItem]}
          bots={fixture.bots}
        />
      </TooltipProvider>,
    );

    const runningRow = document.querySelector<HTMLElement>(
      '[data-row-key="item:hasOwnProperty"]',
    );
    expect(
      runningRow?.querySelector('[data-slot="mc-status-running"]'),
    ).not.toBeNull();

    const protoRow = document.querySelector<HTMLElement>(
      '[data-row-key="item:constructor"]',
    );
    expect(protoRow).not.toBeNull();
    if (protoRow) {
      await user.click(protoRow);
    }
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-item-id',
      'constructor',
    );
  });

  it('P1-5: consumes cross-route urgentJumpSeq once data finishes loading without swallowing initial mount or re-triggering after consumed', () => {
    const fixture = buildFixture();
    const onOpenDeckItem = vi.fn();
    const onConsumeUrgentJump = vi.fn();

    // 1. 首次跨路由挂载：urgentJumpSeq=1 但列表仍在 loading，暂缓消费不吞号
    const { rerender, unmount } = render(
      <TooltipProvider>
        <MissionControlPage
          items={[]}
          bots={fixture.bots}
          loading
          urgentJumpSeq={1}
          consumedUrgentJumpSeq={0}
          onConsumeUrgentJump={onConsumeUrgentJump}
          onOpenDeckItem={onOpenDeckItem}
        />
      </TooltipProvider>,
    );
    expect(onOpenDeckItem).not.toHaveBeenCalled();
    expect(onConsumeUrgentJump).not.toHaveBeenCalled();

    // 2. 数据加载完成后自动打开最紧急待处理项并标记已消费序号 1
    rerender(
      <TooltipProvider>
        <MissionControlPage
          items={fixture.items}
          childrenByParent={fixture.childrenByParent}
          bots={fixture.bots}
          loading={false}
          urgentJumpSeq={1}
          consumedUrgentJumpSeq={0}
          onConsumeUrgentJump={onConsumeUrgentJump}
          onOpenDeckItem={onOpenDeckItem}
        />
      </TooltipProvider>,
    );
    expect(onConsumeUrgentJump).toHaveBeenCalledWith(1);
    expect(onOpenDeckItem).toHaveBeenCalledTimes(1);
    expect(onOpenDeckItem).toHaveBeenCalledWith('wi-104', expect.any(Array), {
      scopedQueue: false,
    });

    // 3. 普通重访页面（已消费序号 === urgentJumpSeq === 1）不会重复弹窗
    unmount();
    onOpenDeckItem.mockClear();
    onConsumeUrgentJump.mockClear();
    render(
      <TooltipProvider>
        <MissionControlPage
          items={fixture.items}
          childrenByParent={fixture.childrenByParent}
          bots={fixture.bots}
          loading={false}
          urgentJumpSeq={1}
          consumedUrgentJumpSeq={1}
          onConsumeUrgentJump={onConsumeUrgentJump}
          onOpenDeckItem={onOpenDeckItem}
        />
      </TooltipProvider>,
    );
    expect(onOpenDeckItem).not.toHaveBeenCalled();
    expect(onConsumeUrgentJump).not.toHaveBeenCalled();
  });
});
