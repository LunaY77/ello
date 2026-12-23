import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { DelegatedSessionPeekPane } from './DelegatedSessionPeekPane';
import type { LiveDelegationItem } from './live-delegation-types';
import { LiveDelegationPeekPane } from './LiveDelegationPeekPane';
import { LiveDelegationPill } from './LiveDelegationPill';

import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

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
      branch: 'feat/session-workspace',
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

    // Terminal output scroll region exposes keyboard focusability & localized region label
    const termOutput = screen.getByTestId('peek-pane-live-terminal-output');
    expect(termOutput).toHaveAttribute('tabindex', '0');
    expect(termOutput).toHaveAttribute('role', 'region');
    expect(termOutput.getAttribute('aria-label')).toContain('Frontend');
  });

  it('guards window keydown against foreground dialogs, external overlays, inert subtrees, defaultPrevented, and modifier keys', async () => {
    const user = userEvent.setup();
    const onPeek = vi.fn<(item: LiveDelegationItem) => void>();
    const items = buildTestDelegations('zh');

    const { rerender } = render(
      <div>
        <div data-testid="wrapper">
          <LiveDelegationPill delegations={items} onPeekDelegation={onPeek} />
        </div>
      </div>,
    );

    // 1. macOS Option+Shift+D (code: 'KeyD', key: 'Î') toggles open and closed
    fireEvent.keyDown(window, {
      altKey: true,
      shiftKey: true,
      code: 'KeyD',
      key: 'Î',
    });
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();

    // 2. Global OverlaysStore dialog open blocks Escape from closing popover or stealing focus
    const modalBtn = document.createElement('button');
    document.body.appendChild(modalBtn);
    act(() => {
      modalBtn.focus();
      getOverlaysActions().openDialog('palette');
    });
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();
    expect(document.activeElement).toBe(modalBtn);

    act(() => {
      getOverlaysActions().closeOverlays();
    });
    modalBtn.remove();

    // 3. External visible [role="dialog"] blocks Escape & Alt+Shift+D, whereas a tooltip wrapper does not
    const externalDialog = document.createElement('div');
    externalDialog.setAttribute('role', 'dialog');
    const dialogCloseBtn = document.createElement('button');
    externalDialog.appendChild(dialogCloseBtn);
    document.body.appendChild(externalDialog);
    act(() => {
      dialogCloseBtn.focus();
    });

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();
    expect(document.activeElement).toBe(dialogCloseBtn);
    externalDialog.remove();

    // Radix tooltip popper should NOT falsely block Alt+Shift+D
    const tooltipPopper = document.createElement('div');
    tooltipPopper.setAttribute('data-radix-popper-content-wrapper', '');
    const tooltipSlot = document.createElement('div');
    tooltipSlot.setAttribute('data-slot', 'tooltip-content');
    tooltipPopper.appendChild(tooltipSlot);
    document.body.appendChild(tooltipPopper);

    // 4. Modifier keys on Escape / ArrowDown / Enter are ignored
    fireEvent.keyDown(window, { key: 'Escape', ctrlKey: true });
    fireEvent.keyDown(window, { key: 'ArrowDown', shiftKey: true });
    fireEvent.keyDown(window, { key: 'Enter', metaKey: true });
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();
    expect(onPeek).not.toHaveBeenCalled();

    // 5. Already defaultPrevented events are ignored
    const preventedEsc = new KeyboardEvent('keydown', {
      key: 'Escape',
      cancelable: true,
    });
    preventedEsc.preventDefault();
    act(() => {
      window.dispatchEvent(preventedEsc);
    });
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();

    // Toggle closed via macOS Option+Shift+D (proving tooltip wrapper didn't block it)
    fireEvent.keyDown(window, {
      altKey: true,
      shiftKey: true,
      code: 'KeyD',
      key: 'Î',
    });
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
    tooltipPopper.remove();

    // 6. Background [inert] and aria-hidden="true" subtrees block Alt+Shift+D completely
    rerender(
      <div data-testid="inert-host">
        <LiveDelegationPill delegations={items} onPeekDelegation={onPeek} />
      </div>,
    );
    screen.getByTestId('inert-host').setAttribute('inert', '');
    fireEvent.keyDown(window, {
      altKey: true,
      shiftKey: true,
      code: 'KeyD',
      key: 'Î',
    });
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
    screen.getByTestId('inert-host').removeAttribute('inert');

    rerender(
      <div aria-hidden="true">
        <LiveDelegationPill delegations={items} onPeekDelegation={onPeek} />
      </div>,
    );
    fireEvent.keyDown(window, {
      altKey: true,
      shiftKey: true,
      code: 'KeyD',
      key: 'Î',
    });
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();

    // Restore visible wrapper and verify editable focus (role="textbox" / .xterm) blocks shortcut
    rerender(
      <div>
        <div className="xterm">
          <div data-testid="xterm-helper" tabIndex={0} />
        </div>
        <div
          data-testid="role-textbox"
          role="textbox"
          contentEditable="plaintext-only"
          suppressContentEditableWarning
          tabIndex={0}
        />
        <LiveDelegationPill delegations={items} onPeekDelegation={onPeek} />
      </div>,
    );
    const textbox = screen.getByTestId('role-textbox');
    await user.click(textbox);
    fireEvent.keyDown(window, {
      altKey: true,
      shiftKey: true,
      code: 'KeyD',
      key: 'Î',
    });
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();

    const xtermEl = screen.getByTestId('xterm-helper');
    act(() => {
      xtermEl.focus();
    });
    fireEvent.keyDown(window, {
      altKey: true,
      shiftKey: true,
      code: 'KeyD',
      key: 'Î',
    });
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
    expect(screen.getByTestId('live-delegation-pill')).toBeInTheDocument();
  });

  it('does not hijack Enter focused on sibling leadingSlot or external page buttons, and closes popover when clicking leadingSlot', async () => {
    const user = userEvent.setup();
    const onPeek = vi.fn<(item: LiveDelegationItem) => void>();
    const onSiblingClick = vi.fn();
    const onPageBtnClick = vi.fn();

    render(
      <div>
        <button
          type="button"
          data-testid="external-page-btn"
          onClick={onPageBtnClick}
        >
          Page action
        </button>
        <LiveDelegationPill
          delegations={buildTestDelegations('zh')}
          onPeekDelegation={onPeek}
          leadingSlot={
            <button
              type="button"
              data-testid="sibling-leading-pill"
              onClick={onSiblingClick}
            >
              Jump
            </button>
          }
        />
      </div>,
    );

    await user.click(screen.getByTestId('live-delegation-pill'));
    expect(screen.getByTestId('live-delegation-popover')).toBeInTheDocument();

    // Focus sibling leadingSlot and press Enter: must NOT trigger delegation peek
    const siblingBtn = screen.getByTestId('sibling-leading-pill');
    act(() => {
      siblingBtn.focus();
    });
    await user.keyboard('{Enter}');
    expect(onSiblingClick).toHaveBeenCalledTimes(1);
    expect(onPeek).not.toHaveBeenCalled();

    // Focus external page button and press Enter: must NOT trigger delegation peek
    const externalBtn = screen.getByTestId('external-page-btn');
    act(() => {
      externalBtn.focus();
    });
    await user.keyboard('{Enter}');
    expect(onPageBtnClick).toHaveBeenCalledTimes(1);
    expect(onPeek).not.toHaveBeenCalled();

    // Clicking leadingSlot (outside own pill/popover container) closes the popover
    fireEvent.pointerDown(siblingBtn);
    expect(screen.queryByTestId('live-delegation-popover')).toBeNull();
  });

  it('maintains symmetric occlusion and resets highlight on controlled open re-entry', () => {
    const items = buildTestDelegations('zh');
    const onOpenChange = vi.fn();

    const { rerender, unmount } = render(
      <LiveDelegationPill
        delegations={items}
        open={false}
        onOpenChange={onOpenChange}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Controlled false -> true: occlusion +1, highlights row 0 (dlg-backend)
    rerender(
      <LiveDelegationPill
        delegations={items}
        open
        onOpenChange={onOpenChange}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    expect(
      screen.getByTestId('live-delegation-row-dlg-backend'),
    ).toHaveAttribute('data-highlighted', 'true');

    // Move highlight down to row 1 (dlg-frontend)
    fireEvent.keyDown(window, { key: 'ArrowDown' });
    expect(
      screen.getByTestId('live-delegation-row-dlg-frontend'),
    ).toHaveAttribute('data-highlighted', 'true');

    // Controlled close -> occlusion back to 0
    rerender(
      <LiveDelegationPill
        delegations={items}
        open={false}
        onOpenChange={onOpenChange}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Controlled re-open -> occlusion +1 and highlight resets cleanly to first item
    rerender(
      <LiveDelegationPill
        delegations={items}
        open
        onOpenChange={onOpenChange}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    expect(
      screen.getByTestId('live-delegation-row-dlg-backend'),
    ).toHaveAttribute('data-highlighted', 'true');

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('scrolls >5 delegation list only on keyboard Arrow navigation, never on initial open or mouse hover', () => {
    const sixItems: LiveDelegationItem[] = Array.from(
      { length: 6 },
      (_, i) => ({
        id: `dlg-${i + 1}`,
        sessionId: `sess-${i + 1}`,
        botId: `bot-${i + 1}`,
        botName: `队友${i + 1}`,
        title: `并发任务 ${i + 1}`,
        status: 'running',
        currentActivity: `步骤 ${i + 1}`,
        elapsedSeconds: 30 + i * 10,
      }),
    );

    const scrollIntoViewMock = vi.fn();
    const originalScrollIntoView = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = scrollIntoViewMock;

    try {
      render(
        <LiveDelegationPill
          delegations={sixItems}
          defaultOpen
          initialHighlightedId="dlg-4"
        />,
      );

      // Initial mount MUST NOT call scrollIntoView (preserves scrollTop = 0)
      expect(scrollIntoViewMock).not.toHaveBeenCalled();

      // Mouse hover MUST NOT call scrollIntoView
      fireEvent.mouseEnter(screen.getByTestId('live-delegation-row-dlg-2'));
      expect(scrollIntoViewMock).not.toHaveBeenCalled();

      // Keyboard ArrowDown MUST call scrollIntoView({ block: 'nearest' })
      fireEvent.keyDown(window, { key: 'ArrowDown' });
      expect(scrollIntoViewMock).toHaveBeenCalledTimes(1);
      expect(scrollIntoViewMock).toHaveBeenCalledWith({ block: 'nearest' });
    } finally {
      HTMLElement.prototype.scrollIntoView = originalScrollIntoView;
    }
  });

  it('defends DelegatedSessionPeekPane against keyCode 229 / Process IME, prototype-chain IDs, and blank bot names', async () => {
    const user = userEvent.setup();
    const onSendSteer = vi.fn();

    const protoPeers: LiveDelegationItem[] = [
      {
        id: 'constructor',
        sessionId: 'sess-ctor',
        botId: 'bot-ctor',
        botName: '  @  ',
        title: 'Prototype constructor id',
        status: 'running',
        currentActivity: 'Running checks',
        elapsedSeconds: 15,
        brief: 'Constructor brief details',
      },
      {
        id: 'toString',
        sessionId: 'sess-str',
        botId: 'bot-str',
        botName: '后端',
        title: 'Prototype toString id',
        status: 'running',
        currentActivity: 'Syncing schema',
        elapsedSeconds: 20,
        brief: 'toString brief details',
      },
    ];

    function ProtoHarness() {
      const [activeId, setActiveId] = useState('constructor');
      const current =
        protoPeers.find((p) => p.id === activeId) ?? protoPeers[0];
      if (!current) return null;
      return (
        <DelegatedSessionPeekPane
          delegation={current}
          peers={protoPeers}
          onSelectPeer={(peer) => {
            setActiveId(peer.id);
          }}
          onSendSteer={onSendSteer}
        />
      );
    }

    render(<ProtoHarness />);

    // Blank botName falls back gracefully in both header and peer switcher
    expect(screen.getByTestId('peek-pane-bot-name')).toHaveTextContent(
      '协作者',
    );
    expect(
      screen.getByTestId('peek-pane-switch-constructor'),
    ).toHaveTextContent('协作者');

    // Type draft on `constructor` ID, block keyCode 229 and key 'Process'
    const input = screen.getByTestId('peek-pane-steer-input');
    await user.type(input, 'draft-for-ctor');
    fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 });
    fireEvent.keyDown(input, { key: 'Process' });
    expect(onSendSteer).not.toHaveBeenCalled();

    // Switch to `toString` peer: draft and brief state stay strictly isolated via Map/Set
    await user.click(screen.getByTestId('peek-pane-switch-toString'));
    expect(screen.getByTestId('peek-pane-steer-input')).toHaveValue('');
    await user.click(screen.getByTestId('peek-pane-brief-toggle'));
    expect(screen.getByTestId('peek-pane-brief-toggle')).toHaveAttribute(
      'aria-expanded',
      'true',
    );

    // Switch back to `constructor`: preserves draft & keeps brief collapsed
    await user.click(screen.getByTestId('peek-pane-switch-constructor'));
    expect(screen.getByTestId('peek-pane-steer-input')).toHaveValue(
      'draft-for-ctor',
    );
    expect(screen.getByTestId('peek-pane-brief-toggle')).toHaveAttribute(
      'aria-expanded',
      'false',
    );
  });

  it('opens child SSE only when LiveDelegationPeekPane is active and closes previous peer SSE on switch or deactivation', async () => {
    const backend = new FakeBackend();
    const parentSession = backend.addSession({
      id: 'sess_peek_parent',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Lead coordinator',
    });
    const peerA = backend.addSession({
      id: 'sess_peek_peer_a',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Peer A',
    });
    const peerB = backend.addSession({
      id: 'sess_peek_peer_b',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Peer B',
    });

    const activeStreams = new Set<string>();
    const openedOrder: string[] = [];
    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url,
      );
      const method = (init?.method ?? 'GET').toUpperCase();
      const streamMatch = /^\/v1\/sessions\/([^/]+)\/stream$/.exec(
        url.pathname,
      );
      if (method === 'GET' && streamMatch?.[1]) {
        const sid = streamMatch[1];
        openedOrder.push(sid);
        activeStreams.add(sid);
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            init?.signal?.addEventListener(
              'abort',
              () => {
                activeStreams.delete(sid);
                try {
                  controller.close();
                } catch {
                  // already closed
                }
              },
              { once: true },
            );
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
        });
      }
      return baseFetch(input, init);
    };

    function PeekActivationHarness() {
      const [isActive, setIsActive] = useState(false);
      const [childSid, setChildSid] = useState(peerA.id);
      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setIsActive(true);
            }}
          >
            activate
          </button>
          <button
            type="button"
            onClick={() => {
              setIsActive(false);
            }}
          >
            deactivate
          </button>
          <button
            type="button"
            onClick={() => {
              setChildSid(peerB.id);
            }}
          >
            switch-peer-b
          </button>
          <LiveDelegationPeekPane
            parentSessionId={parentSession.id}
            childSessionId={childSid}
            isActive={isActive}
          />
        </div>
      );
    }

    const user = userEvent.setup();
    const { unmount } = renderWithProviders(<PeekActivationHarness />, {
      shell,
    });

    // Wait for ConnectionProvider to establish shell; inactive keep-alive tab must NOT open child SSE
    await waitFor(() => {
      expect(screen.getByTestId('delegated-session-peek-pane')).toBeVisible();
    });
    expect(activeStreams.size).toBe(0);
    expect(openedOrder).toEqual([]);

    // Activating opens exactly Peer A
    await user.click(screen.getByRole('button', { name: 'activate' }));
    await waitFor(() => {
      expect([...activeStreams]).toEqual([peerA.id]);
    });

    // Switching peer immediately closes Peer A and opens only Peer B
    await user.click(screen.getByRole('button', { name: 'switch-peer-b' }));
    await waitFor(() => {
      expect([...activeStreams]).toEqual([peerB.id]);
    });

    // Deactivating tab releases Peer B stream immediately
    await user.click(screen.getByRole('button', { name: 'deactivate' }));
    await waitFor(() => {
      expect(activeStreams.size).toBe(0);
    });
    unmount();
  });

  it('matches server InboxItem.kind on inline decision (cmd, browser_handoff, missing-hash fallback), guards double-click, and reuses Idempotency-Key on retry', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const parentSession = backend.addSession({
      id: 'sess_peek_dec_parent',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Coordinator',
    });
    const childCmd = backend.addSession({
      id: 'sess_peek_dec_cmd',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Cmd worker',
    });
    const childHandoff = backend.addSession({
      id: 'sess_peek_dec_handoff',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Browser worker',
    });
    const childNoHash = backend.addSession({
      id: 'sess_peek_dec_nohash',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'High-risk worker',
    });

    backend.delegationsBySession[parentSession.id] = [
      {
        id: 'del_cmd',
        session_id: childCmd.id,
        bot_id: SEED_BOT_IDS.devLead,
        bot_name: 'Runner',
        title: 'Run tests',
        status: 'needs_you',
        current_activity: 'Needs command approval',
        elapsed_seconds: 12,
        started_at: '2026-12-23T08:00:00Z',
        sub_worker_count: 0,
        pending_decision: {
          ask_id: 'ask_cmd_1',
          inbox_item_id: 'inb_cmd_1',
          question: 'Allow `go test ./...`?',
          options: ['Allow', 'Deny'],
          args_hash: 'hash_cmd_1',
          revision: 3,
        },
      },
      {
        id: 'del_handoff',
        session_id: childHandoff.id,
        bot_id: SEED_BOT_IDS.devLead,
        bot_name: 'Browser',
        title: 'Complete sign-in',
        status: 'needs_you',
        current_activity: 'Needs browser handoff',
        elapsed_seconds: 18,
        started_at: '2026-12-23T08:00:00Z',
        sub_worker_count: 0,
        pending_decision: {
          ask_id: 'ask_handoff_1',
          inbox_item_id: 'inb_handoff_1',
          question: 'Finished signing in?',
          options: ['Completed', 'Cancel'],
          revision: 2,
        },
      },
      {
        id: 'del_nohash',
        session_id: childNoHash.id,
        bot_id: SEED_BOT_IDS.devLead,
        bot_name: 'Writer',
        title: 'Click submit',
        status: 'needs_you',
        current_activity: 'Needs browser write',
        elapsed_seconds: 9,
        started_at: '2026-12-23T08:00:00Z',
        sub_worker_count: 0,
        pending_decision: {
          ask_id: 'ask_nohash_1',
          inbox_item_id: 'inb_nohash_1',
          question: 'Allow write?',
          options: ['Allow', 'Deny'],
          revision: 1,
        },
      },
    ];

    const inboxById: Record<string, Record<string, unknown>> = {
      inb_cmd_1: {
        id: 'inb_cmd_1',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: childCmd.id,
        run_id: 'run_cmd_1',
        kind: 'cmd',
        state: 'pending',
        title: 'Run command',
        summary: 'go test ./...',
        payload: {},
        args_hash: 'hash_cmd_1',
        revision: 3,
        created_at: '2026-12-23T08:00:00Z',
      },
      inb_handoff_1: {
        id: 'inb_handoff_1',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: childHandoff.id,
        run_id: 'run_handoff_1',
        kind: 'browser_handoff',
        state: 'pending',
        title: 'Browser handoff',
        summary: 'Sign in required',
        payload: {},
        revision: 2,
        created_at: '2026-12-23T08:00:00Z',
      },
      inb_nohash_1: {
        id: 'inb_nohash_1',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: childNoHash.id,
        run_id: 'run_nohash_1',
        kind: 'browser_write',
        state: 'pending',
        title: 'Browser write',
        summary: 'Submit form',
        payload: {},
        revision: 1,
        created_at: '2026-12-23T08:00:00Z',
      },
    };

    const resolveCalls: Array<{
      path: string;
      idempotencyKey: string | null;
      body: Record<string, unknown>;
    }> = [];
    let failFirstCmdResolve = true;
    let releaseDeferredCmd: (() => void) | null = null;

    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url,
      );
      const method = (init?.method ?? 'GET').toUpperCase();
      if (
        method === 'GET' &&
        /^\/v1\/sessions\/([^/]+)\/stream$/.test(url.pathname)
      ) {
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            init?.signal?.addEventListener(
              'abort',
              () => {
                try {
                  controller.close();
                } catch {
                  // already closed
                }
              },
              { once: true },
            );
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
        });
      }
      const getMatch = /^\/v1\/inbox\/([^/]+)$/.exec(url.pathname);
      if (method === 'GET' && getMatch?.[1] && inboxById[getMatch[1]]) {
        return new Response(JSON.stringify(inboxById[getMatch[1]]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      const resolveMatch = /^\/v1\/inbox\/([^/]+)\/resolve$/.exec(url.pathname);
      if (method === 'POST' && resolveMatch?.[1]) {
        const headers = new Headers(init?.headers);
        const body = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as Record<string, unknown>;
        resolveCalls.push({
          path: url.pathname,
          idempotencyKey: headers.get('Idempotency-Key'),
          body,
        });
        if (resolveMatch[1] === 'inb_cmd_1' && failFirstCmdResolve) {
          failFirstCmdResolve = false;
          await new Promise<void>((resolve) => {
            releaseDeferredCmd = resolve;
          });
          return new Response(
            JSON.stringify({
              error: { code: 'TEMPORARY', message: 'Transient error' },
            }),
            { status: 500, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(
          JSON.stringify({
            ...(inboxById[resolveMatch[1]] ?? {}),
            state: 'resolved',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return baseFetch(input, init);
    };

    function DecisionPeerHarness() {
      const [childSid, setChildSid] = useState(childCmd.id);
      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setChildSid(childHandoff.id);
            }}
          >
            peer-handoff
          </button>
          <button
            type="button"
            onClick={() => {
              setChildSid(childNoHash.id);
            }}
          >
            peer-nohash
          </button>
          <LiveDelegationPeekPane
            parentSessionId={parentSession.id}
            childSessionId={childSid}
            isActive
          />
        </div>
      );
    }

    renderWithProviders(<DecisionPeerHarness />, { shell });

    const allowBtn = await screen.findByTestId(
      'peek-pane-decision-option-inb_cmd_1:0',
    );
    // Double click while first request is in-flight: second click is blocked by mutex + disabled state
    await user.click(allowBtn);
    await waitFor(() => {
      expect(resolveCalls).toHaveLength(1);
      expect(allowBtn).toBeDisabled();
    });
    fireEvent.click(allowBtn);
    expect(resolveCalls).toHaveLength(1);
    expect(resolveCalls[0]?.body).toEqual({
      kind: 'cmd',
      decision: 'allow',
      remember_scope: 'once',
      decided_via: 'app',
      expected_revision: 3,
      expected_args_hash: 'hash_cmd_1',
    });

    // Release first transient failure and retry: MUST reuse identical Idempotency-Key
    act(() => {
      releaseDeferredCmd?.();
    });
    await waitFor(() => {
      expect(allowBtn).toBeEnabled();
    });
    await user.click(allowBtn);
    await waitFor(() => {
      expect(resolveCalls).toHaveLength(2);
    });
    expect(resolveCalls[0]?.idempotencyKey).toBeTruthy();
    expect(resolveCalls[1]?.idempotencyKey).toBe(
      resolveCalls[0]?.idempotencyKey,
    );

    // Switch to browser_handoff peer: sends { kind: 'browser_handoff', action: 'completed' } without decision
    await user.click(screen.getByRole('button', { name: 'peer-handoff' }));
    const completeBtn = await screen.findByTestId(
      'peek-pane-decision-option-inb_handoff_1:0',
    );
    await waitFor(() => {
      expect(screen.getByText('Finished signing in?')).toBeInTheDocument();
    });
    await user.click(completeBtn);
    await waitFor(() => {
      expect(resolveCalls).toHaveLength(3);
    });
    expect(resolveCalls[2]?.body).toEqual({
      kind: 'browser_handoff',
      action: 'completed',
      decided_via: 'app',
      expected_revision: 2,
    });
    expect('decision' in (resolveCalls[2]?.body ?? {})).toBe(false);

    // Switch to high-risk browser_write lacking args_hash: navigates instead of submitting invalid 400
    location.hash = '#/s/sess_peek_dec_parent';
    await user.click(screen.getByRole('button', { name: 'peer-nohash' }));
    const noHashBtn = await screen.findByTestId(
      'peek-pane-decision-option-inb_nohash_1:0',
    );
    await user.click(noHashBtn);
    await waitFor(() => {
      expect(location.hash).toBe(`#/s/${childNoHash.id}`);
    });
    expect(resolveCalls).toHaveLength(3);
  });
});
