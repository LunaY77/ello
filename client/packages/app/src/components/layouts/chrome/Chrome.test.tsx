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

import { AppSidebar } from './AppSidebar';
import {
  deriveSidebarVisualState,
  filterSettingsGroups,
  SETTINGS_NAV_GROUPS,
  type BotGroup,
  type NeedsYouItem,
  type SettingsTabId,
  type SidebarBot,
} from './chrome-types';
import { SettingsNav } from './SettingsNav';
import { TopBar } from './TopBar';

import { TooltipProvider } from '@/components/ui/tooltip';
import { getPrefsActions, getPrefsState } from '@/store/prefs';

const BASE_BOTS: readonly SidebarBot[] = [
  {
    id: 'bot-lead',
    name: '@主控',
    avatar: 'preset:lead',
    lastSummary: { zh: '连接器拆分放哪个月？', en: 'Connector schedule?' },
    lastActivityTime: { zh: '刚刚', en: 'now' },
    status: 'needs_you',
    pendingCount: 1,
  },
  {
    id: 'bot-docs',
    name: '文档',
    avatar: 'preset:studio',
    lastSummary: { zh: 'API 文档初稿', en: 'API guide draft' },
    lastActivityTime: '12m',
    status: 'idle',
  },
];

const BASE_GROUPS: readonly BotGroup[] = [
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

function makeNeedsYou(count: number): NeedsYouItem[] {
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
  needsYouItems?: readonly NeedsYouItem[];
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
        <AppSidebar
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
        <TopBar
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

describe('Chrome/AppShell', () => {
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

    const sidebar = screen.getByTestId('chrome-sidebar');
    const topbar = screen.getByTestId('chrome-topbar');

    // 1. Collapsed (56px): toggle lives ONLY in TopBar
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');
    expect(sidebar.className).toContain('w-[56px]');
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(within(topbar).getByTestId('chrome-toggle-sidebar')).toHaveAttribute(
      'aria-pressed',
      'false',
    );
    expect(screen.getByTestId('quota-slot-state')).toHaveTextContent('mini');

    // 2. Hover-peek (90ms delay): 56px rail NEVER expands DOM width (0px layout push); detached floating card opens at left: 64px
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(89);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');
    expect(sidebar.className).toContain('w-[56px]');
    const floatingCard = screen.getByTestId('detached-floating-card');
    expect(floatingCard).toHaveAttribute('data-open', 'true');
    expect(floatingCard.className).toContain('fixed');
    expect(floatingCard.className).toContain('left-[64px]');
    expect(floatingCard.className).toContain('w-[260px]');
    expect(floatingCard.className).toContain('bg-popover');
    // Toggle remains single inside TopBar so TopBar suffers 0px horizontal shift during hover-peek
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(within(topbar).getByTestId('chrome-toggle-sidebar')).toHaveAttribute(
      'aria-pressed',
      'false',
    );
    expect(screen.getByTestId('quota-slot-state')).toHaveTextContent('mini');

    // 3. Click toggle (or floating pin) -> pinned 260px (filled left pane, aria-pressed=true)
    fireEvent.click(screen.getByTestId('chrome-floating-pin-btn'));
    expect(sidebar).toHaveAttribute('data-visual-state', 'pinned');
    expect(sidebar.className).toContain('w-[260px]');
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    expect(
      within(sidebar).getByTestId('chrome-toggle-sidebar'),
    ).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('quota-slot-state')).toHaveTextContent('wide');

    // 4. Click toggle again -> collapses to 56px immediately & suppresses immediate hover re-open until pointer leaves
    fireEvent.pointerDown(
      within(sidebar).getByTestId('chrome-toggle-sidebar'),
      {
        pointerType: 'mouse',
      },
    );
    fireEvent.click(within(sidebar).getByTestId('chrome-toggle-sidebar'));
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');
    expect(sidebar.className).toContain('w-[56px]');
    expect(screen.getAllByTestId('chrome-toggle-sidebar')).toHaveLength(1);
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(300);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'collapsed');

    // Leaving and re-entering re-enables detached floating card after 90ms
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(90);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    // Leaving collapses detached floating card after 160ms
    fireEvent.pointerLeave(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(159);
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

    const sidebar = screen.getByTestId('chrome-sidebar');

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
        <AppSidebar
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
      screen.queryByTestId('chrome-needs-you-section'),
    ).not.toBeInTheDocument();

    // Pure bot name with zero @ prefix
    expect(screen.getByTestId('chrome-bot-row-bot-lead')).toHaveTextContent(
      '主控',
    );
    expect(
      screen.getByTestId('chrome-bot-row-bot-lead').textContent,
    ).not.toContain('@');

    // Collapsed group keeps avatar stack and aggregated pending badge (1 + 2 = 3)
    expect(
      screen.getByTestId('chrome-group-collapsed-meta-grp-rd'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('chrome-group-pending-grp-rd')).toHaveTextContent(
      '3',
    );

    // 6 items -> single-line 36px pending launcher ("等你拍板 6 项 · 一叠 ⌘⇧D"), zero multi-row duplication
    rerender(
      <TooltipProvider>
        <AppSidebar
          pinned
          isMac
          needsYouItems={makeNeedsYou(6)}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          onViewAllNeedsYou={onViewAll}
        />
      </TooltipProvider>,
    );

    const section = screen.getByTestId('chrome-needs-you-section');
    expect(
      within(section).queryAllByTestId(/^chrome-needs-you-row-/),
    ).toHaveLength(0);
    const launcher = screen.getByTestId('chrome-attn-launcher');
    expect(launcher.className).toContain('h-[36px]');
    expect(launcher).toHaveTextContent('等你拍板');
    expect(screen.getByTestId('chrome-needs-you-count')).toHaveTextContent(
      '6 项',
    );
    expect(launcher).toHaveTextContent('一叠 ⌘⇧D');
    fireEvent.click(launcher);
    expect(onViewAll).toHaveBeenCalledTimes(1);
  });

  it('renders permanent ←/→ navigation, 3-level zoom breadcrumb with source + menu + bg processes, and zero Chinese leakage in English locale', () => {
    getPrefsActions().setLocale('en');

    render(
      <TooltipProvider>
        <div className="flex">
          <AppSidebar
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
          <TopBar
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

    expect(screen.getByTestId('chrome-nav-back')).not.toBeDisabled();
    expect(screen.getByTestId('chrome-nav-forward')).toBeDisabled();
    expect(screen.getByTestId('chrome-nav-forward')).toHaveAttribute(
      'aria-disabled',
      'true',
    );
    expect(screen.getByTestId('chrome-zoom-all-bots')).toHaveTextContent(
      'Command Stage',
    );
    expect(screen.getByTestId('chrome-zoom-bot-sessions')).toHaveTextContent(
      'Lead',
    );
    expect(
      screen.getByTestId('chrome-zoom-bot-sessions').textContent,
    ).not.toContain('chats');
    expect(
      screen.getByTestId('chrome-zoom-bot-sessions').textContent,
    ).not.toContain('@');
    expect(screen.getByTestId('chrome-zoom-session-source')).toHaveTextContent(
      '·from Feishu',
    );
    expect(
      screen.getByTestId('chrome-session-menu-trigger'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('chrome-bg-processes')).toHaveTextContent(
      '2 background processes',
    );
    expect(screen.getByTestId('chrome-attn-launcher')).toHaveTextContent(
      'Needs you',
    );
    expect(screen.getByTestId('chrome-attn-launcher')).toHaveTextContent(
      'Deck ⌘⇧D',
    );

    // Zero CJK character leakage anywhere in English render
    expect(document.body.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('renders Settings 8-section directory with macOS 44px vs fullscreen 12px top band, cross-tab search, and Escape keyboard handling', () => {
    const onSelect = vi.fn<(tab: SettingsTabId) => void>();
    const onBack = vi.fn();

    const { rerender } = render(
      <SettingsNav
        activeTab="general"
        onSelectTab={onSelect}
        onBack={onBack}
        simulateMacTrafficLights
      />,
    );

    // 1. 44px top safe band when macOS traffic lights present
    expect(screen.getByTestId('chrome-settings-top-band').className).toContain(
      'h-[44px]',
    );

    // 2. 8 grouped sections including Engines & Models, Usage, Connection & Diagnostics
    const totalSections = SETTINGS_NAV_GROUPS.reduce(
      (sum, group) => sum + group.items.length,
      0,
    );
    expect(totalSections).toBe(8);
    expect(screen.getAllByTestId(/^chrome-settings-item-/)).toHaveLength(8);
    expect(screen.getByTestId('chrome-settings-item-usage')).toHaveTextContent(
      '用量',
    );
    expect(screen.getByTestId('chrome-settings-item-general')).toHaveAttribute(
      'aria-current',
      'page',
    );

    // 3. Cross-tab search filters groups and hides empty Workspace group
    const searchInput = screen.getByTestId('chrome-settings-search');
    fireEvent.change(searchInput, { target: { value: 'quota' } });
    expect(
      screen.queryByTestId('chrome-settings-group-workspace'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('chrome-settings-item-usage'),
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
    expect(screen.getByTestId('chrome-settings-empty')).toBeInTheDocument();

    // Fullscreen / non-macOS compacts safe band to 12px & English renders zero Chinese
    act(() => {
      getPrefsActions().setLocale('en');
    });
    rerender(
      <SettingsNav
        activeTab="usage"
        searchQuery=""
        onSelectTab={onSelect}
        onBack={onBack}
        simulateMacTrafficLights={false}
      />,
    );
    expect(screen.getByTestId('chrome-settings-top-band').className).toContain(
      'h-[12px]',
    );
    expect(screen.getByTestId('chrome-settings-item-usage')).toHaveTextContent(
      'Usage',
    );
    expect(document.body.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('does not lock hover-peek open after mouse clicking a bot button, locks only for keyboard focus, cleans up uncontrolled hoverPeek on external pinned change, and skips suppress when keyboard-unpinning outside', () => {
    vi.useFakeTimers();
    const { rerender } = render(
      <TooltipProvider>
        <AppSidebar
          pinned={false}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
          activeBotId="bot-lead"
        />
      </TooltipProvider>,
    );

    const sidebar = screen.getByTestId('chrome-sidebar');

    // 1. Mouse hover -> click a bot row -> move mouse out: MUST collapse after 220ms
    fireEvent.pointerEnter(sidebar, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(sidebar).toHaveAttribute('data-visual-state', 'hover-peek');

    const botBtn = screen.getByTestId('chrome-bot-row-bot-docs');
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
        <AppSidebar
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
        <AppSidebar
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
        <AppSidebar
          defaultPinned
          onPinnedChange={onPinnedChange}
          ungroupedBots={BASE_BOTS}
          groups={BASE_GROUPS}
        />
      </TooltipProvider>,
    );
    const sidebar2 = screen.getByTestId('chrome-sidebar');
    const toggleBtn = within(sidebar2).getByTestId('chrome-toggle-sidebar');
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
          <AppSidebar
            pinned={false}
            onAnimationTransition={(phase) => {
              phases.push(phase);
            }}
          />
        </TooltipProvider>,
      );

      rerender(
        <TooltipProvider>
          <AppSidebar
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
        <AppSidebar
          pinned={false}
          onAnimationTransition={(phase) => {
            phases2.push(phase);
          }}
        />
      </TooltipProvider>,
    );
    rerender2(
      <TooltipProvider>
        <AppSidebar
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
    const usageHits = filterSettingsGroups(SETTINGS_NAV_GROUPS, '用量');
    expect(usageHits).toHaveLength(1);
    expect(usageHits[0]?.items.map((item) => item.id)).toEqual(['usage']);

    // Group-title fallback: searching "工作台" has no direct item match, so expands all 5 Workspace items
    const workspaceHits = filterSettingsGroups(SETTINGS_NAV_GROUPS, '工作台');
    expect(workspaceHits).toHaveLength(1);
    expect(workspaceHits[0]?.items).toHaveLength(5);

    // Escape IME composing / repeat / whitespace-only query handling
    const onBack = vi.fn();
    render(
      <SettingsNav
        activeTab="general"
        onSelectTab={() => {}}
        onBack={onBack}
      />,
    );

    const searchInput = screen.getByTestId('chrome-settings-search');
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
        <TopBar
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

    const topbar = screen.getByTestId('chrome-topbar');
    expect(topbar.className).toContain('@container');

    // 1. all-bots 层级：当前页无胶囊底、加粗，0 个 › 分隔符，且静态当前页不弹跳转快捷键 Tooltip
    const allBotsBtn = screen.getByTestId('chrome-zoom-all-bots');
    expect(allBotsBtn).toHaveAttribute('aria-current', 'page');
    expect(allBotsBtn).toHaveAttribute('aria-keyshortcuts', 'Meta+Shift+H');
    expect(allBotsBtn.className).toContain('font-semibold');
    expect(allBotsBtn.className).toContain('text-foreground');
    expect(allBotsBtn.className).not.toContain('bg-foreground');
    expect(allBotsBtn.className).not.toContain('bg-paper/70');
    expect(allBotsBtn.className).not.toContain('shadow-paper-lift');
    expect(
      topbar.querySelectorAll('[data-slot="chrome-breadcrumb-sep"]'),
    ).toHaveLength(0);
    await user.hover(allBotsBtn);
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
    await user.unhover(allBotsBtn);

    // 2. bot-sessions 层级：所有 Bot 退为柔和祖先可点态（悬停弹 ⌘⇧H），1 个 › 分隔符，Bot 会话为静态当前页（不弹 Tooltip）
    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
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
      topbar.querySelectorAll('[data-slot="chrome-breadcrumb-sep"]'),
    ).toHaveLength(1);
    expect(screen.getByTestId('chrome-zoom-all-bots').className).toContain(
      'text-muted-foreground',
    );
    expect(screen.getByTestId('chrome-zoom-all-bots').className).toContain(
      'hover:bg-foreground/[0.06]',
    );
    const botSessionsCurrent = screen.getByTestId('chrome-zoom-bot-sessions');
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

    await user.hover(screen.getByTestId('chrome-zoom-all-bots'));
    expect(
      await screen.findByRole('tooltip', { name: /全局舞台.*⌘⇧H/ }),
    ).toBeInTheDocument();
    await user.unhover(screen.getByTestId('chrome-zoom-all-bots'));

    // 3. session 层级：2 个 › 分隔符，双祖先节点悬停 Tooltip 标注 ⌘⇧H 与 ⌘⇧L
    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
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
      topbar.querySelectorAll('[data-slot="chrome-breadcrumb-sep"]'),
    ).toHaveLength(2);
    const botSessionsAncestor = screen.getByTestId('chrome-zoom-bot-sessions');
    expect(botSessionsAncestor.className).toContain('text-muted-foreground');
    expect(botSessionsAncestor.className).not.toContain('bg-paper/70');
    expect(botSessionsAncestor.className).not.toContain('shadow-paper-lift');

    await user.hover(screen.getByTestId('chrome-zoom-all-bots'));
    expect(
      await screen.findByRole('tooltip', { name: /全局舞台.*⌘⇧H/ }),
    ).toBeInTheDocument();
    const tooltipKbd = document.querySelector(
      '[data-slot="chrome-tooltip-kbd"]',
    );
    expect(tooltipKbd).toHaveTextContent('⌘⇧H');
    expect(tooltipKbd?.className).toContain('border-foreground/[0.12]');

    await user.unhover(screen.getByTestId('chrome-zoom-all-bots'));
    await user.hover(botSessionsAncestor);
    expect(
      await screen.findByRole('tooltip', {
        name: /Principal Architecture Coordinator.*⌘⇧L/,
      }),
    ).toBeInTheDocument();

    const bgBtn = screen.getByTestId('chrome-bg-processes');
    expect(bgBtn).toHaveAttribute('aria-label', '3 个后台进程');
    expect(
      screen.getByTestId('chrome-bg-processes-compact').className,
    ).toContain('@[740px]:hidden');
    expect(screen.getByTestId('chrome-bg-processes-full').className).toContain(
      '@[740px]:inline',
    );

    // 极轻次级来源文字：无胶囊底、无头像、窄屏 < @[750px] 隐去
    const sourceText = screen.getByTestId('chrome-zoom-session-source');
    expect(sourceText).toHaveTextContent('来自 GitHub Actions');
    expect(sourceText.className).not.toContain('bg-foreground/[0.06]');
    expect(sourceText.className).not.toContain('bg-paper-inset');
    expect(sourceText.className).not.toContain('shrink-0');
    expect(sourceText.className).toContain('shrink');
    expect(sourceText.className).toContain('@[750px]:inline-flex');
    expect(
      sourceText.querySelectorAll('[data-slot="bot-avatar"]'),
    ).toHaveLength(0);

    const titleEl = screen.getByTestId('chrome-zoom-session-title');
    expect(titleEl.className).toContain('shrink');
    expect(titleEl.className).toContain('min-w-0');
    expect(titleEl.className).toContain('truncate');
    expect(
      screen.getByTestId('chrome-session-menu-trigger').className,
    ).toContain('shrink-0');

    // 4. 非 macOS 平台显示 Ctrl+Shift+H 与 Ctrl+Shift+L
    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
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

    expect(screen.getByTestId('chrome-zoom-all-bots')).toHaveAttribute(
      'aria-keyshortcuts',
      'Control+Shift+H',
    );
    expect(screen.getByTestId('chrome-zoom-bot-sessions')).toHaveAttribute(
      'aria-keyshortcuts',
      'Control+Shift+L',
    );
    await user.hover(screen.getByTestId('chrome-zoom-all-bots'));
    expect(
      await screen.findByRole('tooltip', { name: /全局舞台.*Ctrl\+Shift\+H/ }),
    ).toBeInTheDocument();
    await user.unhover(screen.getByTestId('chrome-zoom-all-bots'));
    await user.hover(screen.getByTestId('chrome-zoom-bot-sessions'));
    expect(
      await screen.findByRole('tooltip', {
        name: /Lead.*Ctrl\+Shift\+L/,
      }),
    ).toBeInTheDocument();

    // 5. 全局页面（任务 / 自动化 / 连接器）展示「所有 Bot › 当前页」，且「所有 Bot」可点击返回
    const onSelectAllBots = vi.fn();
    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
          sidebarVisualState="pinned"
          canGoBack
          canGoForward={false}
          zoomLevel="global-page"
          globalPage={{
            id: 'automations',
            title: { zh: '自动化', en: 'Automations' },
          }}
          onSelectAllBots={onSelectAllBots}
          isMac
        />
      </TooltipProvider>,
    );
    expect(screen.getByTestId('chrome-zoom-all-bots')).not.toHaveAttribute(
      'aria-current',
    );
    expect(screen.getByTestId('chrome-zoom-global-page')).toHaveTextContent(
      '自动化',
    );
    expect(screen.getByTestId('chrome-zoom-global-page')).toHaveAttribute(
      'aria-current',
      'page',
    );
    await user.click(screen.getByTestId('chrome-zoom-all-bots'));
    expect(onSelectAllBots).toHaveBeenCalledTimes(1);
  });

  it('renders 56px rail stage pending badge, detached floating card with 100% opaque avatars and rail hover linkage, and footer theme toggle between DND and Settings', async () => {
    const user = userEvent.setup();
    const onOpenDeck = vi.fn();
    const onToggleTheme = vi.fn();
    const onCreateBotSession = vi.fn();
    const onOpenBotProfile = vi.fn();
    const needsYou: readonly NeedsYouItem[] = [
      {
        id: 'ny-1',
        title: '审批一',
        botId: 'b1',
        botName: '主控',
        waitingDuration: '5 分钟',
      },
      {
        id: 'ny-2',
        title: '审批二',
        botId: 'b2',
        botName: '开发',
        waitingDuration: '2 分钟',
      },
    ];
    const bots: readonly SidebarBot[] = [
      {
        id: 'b1',
        name: '主控',
        avatar: 'preset:lead',
        status: 'needs_you',
        pendingCount: 2,
      },
      {
        id: 'b2',
        name: '开发',
        avatar: 'preset:backend',
        status: 'running',
        activeRunCount: 1,
      },
    ];

    const { rerender } = render(
      <TooltipProvider delayDuration={0}>
        <AppSidebar
          pinned={false}
          hoverPeek
          needsYouItems={needsYou}
          onOpenDeck={onOpenDeck}
          ungroupedBots={bots}
          activeBotId="b1"
          themeMode="dark"
          onToggleTheme={onToggleTheme}
          onCreateBotSession={onCreateBotSession}
          onOpenBotProfile={onOpenBotProfile}
        />
      </TooltipProvider>,
    );

    // 1. 56px 窄轨：顶导舞台图标承载阻塞待拍板角标 2；底栏含一键主题切换按钮
    expect(screen.getByTestId('chrome-sidebar').className).toContain(
      'w-[56px]',
    );
    expect(screen.getByTestId('chrome-needs-you-count')).toHaveTextContent('2');
    expect(screen.getByTestId('chrome-toggle-theme')).toHaveAttribute(
      'data-theme-mode',
      'dark',
    );
    await user.click(screen.getByTestId('chrome-toggle-theme'));
    expect(onToggleTheme).toHaveBeenCalledTimes(1);

    // 2. 独立悬浮卡片：left: 64px、最大高度对齐 DESIGN.md §5.2（min(560px, calc(100vh - 104px))）、全员头像祖先链严格零低透明洗白（opacity === 1），悬停窄轨或键盘聚焦均联动露出 + / ⚙
    const floatingCard = screen.getByTestId('detached-floating-card');
    expect(floatingCard).toHaveAttribute('data-open', 'true');
    expect(floatingCard.className).toContain('left-[64px]');
    expect(floatingCard.className).toContain(
      'max-h-[min(560px,calc(100vh-104px))]',
    );
    const floatingAvatars = floatingCard.querySelectorAll(
      '[data-slot="bot-avatar"]',
    );
    expect(floatingAvatars.length).toBe(2);
    for (const avatarEl of floatingAvatars) {
      let cur: HTMLElement | null = avatarEl as HTMLElement;
      while (cur && cur !== floatingCard) {
        expect(cur.className).not.toMatch(
          /\bopacity-(?:0|[1-9]\d?|\[0\.\d+\])\b/,
        );
        cur = cur.parentElement;
      }
    }

    // 悬停窄轨第二个 Bot（b2）联动高亮右侧悬浮卡并露出 + / ⚙ 微钮
    fireEvent.pointerEnter(screen.getByTestId('chrome-bot-row-b2'));
    await user.click(screen.getByTestId('chrome-floating-bot-new-b2'));
    expect(onCreateBotSession).toHaveBeenCalledWith(bots[1]);
    await user.click(screen.getByTestId('chrome-floating-bot-profile-b2'));
    expect(onOpenBotProfile).toHaveBeenCalledWith(bots[1]);

    // 键盘焦点移至悬浮卡中第一个 Bot（b1）时，同样联动高亮并露出 + / ⚙ 微钮
    fireEvent.focus(screen.getByTestId('chrome-floating-bot-btn-b1'));
    expect(screen.getByTestId('chrome-floating-bot-new-b1')).toBeVisible();
    expect(screen.getByTestId('chrome-floating-bot-profile-b1')).toBeVisible();

    // 点击悬浮卡顶部单行待办条直接打开全局一叠
    await user.click(screen.getByTestId('chrome-floating-attn-launcher'));
    expect(onOpenDeck).toHaveBeenCalledTimes(1);

    // 3. 260px 展开态：单行 36px 待办条，底栏主题切换按钮严格位于免打扰铃铛与设置齿轮之间
    rerender(
      <TooltipProvider delayDuration={0}>
        <AppSidebar
          pinned
          needsYouItems={needsYou}
          onOpenDeck={onOpenDeck}
          ungroupedBots={bots}
          activeBotId="b1"
          themeMode="light"
          onToggleTheme={onToggleTheme}
        />
      </TooltipProvider>,
    );
    expect(screen.getByTestId('chrome-sidebar').className).toContain(
      'w-[260px]',
    );
    expect(screen.getByTestId('chrome-attn-launcher')).toHaveTextContent(
      '等你拍板',
    );
    expect(screen.getByTestId('chrome-bot-accent-b1')).toBeInTheDocument();
    expect(
      screen
        .getByTestId('chrome-bot-row-b2')
        .querySelector('[data-slot="chrome-bot-avatar-box"]'),
    ).toHaveAttribute('data-running-ring', 'true');

    const footer = screen.getByTestId('chrome-sidebar-footer');
    const footerToolIds = Array.from(
      footer.querySelectorAll('button[data-testid]'),
    ).map((btn) => btn.getAttribute('data-testid'));
    const dndIdx = footerToolIds.indexOf('chrome-toggle-dnd');
    const themeIdx = footerToolIds.indexOf('chrome-toggle-theme');
    const settingsIdx = footerToolIds.indexOf('chrome-open-settings');
    expect(dndIdx).toBeGreaterThan(-1);
    expect(themeIdx).toBe(dndIdx + 1);
    expect(settingsIdx).toBe(themeIdx + 1);
  });

  it('renders denoised 6px semantic dots (zero numeric sub-session unread bubbles), single-highlight rule, pending-only collapsed pill, and bot row +/⚙ actions', async () => {
    const user = userEvent.setup();
    const onSelectBot = vi.fn();
    const onCreateBotSession = vi.fn();
    const onOpenBotProfile = vi.fn();
    const onSelectSession = vi.fn();
    const onToggleBotCollapsed = vi.fn();

    const botsWithLive: readonly SidebarBot[] = [
      {
        id: 'bot-lead',
        name: '主控',
        avatar: 'preset:lead',
        status: 'needs_you',
        pendingCount: 2,
        unreadCount: 5,
        activeSessions: [
          {
            id: 'sess-open',
            title: '连接器拆分评审',
            status: 'needs_you',
            unread: true,
            unreadCount: 84,
            active: true,
          },
          {
            id: 'sess-run',
            title: '构建流水线',
            status: 'running',
            unread: true,
            unreadCount: 77,
          },
          {
            id: 'sess-del',
            title: '跨端联调任务',
            status: 'idle',
            unread: false,
            delegatedFromBotName: '前端',
          },
        ],
        overflowCount: 2,
        totalLiveSessionCount: 5,
        runningSessionCount: 3,
        totalSessionCount: 14,
      },
      {
        id: 'bot-fe',
        name: '前端',
        avatar: 'preset:frontend',
        status: 'running',
        activeRunCount: 1,
        unreadCount: 2,
        activeSessions: [
          {
            id: 'sess-fe-1',
            title: '侧栏对齐检查',
            status: 'running',
          },
        ],
        overflowCount: 0,
        totalLiveSessionCount: 1,
        runningSessionCount: 1,
        totalSessionCount: 6,
      },
      {
        id: 'bot-docs',
        name: '文档',
        avatar: 'preset:studio',
        status: 'idle',
        unread: true,
        unreadCount: 12,
      },
    ];

    const { container } = render(
      <TooltipProvider delayDuration={0}>
        <AppSidebar
          pinned
          ungroupedBots={botsWithLive}
          activeBotId="bot-lead"
          onSelectBot={onSelectBot}
          onCreateBotSession={onCreateBotSession}
          onOpenBotProfile={onOpenBotProfile}
          onSelectSession={onSelectSession}
          onToggleBotCollapsed={onToggleBotCollapsed}
        />
      </TooltipProvider>,
    );

    // 1. Strict axe-core compliance: ZERO nested <button> inside <button>
    expect(container.querySelectorAll('button button')).toHaveLength(0);

    // 2. Quiet bot with ordinary unread shows ONLY 6px cool blue dot (zero numeric badge)
    expect(
      screen.queryByTestId('chrome-bot-collapse-bot-docs'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('chrome-bot-pending-bot-docs'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('chrome-bot-unread-dot-bot-docs'),
    ).toBeInTheDocument();

    // 3. Single-highlight rule: when expanded with an active child session, only child is highlighted
    const leadShell = screen.getByTestId('chrome-bot-shell-bot-lead');
    const leadRow = screen.getByTestId('chrome-bot-row-bot-lead');
    const activeChild = screen.getByTestId('chrome-bot-session-sess-open');
    expect(leadShell.className).not.toContain('bg-accent text-foreground');
    expect(leadRow).not.toHaveAttribute('aria-current', 'page');
    expect(activeChild).toHaveAttribute('aria-current', 'page');
    expect(activeChild.className).toContain('bg-accent');

    // 4. Sub-sessions render 6px semantic dots (amber for needs_you, blue for unread, none when read) and ZERO raw unread numbers (84/77)
    const tree = screen.getByTestId('chrome-bot-sessions-bot-lead');
    expect(tree.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(0);
    expect(tree.textContent).not.toContain('84');
    expect(tree.textContent).not.toContain('77');
    expect(
      screen.getByTestId('chrome-bot-session-dot-sess-open'),
    ).toHaveAttribute('data-dot-tone', 'amber');
    expect(
      screen.getByTestId('chrome-bot-session-dot-sess-run'),
    ).toHaveAttribute('data-dot-tone', 'blue');
    expect(
      screen.queryByTestId('chrome-bot-session-dot-sess-del'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('chrome-bot-session-origin-sess-del'),
    ).toHaveTextContent('来自 前端');

    // 5. Hover actions + / ⚙ fire callbacks without triggering parent bot row click
    await user.click(screen.getByTestId('chrome-bot-new-session-bot-lead'));
    expect(onCreateBotSession).toHaveBeenCalledWith(botsWithLive[0]);
    expect(onSelectBot).not.toHaveBeenCalled();

    await user.click(screen.getByTestId('chrome-bot-profile-bot-lead'));
    expect(onOpenBotProfile).toHaveBeenCalledWith(botsWithLive[0]);
    expect(onSelectBot).not.toHaveBeenCalled();

    // 6. Overflow row navigates to Bot profile
    const moreBtn = screen.getByTestId('chrome-bot-sessions-more-bot-lead');
    expect(moreBtn).toHaveTextContent('还有 2 条运行中 · 全部 14');
    await user.click(moreBtn);
    expect(onOpenBotProfile).toHaveBeenCalledTimes(2);

    // 7. Collapsing bot-lead shows amber pending-only pill (2, NOT unread 5); collapsing bot-fe (0 pending, 2 unread) shows ONLY 6px blue dot
    const collapseLead = screen.getByTestId('chrome-bot-collapse-bot-lead');
    await user.click(collapseLead);
    expect(onToggleBotCollapsed).toHaveBeenCalledWith('bot-lead');
    expect(
      screen.queryByTestId('chrome-bot-sessions-bot-lead'),
    ).not.toBeInTheDocument();
    expect(leadRow).toHaveAttribute('aria-current', 'page');
    expect(screen.getByTestId('chrome-bot-pending-bot-lead')).toHaveTextContent(
      '2',
    );

    await user.click(screen.getByTestId('chrome-bot-collapse-bot-fe'));
    expect(
      screen.queryByTestId('chrome-bot-pending-bot-fe'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('chrome-bot-unread-dot-bot-fe'),
    ).toBeInTheDocument();
  });

  it('renders permanent + New Tab button with platform shortcut tooltip and on-demand connection anomaly indicator', async () => {
    const user = userEvent.setup();
    const onNewTab = vi.fn();

    const { rerender } = render(
      <TooltipProvider delayDuration={0}>
        <TopBar
          sidebarVisualState="pinned"
          canGoBack={false}
          canGoForward={false}
          zoomLevel="session"
          activeBot={{
            id: 'bot-1',
            name: '主控',
            avatar: 'preset:lead',
            sessionCount: 5,
          }}
          activeSession={{ id: 's-1', title: '主对话' }}
          connectionStatus="online"
          onNewTab={onNewTab}
          isMac
        />
      </TooltipProvider>,
    );

    expect(
      screen.queryByTestId('chrome-connection-alert'),
    ).not.toBeInTheDocument();
    const plusBtn = screen.getByTestId('chrome-new-session');
    expect(plusBtn).toHaveAttribute('data-action', 'new-tab');
    expect(plusBtn).toHaveAttribute('aria-keyshortcuts', 'Meta+T');
    expect(plusBtn).toHaveTextContent('分屏');

    await user.hover(plusBtn);
    expect(
      await screen.findByRole('tooltip', { name: /新建标签页.*⌘T/ }),
    ).toBeInTheDocument();
    await user.unhover(plusBtn);

    await user.click(plusBtn);
    expect(onNewTab).toHaveBeenCalledTimes(1);

    // Reconnecting shows compact <=20px pill; offline shows destructive pill
    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
          sidebarVisualState="pinned"
          canGoBack={false}
          canGoForward={false}
          zoomLevel="session"
          connectionStatus="reconnecting"
          onNewTab={onNewTab}
          isMac={false}
        />
      </TooltipProvider>,
    );
    const reconnectingAlert = screen.getByTestId('chrome-connection-alert');
    expect(reconnectingAlert).toHaveTextContent('重连中');
    expect(reconnectingAlert.className).toContain('h-[20px]');
    expect(screen.getByTestId('chrome-new-session')).toHaveAttribute(
      'aria-keyshortcuts',
      'Control+T',
    );

    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
          sidebarVisualState="pinned"
          canGoBack={false}
          canGoForward={false}
          zoomLevel="session"
          connectionStatus="offline"
          onNewTab={onNewTab}
          isMac={false}
        />
      </TooltipProvider>,
    );
    expect(screen.getByTestId('chrome-connection-alert')).toHaveTextContent(
      '离线',
    );

    // R1 P1-4: governance and bot-sessions pages hide both bare + and split button; / shows + 新建任务
    const onNewTask = vi.fn();
    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
          sidebarVisualState="pinned"
          canGoBack={false}
          canGoForward={false}
          zoomLevel="all-bots"
          onNewTask={onNewTask}
          onNewTab={onNewTab}
          isMac
        />
      </TooltipProvider>,
    );
    expect(screen.getByTestId('chrome-new-task')).toHaveTextContent('新建任务');
    expect(screen.queryByTestId('chrome-new-session')).toBeNull();

    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
          sidebarVisualState="pinned"
          canGoBack={false}
          canGoForward={false}
          zoomLevel="global-page"
          globalPage={{
            id: 'automations',
            title: { zh: '自动化', en: 'Automations' },
          }}
          onNewTab={onNewTab}
          isMac
        />
      </TooltipProvider>,
    );
    expect(screen.queryByTestId('chrome-new-session')).toBeNull();
    expect(screen.queryByTestId('chrome-new-task')).toBeNull();

    rerender(
      <TooltipProvider delayDuration={0}>
        <TopBar
          sidebarVisualState="pinned"
          canGoBack={false}
          canGoForward={false}
          zoomLevel="bot-sessions"
          activeBot={{ id: 'bot-1', name: '主控', sessionCount: 2 }}
          onNewTab={onNewTab}
          isMac
        />
      </TooltipProvider>,
    );
    expect(screen.queryByTestId('chrome-new-session')).toBeNull();
    expect(screen.queryByTestId('chrome-new-task')).toBeNull();
  });
});
