import { act, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { LiveDelegationItem } from './live-delegation-types';
import { LiveDelegationPill } from './LiveDelegationPill';

import { ChromeLocaleContext } from '@/components/layouts/chrome';
import { TooltipProvider } from '@/components/ui/tooltip';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';

function renderWithTooltip(ui: ReactNode) {
  return render(<TooltipProvider>{ui}</TooltipProvider>);
}

function buildMixedDelegations(
  locale: 'zh' | 'en' = 'zh',
): LiveDelegationItem[] {
  const pick = (pair: { zh: string; en: string }) =>
    locale === 'en' ? pair.en : pair.zh;
  return [
    {
      id: 'dlg-be',
      sessionId: 'sess-be',
      botId: 'bot-be',
      botName: pick({ zh: '@后端', en: '@Backend' }),
      botAvatar: 'preset:backend',
      title: pick({ zh: 'OpenAPI 补充终态字段', en: 'Add settled timestamp' }),
      status: 'needs_you',
      currentActivity: pick({
        zh: '等待确认：是否保留兼容字段',
        en: 'Waiting: keep elapsed field?',
      }),
      elapsedSeconds: 130,
      startedAt: '2026-12-25T08:00:00.000Z',
      branch: 'feat/delegation-ts',
    },
    {
      id: 'dlg-fe',
      sessionId: 'sess-fe',
      botId: 'bot-fe',
      botName: pick({ zh: '前端', en: 'Frontend' }),
      botAvatar: 'preset:frontend',
      title: pick({
        zh: '接入一级分屏标签',
        en: 'Wire flat session split tabs',
      }),
      status: 'running',
      currentActivity: pick({
        zh: '运行 pnpm vitest run',
        en: 'Running pnpm vitest run',
      }),
      elapsedSeconds: 102,
      startedAt: '2026-12-25T08:01:00.000Z',
      branch: 'feat/delegation-list',
      subWorkerCount: 1,
    },
    {
      id: 'dlg-ops',
      sessionId: 'sess-ops',
      botId: 'bot-ops',
      botName: pick({ zh: '运维', en: 'Ops' }),
      botAvatar: 'preset:ops',
      title: pick({ zh: '核验构建节点缓存', en: 'Verify build cache' }),
      status: 'failed',
      currentActivity: pick({
        zh: '失败：SSH 握手超时',
        en: 'Failed: SSH handshake timeout',
      }),
      elapsedSeconds: 74,
      startedAt: '2026-12-25T08:02:00.000Z',
      branch: 'chore/ci-cache',
    },
    {
      id: 'dlg-design',
      sessionId: 'sess-design',
      botId: 'bot-design',
      botName: pick({ zh: '设计', en: 'Designer' }),
      botAvatar: 'preset:designer',
      title: pick({ zh: '交付浮层交互规格', en: 'Deliver popover spec' }),
      status: 'completed',
      currentActivity: pick({
        zh: '4 张双主题稿已复核',
        en: '4 dual-theme shots verified',
      }),
      elapsedSeconds: 185,
      startedAt: '2026-12-25T08:05:00.000Z',
      branch: 'docs/delegation-spec',
    },
    {
      id: 'dlg-review',
      sessionId: 'sess-review',
      botId: 'bot-review',
      botName: pick({ zh: '审查', en: 'Reviewer' }),
      botAvatar: 'preset:backend-reviewer',
      title: pick({ zh: '独立复审 PR #409', en: 'Independent review PR #409' }),
      status: 'completed',
      currentActivity: pick({
        zh: '18 项门禁全部通过',
        en: '18 checks passed',
      }),
      elapsedSeconds: 148,
      startedAt: '2026-12-25T08:03:00.000Z',
    },
  ];
}

function buildCompletedBatch(count: number): LiveDelegationItem[] {
  return Array.from({ length: count }, (_, idx) => ({
    id: `dlg-done-${idx + 1}`,
    sessionId: `sess-done-${idx + 1}`,
    botId: `bot-done-${idx + 1}`,
    botName: `Bot ${idx + 1}`,
    title: `Completed task ${idx + 1}`,
    status: 'completed' as const,
    currentActivity: 'Completed cleanly',
    elapsedSeconds: 30 + idx * 10,
    startedAt: new Date(
      Date.parse('2026-12-25T08:00:00.000Z') + idx * 60_000,
    ).toISOString(),
  }));
}

describe('LiveDelegationPill & LiveDelegationPopover (jsdom)', () => {
  afterEach(() => {
    resetOverlaysState();
    vi.restoreAllMocks();
  });

  it('returns zero DOM and zero occlusion when visible delegations are empty', () => {
    const { container } = renderWithTooltip(
      <LiveDelegationPill delegations={[]} />,
    );
    expect(container.firstChild).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('renders active pill with unsettled-only avatars/counts and balances nativeBrowserOcclusion across open/close/unmount', async () => {
    const user = userEvent.setup();
    const items = buildMixedDelegations('zh');
    const { unmount } = renderWithTooltip(
      <LiveDelegationPill delegations={items} />,
    );

    const pill = screen.getByTestId('live-delegation-pill');
    expect(pill).toHaveAttribute('data-mode', 'active');
    expect(pill).toHaveAttribute('aria-expanded', 'false');
    expect(pill).toHaveTextContent('1 运行中');
    expect(pill).toHaveTextContent('1 待确认');
    expect(pill).toHaveTextContent('1 失败');
    // Completed count MUST NOT pollute the active pill label
    expect(pill).not.toHaveTextContent('已完成');

    // Stacked avatars strictly from needs_you > running > failed (3 teammates, zero completed)
    const stack = screen.getByTestId('live-delegation-avatar-stack');
    expect(stack.querySelectorAll('img')).toHaveLength(3);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(pill);
    expect(screen.getByTestId('live-delegation-popover')).toBeVisible();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // Popover renders Active/Attention section on top, divider in middle, Completed below
    const activeList = screen.getByTestId('live-delegation-active-list');
    const completedList = screen.getByTestId('live-delegation-completed-list');
    expect(
      screen.getByTestId('live-delegation-completed-divider'),
    ).toHaveTextContent('已完成 · 2');
    expect(within(activeList).getAllByRole('listitem')).toHaveLength(3);
    expect(within(completedList).getAllByRole('listitem')).toHaveLength(2);
    // Pure bot name stripped of '@'
    expect(activeList).toHaveTextContent('后端');
    expect(activeList).not.toHaveTextContent('@后端');

    // Unmounting while open balances occlusion back to 0
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('enforces per-row dismissibility: never renders × on running/needs_you, renders × on failed/completed, and shows Open badge', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onDismiss = vi.fn();
    const onClear = vi.fn();
    const onOpenFull = vi.fn();
    const items = buildMixedDelegations('zh');

    renderWithTooltip(
      <LiveDelegationPill
        delegations={items}
        defaultOpen
        openSessionIds={new Set(['sess-fe', 'sess-design'])}
        onSelectDelegation={onSelect}
        onDismissDelegation={onDismiss}
        onClearCompleted={onClear}
        onOpenFullSession={onOpenFull}
      />,
    );

    // needs_you and running NEVER have a dismiss button
    expect(
      screen.queryByTestId('live-delegation-dismiss-dlg-be'),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('live-delegation-dismiss-dlg-fe'),
    ).not.toBeInTheDocument();
    // failed and completed DO have dismiss buttons
    expect(
      screen.getByTestId('live-delegation-dismiss-dlg-ops'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('live-delegation-dismiss-dlg-design'),
    ).toBeInTheDocument();

    // Open badge shown on tabs already open in workbench
    expect(
      screen.getByTestId('live-delegation-open-badge-dlg-fe'),
    ).toHaveTextContent('已打开');
    expect(
      screen.getByTestId('live-delegation-open-badge-dlg-design'),
    ).toHaveTextContent('已打开');
    expect(
      screen.queryByTestId('live-delegation-open-badge-dlg-be'),
    ).not.toBeInTheDocument();

    // Clicking × on completed row invokes onDismissDelegation without closing popover or invoking onSelect
    await user.click(screen.getByTestId('live-delegation-dismiss-dlg-design'));
    expect(onDismiss).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'dlg-design' }),
    );
    expect(onSelect).not.toHaveBeenCalled();

    // Clicking Clear completed invokes onClearCompleted
    await user.click(screen.getByTestId('live-delegation-clear-completed'));
    expect(onClear).toHaveBeenCalledTimes(1);

    // Clicking row trigger opens first-class session tab and closes popover
    await user.click(screen.getByTestId('live-delegation-row-trigger-dlg-fe'));
    expect(onSelect).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'dlg-fe', sessionId: 'sess-fe' }),
    );
    expect(
      screen.queryByTestId('live-delegation-popover'),
    ).not.toBeInTheDocument();
  });

  it('renders quiet split all-done pill (h-7, no avatars, sibling quick ×) and deduplicates popover header when only completed items remain', async () => {
    const user = userEvent.setup();
    const onClear = vi.fn();
    const completed = buildCompletedBatch(3);

    renderWithTooltip(
      <LiveDelegationPill delegations={completed} onClearCompleted={onClear} />,
    );

    const quietWrap = screen.getByTestId('live-delegation-pill-quiet-wrap');
    expect(quietWrap.className).toContain('h-7');
    expect(quietWrap.className).toContain('shadow-none');
    expect(
      screen.queryByTestId('live-delegation-avatar-stack'),
    ).not.toBeInTheDocument();

    const trigger = screen.getByTestId('live-delegation-pill');
    expect(trigger).toHaveAttribute('data-mode', 'completed');
    const quickDismiss = screen.getByTestId('live-delegation-quiet-dismiss');
    // Sibling buttons, never nested
    expect(trigger.contains(quickDismiss)).toBe(false);
    expect(quickDismiss.contains(trigger)).toBe(false);

    // Opening popover omits secondary divider and places Clear completed in header right
    await user.click(trigger);
    expect(
      screen.queryByTestId('live-delegation-completed-divider'),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('live-delegation-clear-completed')).toBeVisible();

    // Clicking quick × on quiet pill triggers immediate clear without confirmation dialog
    await user.click(quickDismiss);
    expect(onClear).toHaveBeenCalledTimes(1);
    expect(
      screen.queryByTestId('live-delegation-popover'),
    ).not.toBeInTheDocument();
  });

  it('collapses > 5 completed items behind show-earlier button and expands all on click', async () => {
    const user = userEvent.setup();
    const completedSeven = buildCompletedBatch(7);

    renderWithTooltip(
      <LiveDelegationPill delegations={completedSeven} defaultOpen />,
    );

    const list = screen.getByTestId('live-delegation-completed-list');
    expect(within(list).getAllByRole('listitem')).toHaveLength(5);

    const expandBtn = screen.getByTestId('live-delegation-show-earlier');
    expect(expandBtn).toHaveTextContent('显示更早的 2 项已完成');

    await user.click(expandBtn);
    expect(within(list).getAllByRole('listitem')).toHaveLength(7);
    expect(
      screen.queryByTestId('live-delegation-show-earlier'),
    ).not.toBeInTheDocument();
  });

  it('supports ArrowDown/ArrowUp, Enter, Backspace/Delete dismiss, Escape focus restore, and IME/overlay guards', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onDismiss = vi.fn();
    const items = buildMixedDelegations('zh');

    renderWithTooltip(
      <div>
        <textarea id="composer" aria-label="composer" />
        <LiveDelegationPill
          delegations={items}
          onSelectDelegation={onSelect}
          onDismissDelegation={onDismiss}
        />
      </div>,
    );

    // Alt+Shift+D opens popover
    await user.keyboard('{Alt>}{Shift>}d{/Shift}{/Alt}');
    expect(screen.getByTestId('live-delegation-popover')).toBeVisible();
    const trigger = screen.getByTestId('live-delegation-pill');
    trigger.focus();

    // Initially highlighted index 0 = needs_you (dlg-be): Backspace must NOT dismiss needs_you
    fireEvent.keyDown(window, { key: 'Backspace' });
    expect(onDismiss).not.toHaveBeenCalled();

    // ArrowDown twice -> index 2 = failed (dlg-ops): Backspace DOES dismiss failed
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    expect(screen.getByTestId('live-delegation-row-dlg-ops')).toHaveAttribute(
      'data-highlighted',
      'true',
    );
    fireEvent.keyDown(window, { key: 'Backspace' });
    expect(onDismiss).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'dlg-ops' }),
    );

    // IME composing Enter is ignored
    fireEvent.keyDown(window, { key: 'Enter', isComposing: true });
    fireEvent.keyDown(window, { key: 'Enter', keyCode: 229 });
    expect(onSelect).not.toHaveBeenCalled();

    // Escape closes and returns focus to trigger
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(
      screen.queryByTestId('live-delegation-popover'),
    ).not.toBeInTheDocument();
    expect(document.activeElement).toBe(trigger);

    // Reopen and press Enter while focused on trigger -> selects highlighted item
    await user.click(trigger);
    trigger.focus();
    fireEvent.keyDown(window, { key: 'Enter' });
    expect(onSelect).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'dlg-be' }),
    );
  });

  it('closes popover and returns focus to #composer when dismissing the last visible item', async () => {
    const user = userEvent.setup();
    const rafSpy = vi
      .spyOn(window, 'requestAnimationFrame')
      .mockImplementation((cb) => {
        cb(0);
        return 1;
      });
    const onDismiss = vi.fn();
    const singleDone = buildCompletedBatch(1);

    renderWithTooltip(
      <div>
        <textarea id="composer" aria-label="composer" />
        <LiveDelegationPill
          delegations={singleDone}
          defaultOpen
          onDismissDelegation={onDismiss}
        />
      </div>,
    );

    await user.click(screen.getByTestId('live-delegation-dismiss-dlg-done-1'));
    expect(onDismiss).toHaveBeenCalledTimes(1);
    expect(
      screen.queryByTestId('live-delegation-popover'),
    ).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.getElementById('composer'));
    rafSpy.mockRestore();
  });

  it('renders zero Chinese characters across pill and popover under en locale', () => {
    const items = buildMixedDelegations('en');
    const { container } = renderWithTooltip(
      <ChromeLocaleContext.Provider value="en">
        <LiveDelegationPill
          delegations={items}
          defaultOpen
          openSessionIds={new Set(['sess-fe'])}
          onDismissDelegation={() => undefined}
          onClearCompleted={() => undefined}
          onOpenFullSession={() => undefined}
        />
      </ChromeLocaleContext.Provider>,
    );

    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    expect(screen.getByTestId('live-delegation-popover')).toHaveTextContent(
      'Session delegations',
    );
    expect(
      screen.getByTestId('live-delegation-completed-divider'),
    ).toHaveTextContent('Completed · 2');
    expect(
      screen.getByTestId('live-delegation-clear-completed'),
    ).toHaveTextContent('Clear completed');
    expect(
      screen.getByTestId('live-delegation-open-badge-dlg-fe'),
    ).toHaveTextContent('Open');
  });

  it('does not hijack Enter when focus is on sibling leadingSlot and closes on outside pointerdown', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onLeading = vi.fn();

    renderWithTooltip(
      <div>
        <button type="button" data-testid="outside-btn">
          Outside
        </button>
        <LiveDelegationPill
          delegations={buildMixedDelegations('zh')}
          defaultOpen
          onSelectDelegation={onSelect}
          leadingSlot={
            <button
              type="button"
              data-testid="sibling-pill"
              onClick={onLeading}
            >
              Pending 1
            </button>
          }
        />
      </div>,
    );

    const sibling = screen.getByTestId('sibling-pill');
    sibling.focus();
    fireEvent.keyDown(sibling, { key: 'Enter' });
    expect(onSelect).not.toHaveBeenCalled();

    await user.click(screen.getByTestId('outside-btn'));
    expect(
      screen.queryByTestId('live-delegation-popover'),
    ).not.toBeInTheDocument();
  });

  it('scrolls >5 delegation list only on keyboard Arrow navigation, never on initial open or mouse hover', () => {
    const scrollIntoViewMock = vi.fn();
    const originalScrollIntoView = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = scrollIntoViewMock;

    try {
      const items = [...buildMixedDelegations('zh'), ...buildCompletedBatch(4)];
      renderWithTooltip(
        <LiveDelegationPill
          delegations={items}
          defaultOpen
          initialHighlightedId="dlg-fe"
        />,
      );

      expect(scrollIntoViewMock).not.toHaveBeenCalled();

      fireEvent.mouseEnter(screen.getByTestId('live-delegation-row-dlg-ops'));
      expect(scrollIntoViewMock).not.toHaveBeenCalled();

      act(() => {
        fireEvent.keyDown(window, { key: 'ArrowDown' });
      });
      expect(scrollIntoViewMock).toHaveBeenCalledTimes(1);
    } finally {
      HTMLElement.prototype.scrollIntoView = originalScrollIntoView;
    }
  });
});
