import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { DelegatedSessionPeekPane } from './DelegatedSessionPeekPane';
import type { LiveDelegationItem } from './live-delegation-types';
import { LiveDelegationPill } from './LiveDelegationPill';

import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';

const CJK_RE = /[\u4e00-\u9fff]/;

function buildTestDelegations(lang: 'zh' | 'en' = 'zh'): LiveDelegationItem[] {
  const isEn = lang === 'en';
  return [
    {
      id: 'dlg-frontend',
      sessionId: 'sess-fe',
      botId: 'bot-frontend',
      botName: isEn ? '@Frontend' : '@前端',
      botAvatar: 'preset:frontend',
      title: isEn
        ? '10-SessionWorkspace unit tests'
        : '10-SessionWorkspace 补齐单测',
      status: 'running',
      currentActivity: isEn
        ? 'Running pnpm build-storybook'
        : '运行 pnpm build-storybook',
      elapsedSeconds: 102,
      branch: 'feat/redesign-10',
      subWorkerCount: 1,
      originBotName: isEn ? '@Lead' : '@主控',
      brief: isEn
        ? 'Complete unit tests and Storybook verification'
        : '补齐交互单测并验证双主题 Storybook',
      steps: [
        {
          id: 's1',
          label: isEn
            ? 'Run vitest · 18/18 passed'
            : '运行 vitest · 18/18 通过',
          fileName: 'SessionWorkspace.test.tsx',
          durationLabel: '14.2s',
        },
      ],
      narration: isEn
        ? 'Unit tests passed, running Storybook build.'
        : '单测已通过，正在执行 Storybook 构建。',
      liveCommand: 'pnpm --filter @ello/app build-storybook',
      liveOutputLines: [
        { id: 'l1', tone: 'success', text: '✓ 1428 modules transformed.' },
      ],
      diffStats: {
        additions: 148,
        deletions: 12,
        filesChangedCount: 3,
      },
      steerMessages: [],
    },
    {
      id: 'dlg-backend',
      sessionId: 'sess-be',
      botId: 'bot-backend',
      botName: isEn ? 'Backend' : '后端',
      botAvatar: 'preset:backend',
      title: isEn
        ? 'Add live activity field to OpenAPI'
        : 'OpenAPI 补充活态摘要字段',
      status: 'needs_you',
      currentActivity: isEn
        ? 'Waiting: include in global SSE patch?'
        : '等待确认：是否默认随 SSE 推送',
      elapsedSeconds: 130,
      branch: 'feat/live-run-activity',
      originBotName: isEn ? 'Lead' : '主控',
      pendingDecision: {
        askId: 'ask-sse',
        question: isEn
          ? 'Include current_activity on global SSE?'
          : '是否默认随全局 SSE 下发？',
        options: [
          {
            id: 'opt-yes',
            shortcutKey: '1',
            label: isEn ? 'Include by default' : '默认带入',
            recommended: true,
          },
          {
            id: 'opt-no',
            shortcutKey: '2',
            label: isEn ? 'Per-session only' : '仅单会话下发',
          },
        ],
      },
      steerMessages: [],
    },
    {
      id: 'dlg-reviewer',
      sessionId: 'sess-rev',
      botId: 'bot-reviewer',
      botName: isEn ? 'Reviewer' : '审查',
      botAvatar: 'preset:backend-reviewer',
      title: isEn ? 'Review PR #409' : '独立复审 PR #409',
      status: 'completed',
      currentActivity: isEn ? '18 checks passed' : '已通过 18 项检查',
      elapsedSeconds: 185,
      branch: 'pr-409',
      originBotName: isEn ? 'Lead' : '主控',
      steerMessages: [],
    },
  ];
}

function InteractiveSplitHarness({
  initialItems,
  onSendSteerSpy,
  onOpenFullSpy,
  onStopSpy,
  onResolveSpy,
}: {
  initialItems: readonly LiveDelegationItem[];
  onSendSteerSpy?: (item: LiveDelegationItem, text: string) => void;
  onOpenFullSpy?: (item: LiveDelegationItem) => void;
  onStopSpy?: (item: LiveDelegationItem) => void;
  onResolveSpy?: (item: LiveDelegationItem, optionId: string) => void;
}) {
  const [items, setItems] = useState<LiveDelegationItem[]>(() => [
    ...initialItems,
  ]);
  const [peekingId, setPeekingId] = useState<string | null>(null);

  const activePeek = items.find((item) => item.id === peekingId) ?? null;

  return (
    <div>
      <LiveDelegationPill
        delegations={items}
        activePeekId={peekingId}
        onPeekDelegation={(item) => {
          setPeekingId(item.id);
        }}
        onOpenFullSession={onOpenFullSpy}
        onReviewDecision={(item) => {
          setPeekingId(item.id);
        }}
      />
      {activePeek && (
        <DelegatedSessionPeekPane
          delegation={activePeek}
          peers={items}
          onSelectPeer={(peer) => {
            setPeekingId(peer.id);
          }}
          onOpenFullSession={onOpenFullSpy}
          onClose={() => {
            setPeekingId(null);
          }}
          onSendSteer={(item, text) => {
            onSendSteerSpy?.(item, text);
            setItems((prev) =>
              prev.map((entry) =>
                entry.id === item.id
                  ? {
                      ...entry,
                      steerMessages: [
                        ...(entry.steerMessages ?? []),
                        { id: `msg-${Date.now()}`, text },
                      ],
                    }
                  : entry,
              ),
            );
          }}
          onStopDelegation={onStopSpy}
          onResolveDecision={(item, option) => {
            onResolveSpy?.(item, option.id);
          }}
        />
      )}
    </div>
  );
}

describe('LiveDelegation components (jsdom)', () => {
  beforeEach(() => {
    resetOverlaysState();
    getPrefsActions().setLocale('zh-CN');
  });

  afterEach(() => {
    cleanup();
    resetOverlaysState();
    getPrefsActions().setLocale('zh-CN');
  });

  it('hides pill completely with zero layout footprint and zero occlusion when empty', () => {
    const { container } = render(<LiveDelegationPill delegations={[]} />);
    expect(container.firstChild).toBeNull();
    expect(screen.queryByTestId('live-delegation-pill')).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('toggles popover and balances useNativeBrowserOcclusion across open, close, and unmount', async () => {
    const user = userEvent.setup();
    const items = buildTestDelegations('zh');

    const { unmount } = render(<LiveDelegationPill delegations={items} />);
    const pill = screen.getByTestId('live-delegation-pill');

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();

    // Open -> occlusion +1
    await user.click(pill);
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // Strip leading @ on bot names
    expect(screen.getByTestId('live-delegation-popover')).not.toHaveTextContent(
      '@前端',
    );
    expect(screen.getByTestId('live-delegation-popover')).toHaveTextContent(
      '前端',
    );

    // Close -> occlusion back to 0
    await user.click(pill);
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Re-open and unmount directly -> cleanup restores occlusion to 0
    await user.click(pill);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('supports ArrowDown/ArrowUp highlight, Enter to peek, Escape to close + focus restore, and IME/repeat guards', async () => {
    const user = userEvent.setup();
    const onPeek = vi.fn<(item: LiveDelegationItem) => void>();
    const items = buildTestDelegations('zh');

    render(
      <LiveDelegationPill delegations={items} onPeekDelegation={onPeek} />,
    );
    const pill = screen.getByTestId('live-delegation-pill');

    await user.click(pill);
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();

    // Sorted order: dlg-backend (needs_you, idx 0) -> dlg-frontend (running, idx 1) -> dlg-reviewer (completed, idx 2)
    expect(
      screen.getByTestId('live-delegation-row-dlg-backend'),
    ).toHaveAttribute('data-highlighted', 'true');

    // IME composition and key repeat must be ignored
    fireEvent.keyDown(window, { key: 'ArrowDown', isComposing: true });
    fireEvent.keyDown(window, { key: 'ArrowDown', keyCode: 229 });
    fireEvent.keyDown(window, { key: 'ArrowDown', repeat: true });
    expect(
      screen.getByTestId('live-delegation-row-dlg-backend'),
    ).toHaveAttribute('data-highlighted', 'true');

    // Real ArrowDown advances highlight to dlg-frontend, ArrowUp moves back to dlg-backend
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    expect(
      screen.getByTestId('live-delegation-row-dlg-frontend'),
    ).toHaveAttribute('data-highlighted', 'true');

    fireEvent.keyDown(window, { key: 'ArrowUp' });
    expect(
      screen.getByTestId('live-delegation-row-dlg-backend'),
    ).toHaveAttribute('data-highlighted', 'true');

    fireEvent.keyDown(window, { key: 'ArrowDown' });
    expect(
      screen.getByTestId('live-delegation-row-dlg-frontend'),
    ).toHaveAttribute('data-highlighted', 'true');

    // Escape with IME or repeat must NOT close popover
    fireEvent.keyDown(window, { key: 'Escape', isComposing: true });
    fireEvent.keyDown(window, { key: 'Escape', keyCode: 229 });
    fireEvent.keyDown(window, { key: 'Escape', repeat: true });
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();

    // Move focus away then press Escape -> closes popover and restores focus precisely to pill trigger
    const rowTrigger = screen.getByTestId(
      'live-delegation-row-trigger-dlg-frontend',
    );
    act(() => {
      rowTrigger.focus();
    });
    expect(document.activeElement).toBe(rowTrigger);

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
    expect(document.activeElement).toBe(pill);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Re-open, navigate ArrowDown -> Enter opens split peek for highlighted row
    await user.click(pill);
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    fireEvent.keyDown(window, { key: 'Enter', isComposing: true });
    expect(onPeek).not.toHaveBeenCalled();

    fireEvent.keyDown(window, { key: 'Enter' });
    expect(onPeek).toHaveBeenCalledTimes(1);
    expect(onPeek.mock.calls[0]?.[0]?.id).toBe('dlg-frontend');
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
  });

  it('closes popover on outside pointerdown', async () => {
    const user = userEvent.setup();
    render(
      <div>
        <div data-testid="outside-area">outside</div>
        <LiveDelegationPill delegations={buildTestDelegations('zh')} />
      </div>,
    );

    await user.click(screen.getByTestId('live-delegation-pill'));
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();

    fireEvent.pointerDown(screen.getByTestId('outside-area'));
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
  });

  it('opens split peek pane from popover and sends steer messages, stops run, jumps full session, and resolves decision', async () => {
    const user = userEvent.setup();
    const onSendSteerSpy = vi.fn();
    const onOpenFullSpy = vi.fn();
    const onStopSpy = vi.fn();
    const onResolveSpy = vi.fn();

    render(
      <InteractiveSplitHarness
        initialItems={buildTestDelegations('zh')}
        onSendSteerSpy={onSendSteerSpy}
        onOpenFullSpy={onOpenFullSpy}
        onStopSpy={onStopSpy}
        onResolveSpy={onResolveSpy}
      />,
    );

    // Open popover and click Frontend row to open right split peek pane
    await user.click(screen.getByTestId('live-delegation-pill'));
    await user.click(
      screen.getByTestId('live-delegation-row-trigger-dlg-frontend'),
    );

    const peekPane = screen.getByTestId('delegated-session-peek-pane');
    expect(peekPane).toHaveAttribute('data-delegation-id', 'dlg-frontend');
    // Strips leading @ from both teammate and origin bot names
    expect(screen.getByTestId('peek-pane-bot-name')).toHaveTextContent('前端');
    expect(peekPane).not.toHaveTextContent('@前端');
    expect(peekPane).not.toHaveTextContent('@主控');

    // Type steer message in right-pane independent input; IME Enter is ignored, normal Enter submits
    const input = screen.getByTestId('peek-pane-steer-input');
    await user.type(input, '顺便验证 720px 窄屏折行');
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true });
    expect(onSendSteerSpy).not.toHaveBeenCalled();

    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onSendSteerSpy).toHaveBeenCalledTimes(1);
    expect(onSendSteerSpy.mock.calls[0]?.[1]).toBe('顺便验证 720px 窄屏折行');
    expect(screen.getByTestId('peek-pane-steer-messages')).toHaveTextContent(
      '顺便验证 720px 窄屏折行',
    );

    // Stop button & Full session jump button
    await user.click(screen.getByTestId('peek-pane-stop-btn'));
    expect(onStopSpy).toHaveBeenCalledTimes(1);

    await user.click(screen.getByTestId('peek-pane-full-session-btn'));
    expect(onOpenFullSpy).toHaveBeenCalledTimes(1);

    // Switch to Backend peer and click decision option inline
    await user.click(screen.getByTestId('peek-pane-switch-dlg-backend'));
    expect(screen.getByTestId('peek-pane-decision-card')).toBeInTheDocument();
    await user.click(screen.getByTestId('peek-pane-decision-option-opt-yes'));
    expect(onResolveSpy).toHaveBeenCalledTimes(1);
    expect(onResolveSpy.mock.calls[0]?.[1]).toBe('opt-yes');

    // Close split peek returns cleanly to single column
    await user.click(screen.getByTestId('peek-pane-close-btn'));
    expect(screen.queryByTestId('delegated-session-peek-pane')).toBeNull();
  });

  it('renders quiet all-completed pill state cleanly', () => {
    const completedOnly: LiveDelegationItem[] = [
      {
        id: 'c1',
        sessionId: 's1',
        botId: 'b1',
        botName: '前端',
        title: '完成单测',
        status: 'completed',
        currentActivity: '18 项通过',
        elapsedSeconds: 95,
      },
      {
        id: 'c2',
        sessionId: 's2',
        botId: 'b2',
        botName: '审查',
        title: '完成审查',
        status: 'completed',
        currentActivity: '已通过',
        elapsedSeconds: 60,
      },
    ];

    render(<LiveDelegationPill delegations={completedOnly} />);
    const pill = screen.getByTestId('live-delegation-pill');
    expect(pill).toHaveAttribute('data-mode', 'completed');
    expect(pill).toHaveTextContent('2 项委派已完成');
    expect(screen.queryByTestId('live-delegation-avatar-stack')).toBeNull();
  });

  it('renders zero Chinese characters across pill, popover, and peek pane under en locale', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('en');
    const items = buildTestDelegations('en');
    const firstItem = items[0];
    expect(firstItem).toBeDefined();
    if (!firstItem) return;

    const { container } = render(
      <div>
        <LiveDelegationPill delegations={items} defaultOpen />
        <DelegatedSessionPeekPane
          delegation={firstItem}
          peers={items}
          onSelectPeer={vi.fn()}
          onOpenFullSession={vi.fn()}
          onClose={vi.fn()}
          onSendSteer={vi.fn()}
          onStopDelegation={vi.fn()}
        />
      </div>,
    );

    // Toggle brief open so even hidden/expanded copy is inspected
    await user.click(screen.getByTestId('peek-pane-brief-toggle'));

    const textContent = container.textContent;
    expect(textContent.length).toBeGreaterThan(0);
    expect(CJK_RE.test(textContent)).toBe(false);

    // Verify aria-labels & placeholders also have zero Chinese characters
    const labeledNodes = container.querySelectorAll(
      '[aria-label], [placeholder], [title]',
    );
    for (const node of labeledNodes) {
      for (const attr of ['aria-label', 'placeholder', 'title']) {
        const value = node.getAttribute(attr);
        if (value) {
          expect(
            CJK_RE.test(value),
            `Unexpected Chinese in ${attr}: ${value}`,
          ).toBe(false);
        }
      }
    }
  });
});
