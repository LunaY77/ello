import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  deriveSidebarVisualState,
  filterSettingsGroups,
  REDESIGN_SETTINGS_GROUPS,
  type RedesignBotGroup,
  type RedesignNeedsYouItem,
  type RedesignSettingsTabId,
  type RedesignSidebarBot,
} from './redesign-chrome-types';
import { RedesignSettingsNav } from './RedesignSettingsNav';
import { RedesignSidebar } from './RedesignSidebar';
import { RedesignTopBar } from './RedesignTopBar';

import { TooltipProvider } from '@/components/ui/tooltip';
import { getPrefsActions, getPrefsState } from '@/store/prefs';

const BASE_BOTS: readonly RedesignSidebarBot[] = [
  {
    id: 'bot-lead',
    name: '@主控',
    avatar: 'preset:lead',
    lastSummary: { zh: '设置页改版放哪个月？', en: 'Settings schedule?' },
    lastActivityTime: { zh: '刚刚', en: 'now' },
    status: 'needs_you',
    pendingCount: 1,
  },
  {
    id: 'bot-docs',
    name: '文档',
    avatar: 'preset:studio',
    lastSummary: { zh: '迁移说明初稿', en: 'Migration draft' },
    lastActivityTime: '12m',
    status: 'idle',
  },
];

const BASE_GROUPS: readonly RedesignBotGroup[] = [
  {
    id: 'grp-rd',
    name: { zh: '产品研发', en: 'Product R&D' },
    collapsed: true,
    bots: [
      {
        id: 'bot-fe',
        name: '前端',
        avatar: 'preset:frontend',
        status: 'running',
        pendingCount: 1,
      },
      {
        id: 'bot-be',
        name: '后端',
        avatar: 'preset:backend',
        status: 'needs_you',
        pendingCount: 2,
      },
    ],
  },
];

function makeNeedsYou(count: number): RedesignNeedsYouItem[] {
  return Array.from({ length: count }, (_, idx) => ({
    id: `ny-${idx + 1}`,
    title: {
      zh: `决策事项 ${idx + 1}`,
      en: `Decision item ${idx + 1}`,
    },
    botId: `bot-${idx + 1}`,
    botName: idx === 0 ? '@主控' : `Bot${idx + 1}`,
    botAvatar: 'preset:lead',
    waitingDuration: { zh: `${(idx + 1) * 5} 分钟`, en: `${(idx + 1) * 5}m` },
    waitingMinutes: (idx + 1) * 5,
  }));
}

function HarnessShell({
  initialPinned = false,
  lockExpanded = false,
  needsYouItems = [],
  withSearchInputInQuotaSlot = false,
}: {
  initialPinned?: boolean;
  lockExpanded?: boolean;
  needsYouItems?: readonly RedesignNeedsYouItem[];
  withSearchInputInQuotaSlot?: boolean;
}) {
  const [pinned, setPinned] = useState(initialPinned);
  const [hoverPeek, setHoverPeek] = useState(false);
  const visualState = deriveSidebarVisualState(pinned, hoverPeek);
  const handlePinnedChange = (next: boolean) => {
    setPinned(next);
    setHoverPeek(false);
  };
  return (
    <TooltipProvider>
      <div className="flex">
        <RedesignSidebar
          pinned={pinned}
          onPinnedChange={handlePinnedChange}
          hoverPeek={hoverPeek}
          onHoverPeekChange={setHoverPeek}
          lockExpanded={lockExpanded}
          needsYouItems={needsYouItems}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          activeBotId="bot-lead"
          quotaSlot={
            withSearchInputInQuotaSlot ? (
              <input aria-label="Inline guard input" />
            ) : (
              ({ collapsed }) => (
                <span data-testid="quota-slot-state">
                  {collapsed ? 'mini' : 'wide'}
                </span>
              )
            )
          }
          simulateMacTrafficLights
          isMac
        />
        <RedesignTopBar
          sidebarVisualState={visualState}
          onToggleSidebar={() => {
            handlePinnedChange(!pinned);
          }}
          canGoBack
          canGoForward={false}
          zoomLevel="session"
          activeBot={{
            id: 'bot-lead',
            name: '@主控',
            avatar: 'preset:lead',
            sessionCount: 10,
          }}
          activeSession={{
            id: 'sess-1',
            title: { zh: '主对话', en: 'Home Chat' },
            source: { zh: '飞书', en: 'Feishu' },
          }}
          backgroundProcessCount={2}
          isMac
        />
      </div>
    </TooltipProvider>
  );
}

describe('Redesign/01-Chrome', () => {
  const originalLocale = getPrefsState().locale;

  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    getPrefsActions().setLocale(originalLocale);
  });

  it('enforces single Toggle Sidebar button across collapsed, hover-peek, and pinned states and suppresses immediate re-open on unpin', () => {
    vi.useFakeTimers();
    render(<HarnessShell initialPinned={false} />);

    const sidebar = screen.getByTestId('redesign-sidebar');
    const topbar = screen.getByTestId('redesign-topbar');

    // 1. Collapsed (72px): toggle lives ONLY in TopBar
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');
    expect(sidebar.className).toContain('w-[72px]');
    expect(screen.getAllByTestId('redesign-toggle-sidebar')).toHaveLength(1);
    expect(
      within(topbar).getByTestId('redesign-toggle-sidebar'),
    ).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByTestId('quota-slot-state')).toHaveTextContent('mini');

    // 2. Hover-peek (110ms delay): toggle moves ONLY into Sidebar with hollow icon
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(109);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');
    expect(sidebar.className).toContain('w-[272px]');
    expect(screen.getAllByTestId('redesign-toggle-sidebar')).toHaveLength(1);
    expect(
      within(sidebar).getByTestId('redesign-toggle-sidebar'),
    ).toHaveAttribute('aria-pressed', 'false');
    expect(
      within(topbar).queryByTestId('redesign-toggle-sidebar'),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('quota-slot-state')).toHaveTextContent('wide');

    // 3. Click toggle inside sidebar -> pinned (filled left pane, aria-pressed=true)
    fireEvent.click(within(sidebar).getByTestId('redesign-toggle-sidebar'));
    expect(sidebar).toHaveAttribute('data-visual-state', 'pinned');
    expect(screen.getAllByTestId('redesign-toggle-sidebar')).toHaveLength(1);
    expect(
      within(sidebar).getByTestId('redesign-toggle-sidebar'),
    ).toHaveAttribute('aria-pressed', 'true');

    // 4. Click toggle again -> collapses immediately & suppresses immediate hover re-open until pointer leaves
    fireEvent.pointerDown(
      within(sidebar).getByTestId('redesign-toggle-sidebar'),
      {
        pointerType: 'mouse',
      },
    );
    fireEvent.click(within(sidebar).getByTestId('redesign-toggle-sidebar'));
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');
    expect(screen.getAllByTestId('redesign-toggle-sidebar')).toHaveLength(1);
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(300);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    // Leaving and re-entering re-enables hover-peek
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    // Leaving collapses after 220ms
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(219);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');
  });

  it('supports touch tap expansion and locks expansion during lockExpanded, input focus, and drag guards', () => {
    vi.useFakeTimers();
    const { rerender } = render(
      <HarnessShell
        initialPinned={false}
        lockExpanded
        withSearchInputInQuotaSlot
      />,
    );

    const sidebar = screen.getByTestId('redesign-sidebar');

    // Touch tap expands immediately
    fireEvent.pointerDown(sidebar, { pointerType: 'touch' });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    // Guard 1: external lockExpanded prevents collapse on pointer leave
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    // Releasing lockExpanded schedules 220ms collapse
    rerender(
      <HarnessShell
        initialPinned={false}
        lockExpanded={false}
        withSearchInputInQuotaSlot
      />,
    );
    act(() => {
      vi.advanceTimersByTime(220);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    // Guard 2: input focus inside sidebar prevents collapse
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    const guardInput = screen.getByLabelText('Inline guard input');
    fireEvent.focus(guardInput);
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    fireEvent.blur(guardInput, { relatedTarget: document.body });
    act(() => {
      vi.advanceTimersByTime(220);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    // Guard 3: drag operation locks sidebar until dragEnd
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    fireEvent.dragStart(sidebar);
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    fireEvent.dragEnd(sidebar);
    act(() => {
      vi.advanceTimersByTime(220);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');
  });

  it('hides Needs You section when empty, sorts longest-waiting first and truncates at 4 with overflow label, strips @ from bot names, and preserves collapsed group avatars + pending count', () => {
    const onViewAll = vi.fn();
    const { rerender } = render(
      <TooltipProvider>
        <RedesignSidebar
          pinned
          needsYouItems={[]}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          onViewAllNeedsYou={onViewAll}
        />
      </TooltipProvider>,
    );

    // 0 items -> entire section absent
    expect(
      screen.queryByTestId('redesign-needs-you-section'),
    ).not.toBeInTheDocument();

    // Pure bot name with zero @ prefix
    expect(screen.getByTestId('redesign-bot-row-bot-lead')).toHaveTextContent(
      '主控',
    );
    expect(
      screen.getByTestId('redesign-bot-row-bot-lead').textContent,
    ).not.toContain('@');

    // Collapsed group keeps avatar stack and aggregated pending badge (1 + 2 = 3)
    expect(
      screen.getByTestId('redesign-group-collapsed-meta-grp-rd'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('redesign-group-pending-grp-rd'),
    ).toHaveTextContent('3');

    // 6 items -> sorted longest waiting first (30m -> 25m -> 20m -> 15m), max 4 rows + "还有 2 项"
    rerender(
      <TooltipProvider>
        <RedesignSidebar
          pinned
          needsYouItems={makeNeedsYou(6)}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          onViewAllNeedsYou={onViewAll}
        />
      </TooltipProvider>,
    );

    const section = screen.getByTestId('redesign-needs-you-section');
    const rows = within(section).getAllByTestId(/^redesign-needs-you-row-/);
    expect(rows).toHaveLength(4);
    expect(rows[0]).toHaveAttribute(
      'data-testid',
      'redesign-needs-you-row-ny-6',
    );
    expect(rows[3]).toHaveAttribute(
      'data-testid',
      'redesign-needs-you-row-ny-3',
    );

    const moreBtn = screen.getByTestId('redesign-needs-you-more');
    expect(moreBtn).toHaveTextContent('还有 2 项');
    fireEvent.click(moreBtn);
    expect(onViewAll).toHaveBeenCalledTimes(1);
  });

  it('renders permanent ←/→ navigation, 3-level zoom breadcrumb with source + menu + bg processes, and zero Chinese leakage in English locale', () => {
    getPrefsActions().setLocale('en');

    render(
      <TooltipProvider>
        <div className="flex">
          <RedesignSidebar
            pinned
            needsYouItems={[
              {
                id: 'en-1',
                title: 'Approve deployment window?',
                botId: 'bot-1',
                botName: 'Lead',
                botAvatar: 'preset:lead',
                waitingDuration: '20m',
                waitingMinutes: 20,
              },
              {
                id: 'en-2',
                title: 'Check quota alert',
                botId: 'bot-2',
                botName: 'Ops',
                botAvatar: 'preset:ops',
                waitingDuration: '15m',
                waitingMinutes: 15,
              },
              {
                id: 'en-3',
                title: 'Confirm branch name',
                botId: 'bot-3',
                botName: 'Frontend',
                botAvatar: 'preset:frontend',
                waitingDuration: '10m',
                waitingMinutes: 10,
              },
              {
                id: 'en-4',
                title: 'Review API schema',
                botId: 'bot-4',
                botName: 'Backend',
                botAvatar: 'preset:backend',
                waitingDuration: '5m',
                waitingMinutes: 5,
              },
              {
                id: 'en-5',
                title: 'Release notes review',
                botId: 'bot-5',
                botName: 'Docs',
                botAvatar: 'preset:studio',
                waitingDuration: '2m',
                waitingMinutes: 2,
              },
            ]}
            ungroupedBots={[
              {
                id: 'bot-1',
                name: 'Lead',
                avatar: 'preset:lead',
                lastSummary: 'Waiting for approval',
                lastActivityTime: 'now',
              },
            ]}
            host={{ id: 'local', label: 'This Mac', status: 'online' }}
            isMac
          />
          <RedesignTopBar
            sidebarVisualState="pinned"
            canGoBack
            canGoForward={false}
            zoomLevel="session"
            activeBot={{
              id: 'bot-1',
              name: '@Lead',
              avatar: 'preset:lead',
              sessionCount: 10,
            }}
            activeSession={{
              id: 's1',
              title: 'Home Chat',
              source: 'Feishu',
            }}
            backgroundProcessCount={2}
            isMac
          />
        </div>
      </TooltipProvider>,
    );

    expect(screen.getByTestId('redesign-nav-back')).not.toBeDisabled();
    expect(screen.getByTestId('redesign-nav-forward')).toBeDisabled();
    expect(screen.getByTestId('redesign-nav-forward')).toHaveAttribute(
      'aria-disabled',
      'true',
    );
    expect(screen.getByTestId('redesign-zoom-all-bots')).toHaveTextContent(
      'All Bots',
    );
    expect(screen.getByTestId('redesign-zoom-bot-sessions')).toHaveTextContent(
      "Lead's chats",
    );
    expect(
      screen.getByTestId('redesign-zoom-bot-sessions').textContent,
    ).not.toContain('@');
    expect(
      screen.getByTestId('redesign-zoom-session-source'),
    ).toHaveTextContent('·from Feishu');
    expect(
      screen.getByTestId('redesign-session-menu-trigger'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('redesign-bg-processes')).toHaveTextContent(
      '2 background processes',
    );
    expect(screen.getByTestId('redesign-needs-you-more')).toHaveTextContent(
      '1 more',
    );

    // Zero CJK character leakage anywhere in English render
    expect(document.body.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('renders Settings 12+1 directory with macOS 44px vs fullscreen 12px top band, cross-tab search, and Escape keyboard handling', () => {
    const onSelect = vi.fn<(tab: RedesignSettingsTabId) => void>();
    const onBack = vi.fn();

    const { rerender } = render(
      <RedesignSettingsNav
        activeTab="general"
        onSelectTab={onSelect}
        onBack={onBack}
        simulateMacTrafficLights
      />,
    );

    // 1. 44px top safe band when macOS traffic lights present
    expect(
      screen.getByTestId('redesign-settings-top-band').className,
    ).toContain('h-[44px]');

    // 2. Real 12+1 = 13 sections including migrated `usage`
    const totalSections = REDESIGN_SETTINGS_GROUPS.reduce(
      (sum, group) => sum + group.items.length,
      0,
    );
    expect(totalSections).toBe(13);
    expect(screen.getAllByTestId(/^redesign-settings-item-/)).toHaveLength(13);
    expect(
      screen.getByTestId('redesign-settings-item-usage'),
    ).toHaveTextContent('用量');
    expect(
      screen.getByTestId('redesign-settings-item-general'),
    ).toHaveAttribute('aria-current', 'page');

    // 3. Cross-tab search filters groups and hides empty Workspace group
    const searchInput = screen.getByTestId('redesign-settings-search');
    fireEvent.change(searchInput, { target: { value: 'quota' } });
    expect(
      screen.queryByTestId('redesign-settings-group-workspace'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('redesign-settings-item-usage'),
    ).toBeInTheDocument();

    // Pressing Escape clears non-empty search without exiting settings
    fireEvent.keyDown(searchInput, { key: 'Escape' });
    expect(searchInput).toHaveValue('');
    expect(onBack).not.toHaveBeenCalled();

    // Pressing Escape on empty search returns to workspace
    fireEvent.keyDown(searchInput, { key: 'Escape' });
    expect(onBack).toHaveBeenCalledTimes(1);

    // Unmatched query renders empty state
    fireEvent.change(searchInput, { target: { value: 'nonexistent-xyz' } });
    expect(screen.getByTestId('redesign-settings-empty')).toBeInTheDocument();

    // Fullscreen / non-macOS compacts safe band to 12px & English renders zero Chinese
    act(() => {
      getPrefsActions().setLocale('en');
    });
    rerender(
      <RedesignSettingsNav
        activeTab="usage"
        searchQuery=""
        onSelectTab={onSelect}
        onBack={onBack}
        simulateMacTrafficLights={false}
      />,
    );
    expect(
      screen.getByTestId('redesign-settings-top-band').className,
    ).toContain('h-[12px]');
    expect(
      screen.getByTestId('redesign-settings-item-usage'),
    ).toHaveTextContent('Usage');
    expect(document.body.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('does not lock hover-peek open after mouse clicking a bot button, locks only for keyboard focus, cleans up uncontrolled hoverPeek on external pinned change, and skips suppress when keyboard-unpinning outside', () => {
    vi.useFakeTimers();
    const { rerender } = render(
      <TooltipProvider>
        <RedesignSidebar
          pinned={false}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          activeBotId="bot-lead"
        />
      </TooltipProvider>,
    );

    const sidebar = screen.getByTestId('redesign-sidebar');

    // 1. Mouse hover -> click a bot row -> move mouse out: MUST collapse after 220ms (not stuck open)
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    const botBtn = screen.getByTestId('redesign-bot-row-bot-docs');
    fireEvent.pointerDown(botBtn, { pointerType: 'mouse' });
    fireEvent.focus(botBtn);
    fireEvent.pointerUp(botBtn, { pointerType: 'mouse' });
    fireEvent.click(botBtn);
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(220);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    // 2. Keyboard Tab focus DOES lock hover-peek open until blur leaves sidebar
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    fireEvent.keyDown(document, { key: 'Tab' });
    fireEvent.focus(botBtn);
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    fireEvent.blur(botBtn, { relatedTarget: document.body });
    act(() => {
      vi.advanceTimersByTime(220);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    // 3. External pinned toggle clears uncontrolledHoverPeek and pending open timer
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });

    rerender(
      <TooltipProvider>
        <RedesignSidebar
          pinned
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          activeBotId="bot-lead"
        />
      </TooltipProvider>,
    );
    expect(sidebar).toHaveAttribute('data-visual-state', 'pinned');

    rerender(
      <TooltipProvider>
        <RedesignSidebar
          pinned={false}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          activeBotId="bot-lead"
        />
      </TooltipProvider>,
    );
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    // 4. Keyboard unpin while pointer is OUTSIDE sidebar does NOT suppress next hover
    cleanup();
    const onPinnedChange = vi.fn();
    render(
      <TooltipProvider>
        <RedesignSidebar
          defaultPinned
          onPinnedChange={onPinnedChange}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
        />
      </TooltipProvider>,
    );
    const sidebar2 = screen.getByTestId('redesign-sidebar');
    const toggleBtn = within(sidebar2).getByTestId('redesign-toggle-sidebar');
    fireEvent.keyDown(document, { key: 'Enter' });
    fireEvent.click(toggleBtn);
    expect(sidebar2).toHaveAttribute('data-visual-state', 'collapsed');

    fireEvent.pointerEnter(sidebar2, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(sidebar2).toHaveAttribute('data-visual-state', 'hover-peek');
  });

  it('pairs onAnimationTransition start and end under reduced-motion, transitioncancel, and unmount', () => {
    vi.useFakeTimers();
    const phases: Array<'start' | 'end'> = [];

    // Reduced motion releases synchronously
    const origMatchMedia = window.matchMedia;
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)',
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }));

    try {
      const { rerender, unmount } = render(
        <TooltipProvider>
          <RedesignSidebar
            pinned={false}
            onAnimationTransition={(phase) => {
              phases.push(phase);
            }}
          />
        </TooltipProvider>,
      );

      rerender(
        <TooltipProvider>
          <RedesignSidebar
            pinned
            onAnimationTransition={(phase) => {
              phases.push(phase);
            }}
          />
        </TooltipProvider>,
      );
      expect(phases).toEqual(['start', 'end']);
      unmount();
    } finally {
      window.matchMedia = origMatchMedia;
    }

    // Normal motion: unmount mid-transition strictly emits matching 'end'
    const phases2: Array<'start' | 'end'> = [];
    const { rerender: rerender2, unmount: unmount2 } = render(
      <TooltipProvider>
        <RedesignSidebar
          pinned={false}
          onAnimationTransition={(phase) => {
            phases2.push(phase);
          }}
        />
      </TooltipProvider>,
    );
    rerender2(
      <TooltipProvider>
        <RedesignSidebar
          pinned
          onAnimationTransition={(phase) => {
            phases2.push(phase);
          }}
        />
      </TooltipProvider>,
    );
    expect(phases2).toEqual(['start']);
    unmount2();
    expect(phases2).toEqual(['start', 'end']);
  });

  it('guards Settings Escape against IME composing and key repeat, clears whitespace-only input before exiting, and prioritizes direct item matches in filterSettingsGroups', () => {
    // Item-first priority: searching "用量" matches ONLY `usage` rather than expanding all 6 Service & Usage items
    const usageHits = filterSettingsGroups(REDESIGN_SETTINGS_GROUPS, '用量');
    expect(usageHits).toHaveLength(1);
    expect(usageHits[0]?.items.map((item) => item.id)).toEqual(['usage']);

    // Group-title fallback: searching "工作台" has no direct item match, so expands all 7 Workspace items
    const workspaceHits = filterSettingsGroups(
      REDESIGN_SETTINGS_GROUPS,
      '工作台',
    );
    expect(workspaceHits).toHaveLength(1);
    expect(workspaceHits[0]?.items).toHaveLength(7);

    // Escape IME composing / repeat / whitespace-only query handling
    const onBack = vi.fn();
    render(
      <RedesignSettingsNav
        activeTab="general"
        onSelectTab={() => {}}
        onBack={onBack}
      />,
    );

    const searchInput = screen.getByTestId('redesign-settings-search');
    fireEvent.change(searchInput, { target: { value: '   ' } });

    // IME composing (isComposing or keyCode 229) must NOT clear or exit
    fireEvent.keyDown(searchInput, { key: 'Escape', keyCode: 229 });
    expect(searchInput).toHaveValue('   ');
    expect(onBack).not.toHaveBeenCalled();

    // Repeat Escape must NOT clear or exit
    fireEvent.keyDown(searchInput, { key: 'Escape', repeat: true });
    expect(searchInput).toHaveValue('   ');
    expect(onBack).not.toHaveBeenCalled();

    // Normal Escape clears whitespace-only query without calling onBack
    fireEvent.keyDown(searchInput, { key: 'Escape' });
    expect(searchInput).toHaveValue('');
    expect(onBack).not.toHaveBeenCalled();

    // Escape on empty query calls onBack and prevents default
    const cancelableEvent = new KeyboardEvent('keydown', {
      key: 'Escape',
      bubbles: true,
      cancelable: true,
    });
    const dispatched = searchInput.dispatchEvent(cancelableEvent);
    expect(dispatched).toBe(false);
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it('renders frameless > breadcrumb across zoom levels with shortcut tooltips, light secondary source text, and @container narrow rules', async () => {
    const user = userEvent.setup();
    const { rerender } = render(
      <TooltipProvider delayDuration={0}>
        <RedesignTopBar
          sidebarVisualState="pinned"
          canGoBack
          canGoForward
          zoomLevel="all-bots"
          activeBot={{
            id: 'bot-1',
            name: 'Principal Architecture Coordinator',
            avatar: 'preset:lead',
            sessionCount: 42,
          }}
          activeSession={{
            id: 'sess-1',
            title: 'Cross-Region Database Failover Checklist',
            source: 'GitHub Actions',
          }}
          backgroundProcessCount={3}
          isMac
        />
      </TooltipProvider>,
    );

    const topbar = screen.getByTestId('redesign-topbar');
    expect(topbar.className).toContain('@container');

    // 1. all-bots 层级：当前页无胶囊底、加粗，0 个 › 分隔符，且静态当前页不弹跳转快捷键 Tooltip
    const allBotsBtn = screen.getByTestId('redesign-zoom-all-bots');
    expect(allBotsBtn).toHaveAttribute('aria-current', 'page');
    expect(allBotsBtn).toHaveAttribute('aria-keyshortcuts', 'Meta+Shift+H');
    expect(allBotsBtn.className).toContain('font-semibold');
    expect(allBotsBtn.className).toContain('text-foreground');
    expect(allBotsBtn.className).not.toContain('bg-foreground');
    expect(allBotsBtn.className).not.toContain('bg-paper/70');
    expect(allBotsBtn.className).not.toContain('shadow-paper-lift');
    expect(
      topbar.querySelectorAll('[data-slot="redesign-breadcrumb-sep"]'),
    ).toHaveLength(0);
    await user.hover(allBotsBtn);
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
    await user.unhover(allBotsBtn);

    // 2. bot-sessions 层级：所有 Bot 退为柔和祖先可点态（悬停弹 ⌘⇧H），1 个 › 分隔符，Bot 会话为静态当前页（不弹 Tooltip）
    rerender(
      <TooltipProvider delayDuration={0}>
        <RedesignTopBar
          sidebarVisualState="pinned"
          canGoBack
          canGoForward
          zoomLevel="bot-sessions"
          activeBot={{
            id: 'bot-1',
            name: 'Principal Architecture Coordinator',
            avatar: 'preset:lead',
            sessionCount: 42,
          }}
          activeSession={{
            id: 'sess-1',
            title: 'Cross-Region Database Failover Checklist',
            source: 'GitHub Actions',
          }}
          backgroundProcessCount={3}
          isMac
        />
      </TooltipProvider>,
    );

    expect(
      topbar.querySelectorAll('[data-slot="redesign-breadcrumb-sep"]'),
    ).toHaveLength(1);
    expect(screen.getByTestId('redesign-zoom-all-bots').className).toContain(
      'text-muted-foreground',
    );
    expect(screen.getByTestId('redesign-zoom-all-bots').className).toContain(
      'hover:bg-foreground/[0.06]',
    );
    const botSessionsCurrent = screen.getByTestId('redesign-zoom-bot-sessions');
    expect(botSessionsCurrent).toHaveAttribute('aria-current', 'page');
    expect(botSessionsCurrent).toHaveAttribute(
      'aria-keyshortcuts',
      'Meta+Shift+L',
    );
    expect(botSessionsCurrent.className).toContain('font-semibold');
    expect(botSessionsCurrent.className).toContain('text-foreground');
    expect(botSessionsCurrent.className).not.toContain('bg-foreground');
    expect(botSessionsCurrent.className).not.toContain('bg-paper/70');
    await user.hover(botSessionsCurrent);
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
    await user.unhover(botSessionsCurrent);

    await user.hover(screen.getByTestId('redesign-zoom-all-bots'));
    expect(
      await screen.findByRole('tooltip', { name: /所有 Bot.*⌘⇧H/ }),
    ).toBeInTheDocument();
    await user.unhover(screen.getByTestId('redesign-zoom-all-bots'));

    // 3. session 层级：2 个 › 分隔符，双祖先节点悬停 Tooltip 标注 ⌘⇧H 与 ⌘⇧L
    rerender(
      <TooltipProvider delayDuration={0}>
        <RedesignTopBar
          sidebarVisualState="pinned"
          canGoBack
          canGoForward
          zoomLevel="session"
          activeBot={{
            id: 'bot-1',
            name: 'Principal Architecture Coordinator',
            avatar: 'preset:lead',
            sessionCount: 42,
          }}
          activeSession={{
            id: 'sess-1',
            title: 'Cross-Region Database Failover Checklist',
            source: 'GitHub Actions',
          }}
          backgroundProcessCount={3}
          isMac
        />
      </TooltipProvider>,
    );

    expect(
      topbar.querySelectorAll('[data-slot="redesign-breadcrumb-sep"]'),
    ).toHaveLength(2);
    const botSessionsAncestor = screen.getByTestId(
      'redesign-zoom-bot-sessions',
    );
    expect(botSessionsAncestor.className).toContain('text-muted-foreground');
    expect(botSessionsAncestor.className).not.toContain('bg-paper/70');
    expect(botSessionsAncestor.className).not.toContain('shadow-paper-lift');

    await user.hover(screen.getByTestId('redesign-zoom-all-bots'));
    expect(
      await screen.findByRole('tooltip', { name: /所有 Bot.*⌘⇧H/ }),
    ).toBeInTheDocument();
    const tooltipKbd = document.querySelector(
      '[data-slot="redesign-tooltip-kbd"]',
    );
    expect(tooltipKbd).toHaveTextContent('⌘⇧H');
    expect(tooltipKbd?.className).toContain('border-foreground/[0.12]');

    await user.unhover(screen.getByTestId('redesign-zoom-all-bots'));
    await user.hover(botSessionsAncestor);
    expect(
      await screen.findByRole('tooltip', {
        name: /Principal Architecture Coordinator的会话.*⌘⇧L/,
      }),
    ).toBeInTheDocument();

    const bgBtn = screen.getByTestId('redesign-bg-processes');
    expect(bgBtn).toHaveAttribute('aria-label', '3 个后台进程');
    expect(
      screen.getByTestId('redesign-bg-processes-compact').className,
    ).toContain('@[740px]:hidden');
    expect(
      screen.getByTestId('redesign-bg-processes-full').className,
    ).toContain('@[740px]:inline');

    // 极轻次级来源文字：无胶囊底、无头像、窄屏 < @[750px] 隐去
    const sourceText = screen.getByTestId('redesign-zoom-session-source');
    expect(sourceText).toHaveTextContent('来自 GitHub Actions');
    expect(sourceText.className).not.toContain('bg-foreground/[0.06]');
    expect(sourceText.className).not.toContain('bg-paper-inset');
    expect(sourceText.className).not.toContain('shrink-0');
    expect(sourceText.className).toContain('shrink');
    expect(sourceText.className).toContain('@[750px]:inline-flex');
    expect(
      sourceText.querySelectorAll('[data-slot="bot-avatar"]'),
    ).toHaveLength(0);

    const titleEl = screen.getByTestId('redesign-zoom-session-title');
    expect(titleEl.className).toContain('shrink');
    expect(titleEl.className).toContain('min-w-0');
    expect(titleEl.className).toContain('truncate');
    expect(
      screen.getByTestId('redesign-session-menu-trigger').className,
    ).toContain('shrink-0');

    // 4. 非 macOS 平台显示 Ctrl+Shift+H 与 Ctrl+Shift+L
    rerender(
      <TooltipProvider delayDuration={0}>
        <RedesignTopBar
          sidebarVisualState="pinned"
          canGoBack
          canGoForward
          zoomLevel="session"
          activeBot={{
            id: 'bot-1',
            name: 'Lead',
            avatar: 'preset:lead',
            sessionCount: 5,
          }}
          activeSession={{
            id: 'sess-1',
            title: 'Home',
          }}
          isMac={false}
        />
      </TooltipProvider>,
    );

    expect(screen.getByTestId('redesign-zoom-all-bots')).toHaveAttribute(
      'aria-keyshortcuts',
      'Control+Shift+H',
    );
    expect(screen.getByTestId('redesign-zoom-bot-sessions')).toHaveAttribute(
      'aria-keyshortcuts',
      'Control+Shift+L',
    );
    await user.hover(screen.getByTestId('redesign-zoom-all-bots'));
    expect(
      await screen.findByRole('tooltip', { name: /所有 Bot.*Ctrl\+Shift\+H/ }),
    ).toBeInTheDocument();
    await user.unhover(screen.getByTestId('redesign-zoom-all-bots'));
    await user.hover(screen.getByTestId('redesign-zoom-bot-sessions'));
    expect(
      await screen.findByRole('tooltip', {
        name: /Lead的会话.*Ctrl\+Shift\+L/,
      }),
    ).toBeInTheDocument();
  });
});
