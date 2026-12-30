import { act, fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  DeckDialog,
  type DeckBotRef,
  type DeckItem,
  type DeckSourceExcerpt,
} from './index';

import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';

const SAMPLE_BOTS: readonly DeckBotRef[] = [
  { id: 'bot-lead', name: '@主控', avatar: 'preset:lead' },
  { id: 'bot-backend', name: '@后端', avatar: 'preset:backend' },
  { id: 'bot-frontend', name: '前端', avatar: 'preset:frontend' },
];

function createSampleItem(overrides: Partial<DeckItem> = {}): DeckItem {
  return {
    id: 'item-1',
    title: '12 月发布范围',
    doneMeans: '锁定 0.9.2 发布范围与排期',
    status: 'needs_you',
    waitLabel: '40 分钟',
    bot: { id: 'bot-lead', name: '@主控', avatar: 'preset:lead' },
    sessionId: 'sess-1',
    sessionTitle: '主对话',
    attachments: [
      { id: 'att-1', name: 'PR #396', kind: 'pr', statusLabel: '已合入' },
    ],
    activities: [
      {
        id: 'act-anchored',
        kind: 'question',
        authorKind: 'bot',
        authorBotId: 'bot-lead',
        authorAvatar: 'preset:lead',
        authorName: '@主控',
        text: '建议把设置页方案挪到 1 月。',
        timestampLabel: '11:40',
        source: {
          sessionId: 'sess-1',
          nodeId: 'n-2',
          seq: 2,
          runId: 'run-1',
          reachable: true,
        },
      },
      {
        id: 'act-system',
        kind: 'system',
        authorKind: 'system',
        authorName: 'System',
        text: '状态自动流转',
        timestampLabel: '11:41',
        source: null,
      },
    ],
    question: {
      askId: 'ask-1',
      prompt: '设置页方案放 12 月还是 1 月？',
      options: [
        { id: 'opt-jan', label: '挪到 1 月', recommended: true },
        { id: 'opt-dec', label: '仍放 12 月' },
      ],
      shortcutsEnabled: true,
    },
    sourceExcerpt: {
      sessionId: 'sess-1',
      sessionTitle: '主对话',
      state: 'anchored',
      anchor: {
        sessionId: 'sess-1',
        nodeId: 'n-2',
        seq: 2,
        runId: 'run-1',
        reachable: true,
      },
      hasEarlier: true,
      hasLater: true,
      messages: [
        {
          id: 'm-1',
          nodeId: 'n-1',
          seq: 1,
          role: 'user',
          content: '12 月这版放哪些？',
          timestampLabel: '11:02',
        },
        {
          id: 'm-2',
          nodeId: 'n-2',
          seq: 2,
          runId: 'run-1',
          role: 'assistant',
          content: '建议 12 月只放连接器拆分和发布流程。',
        },
      ],
    },
    ...overrides,
  };
}

describe('Approvals/Deck DeckDialog', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  it('reuses DecisionInputBlock, strips @ from Bot names, supports inline status switching, and highlights anchored transcript on activity click', async () => {
    const user = userEvent.setup();
    const onDecisionSubmit = vi.fn();
    const onOverflowAction = vi.fn();
    const onJumpToSource = vi.fn();
    const onLoadEarlier = vi.fn();
    const onLoadLater = vi.fn();

    render(
      <DeckDialog
        open
        item={createSampleItem()}
        queueIndex={1}
        queueTotal={3}
        remainingNeedsYouCount={2}
        availableBots={SAMPLE_BOTS}
        onDecisionSubmit={onDecisionSubmit}
        onOverflowAction={onOverflowAction}
        onJumpToSource={onJumpToSource}
        onLoadEarlierTranscript={onLoadEarlier}
        onLoadLaterTranscript={onLoadLater}
        onClose={vi.fn()}
      />,
    );

    // Pure Bot display name (zero leading '@') & flat header (zero parent breadcrumb)
    expect(screen.getByTestId('deck-bot-name')).toHaveTextContent('主控');
    expect(screen.getByTestId('deck-bot-name').textContent).not.toContain('@');
    expect(screen.getByTestId('deck-queue-counter')).toHaveTextContent('1 / 3');
    expect(screen.queryByTestId('deck-parent-breadcrumb')).toBeNull();

    // Stack depth: 3 total remaining -> 2 stack layers
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-stack-depth',
      '2',
    );
    expect(screen.getByTestId('deck-stack-layer-1')).toBeInTheDocument();
    expect(screen.getByTestId('deck-stack-layer-2')).toBeInTheDocument();

    // Shared DecisionInputBlock is directly mounted
    expect(screen.getByTestId('decision-input-block')).toBeInTheDocument();
    expect(screen.getByTestId('decision-option-kbd-1')).toHaveTextContent('1');

    // Inline status selector renders Orca geometric icons (in_progress uses blue --running token) and triggers set_status
    await user.click(screen.getByTestId('deck-item-status'));
    const inProgressOption = await screen.findByTestId(
      'deck-inline-status-in_progress',
    );
    const inProgressIcon = inProgressOption.querySelector(
      '[data-slot="deck-item-status-icon"][data-status="in_progress"]',
    );
    expect(inProgressIcon).not.toBeNull();
    expect(inProgressIcon?.innerHTML).toContain('var(--running)');
    await user.click(screen.getByTestId('deck-inline-status-waiting'));
    expect(onOverflowAction).toHaveBeenCalledWith({
      type: 'set_status',
      itemId: 'item-1',
      status: 'waiting',
    });

    // Anchored substantive activity card is clickable (role="button"); non-anchored system activity is quiet static div
    const anchoredActivity = screen.getByTestId('deck-activity-act-anchored');
    const systemActivity = screen.getByTestId('deck-activity-act-system');
    expect(anchoredActivity).toHaveAttribute('role', 'button');
    expect(anchoredActivity).toHaveAttribute('data-activity-anchored', 'true');
    expect(systemActivity.tagName).toBe('DIV');
    expect(systemActivity).toHaveAttribute('data-activity-tone', 'quiet');
    expect(systemActivity).toHaveAttribute('data-activity-anchored', 'false');

    // Clicking anchored activity activates 1.6s .ello-source-hit on anchored message
    const targetMsg = screen.getByTestId('deck-transcript-msg-m-2');
    expect(targetMsg).toHaveAttribute('data-source-anchored', 'true');
    expect(targetMsg).toHaveAttribute('data-source-hit', 'false');

    await user.click(anchoredActivity);
    expect(targetMsg).toHaveAttribute('data-source-hit', 'true');
    expect(targetMsg).toHaveClass('ello-source-hit');
    expect(targetMsg).toHaveAttribute('data-hit-cycle', 'odd');

    // Second click flips cycle to replay animation cleanly
    await user.click(anchoredActivity);
    expect(targetMsg).toHaveAttribute('data-hit-cycle', 'even');

    // Load earlier / later & jump to source callbacks
    await user.click(screen.getByTestId('deck-transcript-load-earlier'));
    expect(onLoadEarlier).toHaveBeenCalledWith('sess-1');
    await user.click(screen.getByTestId('deck-transcript-load-later'));
    expect(onLoadLater).toHaveBeenCalledWith('sess-1');
    await user.click(screen.getByTestId('deck-jump-to-source-btn'));
    expect(onJumpToSource).toHaveBeenCalledWith(
      'sess-1',
      expect.objectContaining({ nodeId: 'n-2', seq: 2 }),
    );

    // Submitting option via reused DecisionInputBlock passes itemId + payload
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    expect(onDecisionSubmit).toHaveBeenCalledWith('item-1', {
      mode: 'decide',
      selectedOptionIds: ['opt-jan'],
      text: '',
      attachments: [],
    });
  });

  it('renders all 3 degraded source states accurately (unanchored, retracted, no_session) and zero stack layers when only 1 item remains', () => {
    const unanchoredExcerpt: DeckSourceExcerpt = {
      sessionId: 'sess-old',
      sessionTitle: '旧会话',
      state: 'unanchored',
      anchor: null,
      messages: [
        {
          id: 'mu',
          nodeId: 'nu',
          seq: 9,
          role: 'assistant',
          content: '末尾消息',
        },
      ],
    };

    const { rerender } = render(
      <DeckDialog
        open
        item={createSampleItem({ sourceExcerpt: unanchoredExcerpt })}
        remainingNeedsYouCount={0}
        onJumpToSource={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-stack-depth',
      '0',
    );
    expect(screen.queryByTestId('deck-stack-layer-1')).toBeNull();
    expect(screen.getByTestId('deck-readonly-transcript')).toHaveAttribute(
      'data-source-state',
      'unanchored',
    );
    expect(
      screen.getByTestId('deck-transcript-unanchored-banner'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('deck-jump-to-source-btn')).toHaveTextContent(
      '打开会话',
    );
    expect(screen.getByTestId('deck-transcript-msg-mu')).toHaveAttribute(
      'data-source-anchored',
      'false',
    );

    // Retracted (reachable=false)
    rerender(
      <DeckDialog
        open
        item={createSampleItem({
          sourceExcerpt: {
            sessionId: 'sess-rewound',
            sessionTitle: '撤回会话',
            state: 'retracted',
            anchor: {
              sessionId: 'sess-rewound',
              nodeId: 'n-gone',
              seq: 42,
              reachable: false,
            },
            messages: [],
          },
        })}
        remainingNeedsYouCount={1}
        onJumpToSource={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    // Total 2 remaining -> exactly 1 stack layer
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-stack-depth',
      '1',
    );
    expect(screen.getByTestId('deck-stack-layer-1')).toBeInTheDocument();
    expect(screen.queryByTestId('deck-stack-layer-2')).toBeNull();
    expect(
      screen.getByTestId('deck-transcript-retracted-banner'),
    ).toHaveTextContent('这段对话已撤回');

    // no_session hides right pane and centers left pane
    rerender(
      <DeckDialog
        open
        item={createSampleItem({
          sourceExcerpt: { state: 'no_session', messages: [] },
        })}
        remainingNeedsYouCount={0}
        onClose={vi.fn()}
      />,
    );

    expect(screen.queryByTestId('deck-readonly-transcript')).toBeNull();
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-has-right-pane',
      'false',
    );
    expect(screen.getByTestId('deck-left-pane')).toHaveAttribute(
      'data-single-column',
      'true',
    );
  });

  it('enforces graded Esc backoff with IME & repeat guards, plus per-item draft isolation', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const itemA = createSampleItem({ id: 'item-a', title: '任务 A' });
    const itemB = createSampleItem({ id: 'item-b', title: '任务 B' });

    const { rerender } = render(
      <DeckDialog open item={itemA} onClose={onClose} />,
    );

    const inputA = screen.getByTestId('decision-reply-input');
    await user.click(inputA);
    await user.type(inputA, '保留的草稿 A');
    expect(inputA).toHaveFocus();

    // IME composing (isComposing / keyCode 229) and key repeat must be ignored completely
    fireEvent.keyDown(window, { key: 'Escape', isComposing: true });
    fireEvent.keyDown(window, { key: 'Escape', keyCode: 229 });
    fireEvent.keyDown(window, { key: 'Escape', repeat: true });
    expect(onClose).not.toHaveBeenCalled();
    expect(inputA).toHaveFocus();

    // First real Esc while focused input has unsaved draft: blurs input, preserves draft, does NOT close
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    expect(inputA).not.toHaveFocus();
    expect(inputA).toHaveValue('保留的草稿 A');
    expect(screen.getByTestId('deck-dialog')).toHaveAttribute(
      'data-esc-blurred',
      'true',
    );

    // Switch to Item B: draft is cleanly isolated (empty on B)
    rerender(<DeckDialog open item={itemB} onClose={onClose} />);
    const inputB = screen.getByTestId('decision-reply-input');
    expect(inputB).toHaveValue('');
    await user.click(inputB);
    await user.type(inputB, '草稿 B');

    // Switch back to Item A: Item A draft is intact and unpolluted by B.
    // Because DecisionInputBlock is keyed by item:askId, remounting Item A leaves input unfocused.
    rerender(<DeckDialog open item={itemA} onClose={onClose} />);
    const restoredInputA = screen.getByTestId('decision-reply-input');
    expect(restoredInputA).toHaveValue('保留的草稿 A');
    expect(restoredInputA).not.toHaveFocus();

    // Focus restoredInputA with its preserved draft: 1st Esc blurs keeping draft; 2nd Esc closes Deck.
    await user.click(restoredInputA);
    expect(restoredInputA).toHaveFocus();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    expect(restoredInputA).not.toHaveFocus();
    expect(restoredInputA).toHaveValue('保留的草稿 A');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);

    // With empty draft, a single Esc closes Deck immediately even if input is focused
    const onCloseEmpty = vi.fn();
    rerender(
      <DeckDialog
        open
        item={createSampleItem({ id: 'item-empty-draft' })}
        onClose={onCloseEmpty}
      />,
    );
    await user.click(screen.getByTestId('decision-reply-input'));
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onCloseEmpty).toHaveBeenCalledTimes(1);
  });

  it('maintains useNativeBrowserOcclusion balance on open, close, and unmount, and traps/restores focus', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();

    function Host({ initiallyOpen }: { initiallyOpen: boolean }) {
      return (
        <div>
          <button type="button" data-testid="outside-trigger">
            Open
          </button>
          <DeckDialog
            open={initiallyOpen}
            item={createSampleItem({
              sourceExcerpt: { state: 'no_session', messages: [] },
            })}
            onClose={onClose}
          />
        </div>
      );
    }

    const { rerender, unmount } = render(<Host initiallyOpen={false} />);
    const trigger = screen.getByTestId('outside-trigger');
    trigger.focus();
    expect(trigger).toHaveFocus();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Opening pushes occlusion (+1) and moves focus into Deck dialog
    rerender(<Host initiallyOpen />);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    const dialog = screen.getByTestId('deck-dialog');
    expect(dialog.contains(document.activeElement)).toBe(true);

    // Tab wraps cleanly inside the dialog without escaping to outside trigger (both Shift+Tab and forward Tab)
    const closeBtn = screen.getByTestId('deck-close-btn');
    act(() => {
      closeBtn.focus();
    });
    await user.keyboard('{Shift>}{Tab}{/Shift}');
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(trigger).not.toHaveFocus();

    // Duplicate inline submit button inside DecisionInputBlock is removed; unified primary CTA lives in Sticky footer
    expect(screen.queryByTestId('decision-submit-btn')).toBeNull();
    const submitBtn = screen.getByTestId('deck-primary-cta');
    const replyInput = screen.getByTestId('decision-reply-input');
    await user.click(replyInput);
    await user.type(replyInput, 'a');
    act(() => {
      submitBtn.focus();
    });
    await user.keyboard('{Tab}');
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(trigger).not.toHaveFocus();

    // Closing pops occlusion back to 0 and restores focus to trigger
    rerender(<Host initiallyOpen={false} />);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(trigger).toHaveFocus();

    // Unmounting while open still guarantees occlusion returns to 0
    rerender(<Host initiallyOpen />);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('handles 409 conflict, network retry preserving draft, and auto-focuses Next button after answering', async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    const onNext = vi.fn();

    const errorItem = createSampleItem({
      question: {
        askId: 'ask-err',
        prompt: '是否发版？',
        options: [{ id: 'yes', label: '发版' }],
        submitPhase: 'error',
        errorMessage: '网络超时，草稿已保留',
      },
    });

    const { rerender } = render(
      <DeckDialog
        open
        item={errorItem}
        onDecisionRetry={onRetry}
        onNextItem={onNext}
        onClose={vi.fn()}
      />,
    );

    const input = screen.getByTestId('decision-reply-input');
    await user.type(input, '保留草稿并重试');
    expect(screen.getByTestId('decision-submit-error')).toHaveTextContent(
      '网络超时，草稿已保留',
    );
    await user.click(screen.getByTestId('decision-retry-btn'));
    expect(onRetry).toHaveBeenCalledWith(
      'item-1',
      expect.objectContaining({ text: '保留草稿并重试' }),
    );

    // 409 conflict converges cleanly and auto-focuses Next button
    const conflictItem = createSampleItem({
      question: {
        askId: 'ask-err',
        prompt: '是否发版？',
        options: [{ id: 'yes', label: '发版' }],
        submitPhase: 'conflict',
        conflictResolution: { answer: '发版', decidedBy: '飞书' },
      },
    });

    rerender(
      <DeckDialog
        open
        item={conflictItem}
        nextItemPreview={{ id: 'item-2', title: '连接器空态' }}
        onNextItem={onNext}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByTestId('decision-input-conflict')).toHaveTextContent(
      '已由他端答复 (飞书)',
    );
    const nextBtn = screen.getByTestId('deck-next-primary-btn');
    expect(nextBtn).toHaveTextContent('下一件：连接器空态');
    expect(nextBtn).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(onNext).toHaveBeenCalledTimes(1);
  });

  it('supports non-needs_you follow-up and overflow menu transfer/force-complete/two-step delete', async () => {
    const user = userEvent.setup();
    const onOverflowAction = vi.fn();
    const onFollowUpSubmit = vi.fn();
    const onClose = vi.fn();

    const runningItem = createSampleItem({
      status: 'in_progress',
      question: null,
    });

    render(
      <DeckDialog
        open
        item={runningItem}
        availableBots={SAMPLE_BOTS}
        onOverflowAction={onOverflowAction}
        onFollowUpSubmit={onFollowUpSubmit}
        onClose={onClose}
      />,
    );

    // Question options are NOT shown for non-needs_you tasks
    expect(screen.queryByTestId('decision-input-block')).toBeNull();
    const followUpInput = screen.getByTestId('deck-followup-input');
    await user.type(followUpInput, '补跑 Windows 单测{Enter}');
    expect(onFollowUpSubmit).toHaveBeenCalledWith('item-1', {
      text: '补跑 Windows 单测',
      attachments: [],
      wakeBot: true,
    });

    // Open overflow menu -> Esc closes menu without closing Deck
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    expect(screen.getByTestId('deck-overflow-content')).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(onClose).not.toHaveBeenCalled();

    // Open overflow menu -> Force complete -> inline reason bar (Esc closes panel first, not Deck)
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    await user.click(screen.getByTestId('deck-overflow-force-complete'));
    const reasonInput = screen.getByTestId('deck-inline-reason-input');
    expect(reasonInput).toBeInTheDocument();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.queryByTestId('deck-inline-reason-input')).toBeNull();

    // Open overflow menu -> Force complete with reason
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    await user.click(screen.getByTestId('deck-overflow-force-complete'));
    await user.type(
      screen.getByTestId('deck-inline-reason-input'),
      '已人工验收完成',
    );
    await user.click(screen.getByTestId('deck-inline-confirm-reason-btn'));
    expect(onOverflowAction).toHaveBeenCalledWith({
      type: 'force_complete',
      itemId: 'item-1',
      reason: '已人工验收完成',
    });

    // Open overflow menu -> Transfer owner (pure names with zero '@')
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    const transferSub = screen.getByTestId('deck-overflow-transfer-sub');
    act(() => {
      transferSub.focus();
    });
    await user.keyboard('{ArrowRight}');
    const transferBackend = await screen.findByTestId(
      'deck-overflow-transfer-bot-backend',
    );
    expect(transferBackend).toHaveTextContent('后端');
    expect(transferBackend.textContent).not.toContain('@');
    await user.click(transferBackend);
    expect(onOverflowAction).toHaveBeenCalledWith({
      type: 'transfer_owner',
      itemId: 'item-1',
      targetBotId: 'bot-backend',
    });

    // Open overflow menu -> Delete requires explicit two-step confirmation
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    await user.click(screen.getByTestId('deck-overflow-delete'));
    expect(onOverflowAction).not.toHaveBeenCalledWith(
      expect.objectContaining({ type: 'delete' }),
    );
    expect(
      screen.getByTestId('deck-inline-delete-confirm'),
    ).toBeInTheDocument();
    await user.click(screen.getByTestId('deck-inline-confirm-delete-btn'));
    expect(onOverflowAction).toHaveBeenCalledWith({
      type: 'delete',
      itemId: 'item-1',
    });
  });

  it('renders English locale cleanly with zero leaked Chinese characters across Deck states', () => {
    getPrefsActions().setLocale('en');
    const enItem = createSampleItem({
      title: 'December release scope',
      doneMeans: 'Confirm release deliverables',
      waitLabel: '40m',
      bot: { id: 'bot-lead', name: 'Lead', avatar: 'preset:lead' },
      sessionTitle: 'Main chat',
      attachments: [
        { id: 'att-en', name: 'PR #396', kind: 'pr', statusLabel: 'Merged' },
      ],
      activities: [
        {
          id: 'act-en',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-lead',
          authorName: 'Lead',
          text: 'Recommend deferring settings overhaul to Jan.',
          timestampLabel: '11:40',
          source: {
            sessionId: 'sess-en',
            nodeId: 'n-en',
            seq: 1,
            reachable: true,
          },
        },
      ],
      question: {
        askId: 'ask-en',
        prompt: 'Move settings overhaul to January?',
        options: [
          { id: 'yes', label: 'Move to Jan', recommended: true },
          { id: 'no', label: 'Keep in Dec' },
        ],
      },
      sourceExcerpt: {
        sessionId: 'sess-en',
        sessionTitle: 'Main chat',
        state: 'unanchored',
        anchor: null,
        hasEarlier: true,
        hasLater: true,
        messages: [
          {
            id: 'm-en',
            nodeId: 'n-en',
            seq: 1,
            role: 'assistant',
            content: 'Ready for your call.',
          },
        ],
      },
    });

    const { container, rerender } = render(
      <DeckDialog
        open
        item={enItem}
        queueIndex={1}
        queueTotal={2}
        remainingNeedsYouCount={1}
        availableBots={[{ id: 'bot-lead', name: 'Lead' }]}
        onJumpToSource={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    expect(screen.getByTestId('deck-item-status')).toHaveTextContent(
      'Needs you',
    );
    expect(screen.getByTestId('deck-skip-next-btn')).toHaveTextContent(
      'Next (1 left)',
    );
    expect(screen.getByTestId('deck-jump-to-source-btn')).toHaveTextContent(
      'Open session',
    );

    // Check retracted & empty state in English too
    rerender(
      <DeckDialog
        open
        item={{
          ...enItem,
          sourceExcerpt: {
            sessionId: 'sess-en',
            sessionTitle: 'Main chat',
            state: 'retracted',
            messages: [],
          },
        }}
        onClose={vi.fn()}
      />,
    );
    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    expect(
      screen.getByTestId('deck-transcript-retracted-banner'),
    ).toHaveTextContent('This conversation segment was rewound');

    rerender(<DeckDialog open item={null} onClose={vi.fn()} />);
    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    expect(screen.getByTestId('deck-all-caught-up-title')).toHaveTextContent(
      'All caught up',
    );
  });

  it('isolates DecisionInputBlock by composite item:askId key and isolates in-flight async submissions across card switches (P1-1)', async () => {
    const user = userEvent.setup();

    let rejectDecisionA: ((err: Error) => void) | null = null;
    const onDecisionSubmit = vi.fn((itemId: string) => {
      if (itemId === 'item-a') {
        return new Promise<void>((_resolve, reject) => {
          rejectDecisionA = reject;
        });
      }
      return Promise.resolve();
    });

    const itemA = createSampleItem({
      id: 'item-a',
      title: '任务 A',
      question: {
        askId: 'ask-a-1',
        prompt: '问题 A1',
        options: [{ id: 'a1', label: '选项 A1' }],
      },
    });
    const itemA2 = createSampleItem({
      id: 'item-a',
      title: '任务 A',
      question: {
        askId: 'ask-a-2',
        prompt: '问题 A2',
        options: [{ id: 'a2', label: '选项 A2' }],
      },
    });
    const itemB = createSampleItem({
      id: 'item-b',
      title: '任务 B',
      question: {
        askId: 'ask-b-1',
        prompt: '问题 B1',
        options: [{ id: 'b1', label: '选项 B1' }],
      },
    });

    const { rerender } = render(
      <DeckDialog
        open
        item={itemA}
        onDecisionSubmit={onDecisionSubmit}
        onClose={vi.fn()}
      />,
    );

    // Start async submission on A, then switch to B while A is still in-flight
    await user.click(screen.getByTestId('decision-option-a1'));
    rerender(
      <DeckDialog
        open
        item={itemB}
        onDecisionSubmit={onDecisionSubmit}
        onClose={vi.fn()}
      />,
    );

    // Item B must NOT be blocked by Item A's in-flight promise
    await user.click(screen.getByTestId('decision-option-b1'));
    expect(onDecisionSubmit).toHaveBeenCalledWith(
      'item-b',
      expect.objectContaining({ selectedOptionIds: ['b1'] }),
    );

    // Rejecting Item A must NOT render an error banner onto Item B
    await act(async () => {
      rejectDecisionA?.(new Error('Item A failed'));
      await Promise.resolve();
    });
    expect(screen.queryByTestId('decision-submit-error')).toBeNull();

    // Same item.id with a new askId remounts fresh DecisionInputBlock without stale state
    const failingSubmit = vi
      .fn()
      .mockRejectedValueOnce(new Error('旧提问失败'));
    rerender(
      <DeckDialog
        open
        item={itemA}
        onDecisionSubmit={failingSubmit}
        onClose={vi.fn()}
      />,
    );
    await user.click(screen.getByTestId('decision-option-a1'));
    expect(
      await screen.findByTestId('decision-submit-error'),
    ).toHaveTextContent('旧提问失败');
    rerender(
      <DeckDialog
        open
        item={itemA2}
        onDecisionSubmit={vi.fn()}
        onClose={vi.fn()}
      />,
    );
    expect(screen.queryByTestId('decision-submit-error')).toBeNull();

    // Per-item async follow-up isolation: in-flight A never blocks B and A's error never bleeds onto B
    let rejectFollowUpA: ((err: Error) => void) | null = null;
    const onFollowUpSubmit = vi.fn((itemId: string) => {
      if (itemId === 'run-a') {
        return new Promise<void>((_resolve, reject) => {
          rejectFollowUpA = reject;
        });
      }
      return Promise.resolve();
    });

    const runA = createSampleItem({
      id: 'run-a',
      status: 'in_progress',
      question: null,
    });
    const runB = createSampleItem({
      id: 'run-b',
      status: 'in_progress',
      question: null,
    });

    rerender(
      <DeckDialog
        open
        item={runA}
        onFollowUpSubmit={onFollowUpSubmit}
        onClose={vi.fn()}
      />,
    );
    await user.type(screen.getByTestId('deck-followup-input'), '消息 A{Enter}');

    rerender(
      <DeckDialog
        open
        item={runB}
        onFollowUpSubmit={onFollowUpSubmit}
        onClose={vi.fn()}
      />,
    );
    await user.type(screen.getByTestId('deck-followup-input'), '消息 B{Enter}');
    expect(onFollowUpSubmit).toHaveBeenCalledWith(
      'run-b',
      expect.objectContaining({ text: '消息 B' }),
    );

    await act(async () => {
      rejectFollowUpA?.(new Error('A 发送失败'));
      await Promise.resolve();
    });
    // Item B has zero leaked error
    expect(screen.queryByTestId('deck-followup-error')).toBeNull();

    // Switching back to Item A shows Item A's isolated error
    rerender(
      <DeckDialog
        open
        item={runA}
        onFollowUpSubmit={onFollowUpSubmit}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByTestId('deck-followup-error')).toHaveTextContent(
      'A 发送失败',
    );
  });

  it('guards window Escape/Tab against inert keep-alive containers, foreground modals, and hidden ancestors (P1-2)', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();

    const { rerender } = render(
      <div>
        <div inert>
          <DeckDialog
            open
            item={createSampleItem({
              sourceExcerpt: { state: 'no_session', messages: [] },
            })}
            onClose={onClose}
          />
        </div>
        <button type="button" data-testid="foreground-btn">
          Active Foreground
        </button>
      </div>,
    );

    const fgBtn = screen.getByTestId('foreground-btn');
    act(() => {
      fgBtn.focus();
    });

    // Inside inert container: Escape must NOT close Deck and Tab must NOT hijack foreground focus
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.keyDown(window, { key: 'Tab' });
    expect(fgBtn).toHaveFocus();

    // When obscured by a later visible foreground dialog: Escape must NOT close Deck
    rerender(
      <div>
        <DeckDialog
          open
          item={createSampleItem({
            sourceExcerpt: { state: 'no_session', messages: [] },
          })}
          onClose={onClose}
        />
        <div role="dialog" aria-modal="true" aria-label="Confirm modal">
          <button type="button" data-testid="top-modal-btn">
            Top Modal
          </button>
        </div>
      </div>,
    );

    const topModalBtn = screen.getByTestId('top-modal-btn');
    act(() => {
      topModalBtn.focus();
    });
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    await user.keyboard('{Tab}');
    expect(onClose).not.toHaveBeenCalled();

    // Hidden ancestor (`display: none`) inside DeckDialog must be skipped by Tab focus trap
    rerender(
      <DeckDialog
        open
        item={createSampleItem({
          sourceExcerpt: { state: 'no_session', messages: [] },
        })}
        onClose={onClose}
      />,
    );
    const dialog = screen.getByTestId('deck-dialog');
    const hiddenWrapper = document.createElement('div');
    hiddenWrapper.style.display = 'none';
    const hiddenBtn = document.createElement('button');
    hiddenBtn.textContent = 'Hidden inside display:none';
    hiddenWrapper.appendChild(hiddenBtn);
    dialog.appendChild(hiddenWrapper);

    const closeBtn = screen.getByTestId('deck-close-btn');
    act(() => {
      closeBtn.focus();
    });
    await user.keyboard('{Shift>}{Tab}{/Shift}');
    expect(hiddenBtn).not.toHaveFocus();
    expect(dialog.contains(document.activeElement)).toBe(true);
    hiddenWrapper.remove();
  });

  it('resets overflowMenuOpen and inlineOverflowMode on close/empty/switch and resets inline reason draft by key (P1-3)', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const item = createSampleItem({
      status: 'in_progress',
      question: null,
      sourceExcerpt: { state: 'no_session', messages: [] },
    });

    const { rerender } = render(
      <DeckDialog
        open
        item={item}
        availableBots={SAMPLE_BOTS}
        onClose={onClose}
      />,
    );

    // Open overflow menu, then switch directly to empty state (unmounts Radix menu without onOpenChange(false))
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    expect(screen.getByTestId('deck-overflow-content')).toBeInTheDocument();

    rerender(
      <DeckDialog
        open
        item={null}
        availableBots={SAMPLE_BOTS}
        onClose={onClose}
      />,
    );
    // Esc must still close the empty Deck cleanly (overflowMenuOpen was reset)
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);

    // Open force_complete, type a reason, then switch directly to force_cancel -> draft must reset via composite key
    rerender(
      <DeckDialog
        open
        item={item}
        availableBots={SAMPLE_BOTS}
        onClose={onClose}
      />,
    );
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    await user.click(screen.getByTestId('deck-overflow-force-complete'));
    await user.type(screen.getByTestId('deck-inline-reason-input'), '旧原因');
    expect(screen.getByTestId('deck-inline-reason-input')).toHaveValue(
      '旧原因',
    );

    await user.click(screen.getByTestId('deck-overflow-trigger'));
    await user.click(screen.getByTestId('deck-overflow-force-cancel'));
    expect(screen.getByTestId('deck-inline-reason-input')).toHaveValue('');

    // Closing and reopening Deck must clear any previously opened inline overflow panel
    rerender(
      <DeckDialog
        open={false}
        item={item}
        availableBots={SAMPLE_BOTS}
        onClose={onClose}
      />,
    );
    rerender(
      <DeckDialog
        open
        item={item}
        availableBots={SAMPLE_BOTS}
        onClose={onClose}
      />,
    );
    expect(screen.queryByTestId('deck-inline-reason-input')).toBeNull();
  });

  it('restores focus to original trigger button after closing a free-input autoFocus Deck (P1-4)', () => {
    const freeInputItem = createSampleItem({
      question: {
        askId: 'ask-free',
        prompt: '请直接输入标题',
        options: [],
      },
      sourceExcerpt: { state: 'no_session', messages: [] },
    });

    function FreeInputHost({ open }: { open: boolean }) {
      return (
        <div>
          <button type="button" data-testid="free-trigger">
            Open Free Input Deck
          </button>
          <DeckDialog open={open} item={freeInputItem} onClose={vi.fn()} />
        </div>
      );
    }

    const { rerender } = render(<FreeInputHost open={false} />);
    const trigger = screen.getByTestId('free-trigger');
    act(() => {
      trigger.focus();
    });
    expect(trigger).toHaveFocus();

    // Open: free-input autoFocusInput moves focus to decision-reply-input
    rerender(<FreeInputHost open />);
    expect(screen.getByTestId('decision-reply-input')).toHaveFocus();

    // Close: focus MUST return to trigger (not document.body)
    rerender(<FreeInputHost open={false} />);
    expect(trigger).toHaveFocus();
  });

  it('safely handles special-character message IDs and blocks unreachable or cross-session activity anchors (P1-5 & P2-4)', async () => {
    const user = userEvent.setup();
    const onJumpToSource = vi.fn();
    const onFollowUpSubmit = vi.fn();
    const specialMsgId = 'msg-"quote"\\slash[1]';

    const item = createSampleItem({
      status: 'in_progress',
      question: null,
      activities: [
        {
          id: 'act-special',
          kind: 'comment',
          authorKind: 'bot',
          authorBotId: 'bot-lead',
          authorName: '主控',
          text: '特殊 ID 原话定位',
          timestampLabel: '12:00',
          source: {
            sessionId: 'sess-current',
            nodeId: 'n-special',
            seq: 10,
            reachable: true,
          },
        },
        {
          id: 'act-unreachable',
          kind: 'comment',
          authorKind: 'bot',
          authorBotId: 'bot-lead',
          authorName: '主控',
          text: '已撤回原话不可点击',
          timestampLabel: '12:01',
          source: {
            sessionId: 'sess-current',
            nodeId: 'n-gone',
            seq: 11,
            reachable: false,
          },
        },
        {
          id: 'act-cross-session',
          kind: 'comment',
          authorKind: 'bot',
          authorBotId: 'bot-lead',
          authorName: '主控',
          text: '跨会话记录不可点击',
          timestampLabel: '12:02',
          source: {
            sessionId: 'sess-other',
            nodeId: 'n-special',
            seq: 10,
            reachable: true,
          },
        },
      ],
      sourceExcerpt: {
        sessionId: 'sess-current',
        sessionTitle: '当前会话',
        state: 'anchored',
        anchor: {
          sessionId: 'sess-current',
          nodeId: 'n-special',
          seq: 10,
          reachable: true,
        },
        messages: [
          {
            id: specialMsgId,
            nodeId: 'n-special',
            seq: 10,
            role: 'assistant',
            content: '带特殊 ID 的安全原话',
          },
        ],
      },
    });

    const { rerender, container } = render(
      <DeckDialog
        open
        item={item}
        onJumpToSource={onJumpToSource}
        onFollowUpSubmit={onFollowUpSubmit}
        onClose={vi.fn()}
      />,
    );

    // Same-session reachable substantive activity is clickable and safely highlights special-char message ID without DOMException
    const specialBtn = screen.getByTestId('deck-activity-act-special');
    expect(specialBtn).toHaveAttribute('role', 'button');
    expect(specialBtn).toHaveAttribute('data-activity-anchored', 'true');
    await user.click(specialBtn);
    const specialMsgEl = screen.getByTestId(
      `deck-transcript-msg-${specialMsgId}`,
    );
    expect(specialMsgEl).toHaveAttribute('data-source-hit', 'true');

    // Unreachable and cross-session activities must NOT render as clickable controls
    expect(
      screen.getByTestId('deck-activity-act-unreachable'),
    ).not.toHaveAttribute('role', 'button');
    expect(screen.getByTestId('deck-activity-act-unreachable')).toHaveAttribute(
      'data-activity-anchored',
      'false',
    );
    expect(
      screen.getByTestId('deck-activity-act-cross-session'),
    ).not.toHaveAttribute('role', 'button');
    expect(
      screen.getByTestId('deck-activity-act-cross-session'),
    ).toHaveAttribute('data-activity-anchored', 'false');

    // Foreign-session anchor passed directly on excerpt must be ignored (no mis-highlight & null anchor on jump)
    rerender(
      <DeckDialog
        open
        item={createSampleItem({
          id: 'item-foreign-anchor',
          sourceExcerpt: {
            sessionId: 'sess-current',
            sessionTitle: '当前会话',
            state: 'anchored',
            anchor: {
              sessionId: 'sess-foreign',
              nodeId: 'n-special',
              seq: 10,
              reachable: true,
            },
            messages: [
              {
                id: specialMsgId,
                nodeId: 'n-special',
                seq: 10,
                role: 'assistant',
                content: '不应被跨会话锚点标框',
              },
            ],
          },
        })}
        onJumpToSource={onJumpToSource}
        onClose={vi.fn()}
      />,
    );
    expect(
      screen.getByTestId(`deck-transcript-msg-${specialMsgId}`),
    ).toHaveAttribute('data-source-anchored', 'false');
    await user.click(screen.getByTestId('deck-jump-to-source-btn'));
    expect(onJumpToSource).toHaveBeenCalledWith('sess-current', null);

    // Restore running item to check IME Enter guard
    rerender(
      <DeckDialog
        open
        item={item}
        onJumpToSource={onJumpToSource}
        onFollowUpSubmit={onFollowUpSubmit}
        onClose={vi.fn()}
      />,
    );

    // IME keyCode 229 / Process on Enter must NOT submit follow-up
    const followUpInput = screen.getByTestId('deck-followup-input');
    await user.type(followUpInput, '组词中');
    fireEvent.keyDown(followUpInput, { key: 'Enter', keyCode: 229 });
    fireEvent.keyDown(followUpInput, { key: 'Process', keyCode: 229 });
    expect(onFollowUpSubmit).not.toHaveBeenCalled();

    // 409 conflict border switches to neutral (not amber waiting border)
    const conflictItem = createSampleItem({
      question: {
        askId: 'ask-409',
        prompt: '409 边框检查',
        options: [{ id: 'o1', label: 'A' }],
        submitPhase: 'conflict',
        conflictResolution: { answer: 'A' },
      },
    });
    rerender(<DeckDialog open item={conflictItem} onClose={vi.fn()} />);
    const zone = container.querySelector('[data-testid="deck-decision-zone"]');
    expect(zone).toHaveAttribute('data-conflict-resolved', 'true');
  });

  it('auto-focuses the Next button after single-select submission (click and 1-9 shortcut) even with autoFocusOnOpen=false so Enter advances directly, while respecting inert/menu guards', async () => {
    const user = userEvent.setup();

    function SingleSelectQueueHarness() {
      const [queue, setQueue] = useState<DeckItem[]>(() => [
        createSampleItem({
          id: 'item-q1',
          title: '第一件：12 月发布范围',
          question: {
            askId: 'ask-q1',
            prompt: '设置页方案放 12 月还是 1 月？',
            options: [
              { id: 'opt-jan', label: '挪到 1 月', recommended: true },
              { id: 'opt-dec', label: '仍放 12 月' },
            ],
            shortcutsEnabled: true,
          },
        }),
        createSampleItem({
          id: 'item-q2',
          title: '第二件：桌面打包目标',
          question: {
            askId: 'ask-q2',
            prompt: '今晚先打哪个平台？',
            options: [
              { id: 'opt-mac', label: 'macOS arm64', recommended: true },
              { id: 'opt-win', label: 'Windows x64' },
            ],
            shortcutsEnabled: true,
          },
        }),
        createSampleItem({
          id: 'item-q3',
          title: '第三件：连接器空态主标题',
          question: {
            askId: 'ask-q3',
            prompt: '确认使用默认标题？',
            options: [{ id: 'opt-confirm', label: '确认' }],
            shortcutsEnabled: true,
          },
        }),
      ]);
      const [currentIdx, setCurrentIdx] = useState(0);
      const [answeredIds, setAnsweredIds] = useState<string[]>([]);

      const currentItem = queue[currentIdx] ?? null;
      const nextItem = queue[currentIdx + 1] ?? null;
      const isAnswered = Boolean(
        currentItem && answeredIds.includes(currentItem.id),
      );

      return (
        <DeckDialog
          open
          presentation="contained"
          autoFocusOnOpen={false}
          item={currentItem}
          queueIndex={currentIdx + 1}
          queueTotal={queue.length}
          remainingNeedsYouCount={Math.max(
            0,
            queue.length - answeredIds.length - (isAnswered ? 0 : 1),
          )}
          nextItemPreview={
            nextItem ? { id: nextItem.id, title: nextItem.title } : null
          }
          answered={isAnswered}
          availableBots={SAMPLE_BOTS}
          onDecisionSubmit={(itemId, payload) => {
            setQueue((prev) =>
              prev.map((entry) =>
                entry.id !== itemId
                  ? entry
                  : {
                      ...entry,
                      status: 'in_progress',
                      question: entry.question
                        ? {
                            ...entry.question,
                            resolvedAnswer: payload.selectedOptionIds.join(','),
                          }
                        : null,
                    },
              ),
            );
            setAnsweredIds((prev) => [...prev, itemId]);
          }}
          onNextItem={() => {
            setCurrentIdx((prev) => prev + 1);
          }}
          onClose={vi.fn()}
        />
      );
    }

    const { unmount } = render(<SingleSelectQueueHarness />);

    // 1. Click single-select option on item 1 -> option unmounts, Next button receives focus immediately
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    expect(screen.getByTestId('deck-answered-receipt')).toBeInTheDocument();
    const nextButton1 = screen.getByTestId('deck-next-primary-btn');
    expect(nextButton1).toHaveTextContent('下一件：第二件：桌面打包目标');
    expect(document.activeElement).toBe(nextButton1);

    // Pressing Enter immediately advances to item 2
    await user.keyboard('{Enter}');
    expect(screen.getByTestId('deck-item-title')).toHaveTextContent(
      '第二件：桌面打包目标',
    );

    // 2. Press 1 shortcut on item 2 -> Next button receives focus immediately -> Enter advances to item 3
    await user.keyboard('1');
    expect(screen.getByTestId('deck-answered-receipt')).toBeInTheDocument();
    const nextButton2 = screen.getByTestId('deck-next-primary-btn');
    expect(nextButton2).toHaveTextContent('下一件：第三件：连接器空态主标题');
    expect(document.activeElement).toBe(nextButton2);

    await user.keyboard('{Enter}');
    expect(screen.getByTestId('deck-item-title')).toHaveTextContent(
      '第三件：连接器空态主标题',
    );
    unmount();

    // 3. Guard: when overflow menu or inert container is active, 409 convergence must NOT steal focus
    const pendingItem = createSampleItem({
      id: 'item-guarded',
      sourceExcerpt: { state: 'no_session', messages: [] },
    });
    const conflictItem = createSampleItem({
      id: 'item-guarded',
      sourceExcerpt: { state: 'no_session', messages: [] },
      question: {
        askId: 'ask-1',
        prompt: '设置页方案放 12 月还是 1 月？',
        options: [{ id: 'opt-jan', label: '挪到 1 月' }],
        submitPhase: 'conflict',
        conflictResolution: { answer: '挪到 1 月', decidedBy: '飞书' },
      },
    });

    const { rerender } = render(
      <div>
        <button type="button" data-testid="outside-focus-btn">
          Outside
        </button>
        <div inert>
          <DeckDialog
            open
            autoFocusOnOpen={false}
            item={pendingItem}
            nextItemPreview={{ id: 'item-next', title: '下一项' }}
            onClose={vi.fn()}
          />
        </div>
      </div>,
    );
    const outsideBtn = screen.getByTestId('outside-focus-btn');
    act(() => {
      outsideBtn.focus();
    });
    rerender(
      <div>
        <button type="button" data-testid="outside-focus-btn">
          Outside
        </button>
        <div inert>
          <DeckDialog
            open
            autoFocusOnOpen={false}
            item={conflictItem}
            nextItemPreview={{ id: 'item-next', title: '下一项' }}
            onClose={vi.fn()}
          />
        </div>
      </div>,
    );
    expect(document.activeElement).toBe(outsideBtn);

    // Guard when inline overflow panel is open
    rerender(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={pendingItem}
        availableBots={SAMPLE_BOTS}
        nextItemPreview={{ id: 'item-next', title: '下一项' }}
        onClose={vi.fn()}
      />,
    );
    await user.click(screen.getByTestId('deck-overflow-trigger'));
    await user.click(screen.getByTestId('deck-overflow-force-complete'));
    const reasonInput = screen.getByTestId('deck-inline-reason-input');
    await user.click(reasonInput);
    expect(document.activeElement).toBe(reasonInput);

    rerender(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={conflictItem}
        availableBots={SAMPLE_BOTS}
        nextItemPreview={{ id: 'item-next', title: '下一项' }}
        onClose={vi.fn()}
      />,
    );
    expect(document.activeElement).toBe(reasonInput);
  });

  it('lays out Needs You in zero-void natural flow with pinned queue footer, collapses 50 activities to latest 4 with card-switch reset & focus hygiene, and renders safe Markdown with early-anchor highlighting', async () => {
    const user = userEvent.setup();

    const makeFiftyActivities = (
      prefix: string,
      sessionId: string,
    ): DeckItem['activities'] =>
      Array.from({ length: 50 }, (_, idx) => {
        const num = idx + 1;
        const isEarlyAnchored = num === 3;
        return {
          id: `${prefix}-${num}`,
          kind: isEarlyAnchored ? 'comment' : 'system',
          authorKind: isEarlyAnchored ? 'bot' : 'system',
          authorBotId: isEarlyAnchored ? 'bot-lead' : null,
          authorName: isEarlyAnchored ? 'Lead' : 'System',
          text: isEarlyAnchored
            ? `Early anchored milestone ${num}`
            : `Timeline checkpoint ${num}`,
          timestampLabel: `10:${String(num % 60).padStart(2, '0')}`,
          source: isEarlyAnchored
            ? {
                sessionId,
                nodeId: 'n-early-md',
                seq: 3,
                runId: 'run-md-early',
                reachable: true,
              }
            : null,
        };
      });

    const markdownContent = [
      '#### Deep Audit Summary',
      'Check **writer lock** and `os.Root` under #release-0.9 plus cmd | grep ok.',
      '',
      '| Target | Status |',
      '| :--- | ---: |',
      '| `macOS` | **Pass** |',
      '',
      '```go',
      'func Ready() bool { return true }',
      '```',
      '',
      '> Quoted note for <script>alert(1)</script>',
      '- Item alpha',
    ].join('\n');

    const longItemA = createSampleItem({
      id: 'item-long-a',
      title: 'Long Activity Card A',
      activities: makeFiftyActivities('a', 'sess-md'),
      sourceExcerpt: {
        sessionId: 'sess-md',
        sessionTitle: 'Architecture review',
        state: 'anchored',
        anchor: {
          sessionId: 'sess-md',
          nodeId: 'n-latest-md',
          seq: 50,
          runId: 'run-md-latest',
          reachable: true,
        },
        messages: [
          {
            id: 'msg-early-md',
            nodeId: 'n-early-md',
            seq: 3,
            runId: 'run-md-early',
            role: 'assistant',
            content: markdownContent,
          },
          {
            id: 'msg-latest-md',
            nodeId: 'n-latest-md',
            seq: 50,
            runId: 'run-md-latest',
            role: 'assistant',
            content: 'Latest summary **ready**.',
          },
        ],
      },
    });

    const longItemB = createSampleItem({
      id: 'item-long-b',
      title: 'Long Activity Card B',
      activities: makeFiftyActivities('b', 'sess-md'),
      sourceExcerpt: longItemA.sourceExcerpt,
    });

    const { rerender } = render(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={longItemA}
        remainingNeedsYouCount={2}
        onClose={vi.fn()}
      />,
    );

    // 1. Zero-void natural flow: Needs You decision card sits right at top of scroll body above activity rail,
    // while queue footer sits in deck-left-pinned-bottom
    const scrollBody = screen.getByTestId('deck-left-scroll-body');
    const pinnedBottom = screen.getByTestId('deck-left-pinned-bottom');
    const activityList = screen.getByTestId('deck-activity-list');
    const decisionZone = screen.getByTestId('deck-decision-zone');
    const footer = screen.getByTestId('deck-footer');

    expect(scrollBody.contains(decisionZone)).toBe(true);
    expect(scrollBody.contains(activityList)).toBe(true);
    expect(scrollBody.contains(footer)).toBe(false);
    expect(pinnedBottom.contains(footer)).toBe(true);

    // 2. Default collapsed state: only latest 4 of 50 activities rendered + toggle showing 46 hidden
    expect(
      activityList.querySelectorAll('[data-testid^="deck-activity-a-"]'),
    ).toHaveLength(4);
    expect(screen.queryByTestId('deck-activity-a-3')).toBeNull();
    expect(screen.getByTestId('deck-activity-a-47')).toBeInTheDocument();
    expect(screen.getByTestId('deck-activity-a-50')).toBeInTheDocument();

    const toggleBtn = screen.getByTestId('deck-activity-expand-toggle');
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
    expect(toggleBtn).toHaveTextContent('展开更早 46 条动态');

    // 3. Expand all 50 activities -> focus stays on toggle button (never lost to document.body)
    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'true');
    expect(toggleBtn).toHaveTextContent('收起更早动态');
    expect(document.activeElement).toBe(toggleBtn);
    expect(
      activityList.querySelectorAll('[data-testid^="deck-activity-a-"]'),
    ).toHaveLength(50);

    // 4. Clicking an earlier anchored activity highlights the matching right-pane Markdown message
    const earlyActivityBtn = screen.getByTestId('deck-activity-a-3');
    expect(earlyActivityBtn).toHaveAttribute('role', 'button');
    expect(earlyActivityBtn).toHaveAttribute('data-activity-anchored', 'true');
    await user.click(earlyActivityBtn);
    const earlyMsg = screen.getByTestId('deck-transcript-msg-msg-early-md');
    expect(earlyMsg).toHaveAttribute('data-source-anchored', 'true');
    expect(earlyMsg).toHaveAttribute('data-source-hit', 'true');
    expect(earlyMsg).toHaveClass('ello-source-hit');

    // 5. Right-pane safe Markdown assertions (headings, bold, inline code, fenced code, table, quote, list, #tag, plain |, zero raw HTML)
    expect(earlyMsg.querySelector('[data-md-heading="4"]')).toHaveTextContent(
      'Deep Audit Summary',
    );
    expect(earlyMsg.querySelector('strong')).toHaveTextContent('writer lock');
    expect(earlyMsg.querySelector('pre code')).toHaveTextContent(
      'func Ready() bool { return true }',
    );
    expect(earlyMsg.querySelector('table thead th')).toHaveTextContent(
      'Target',
    );
    expect(earlyMsg.querySelector('table tbody td')).toHaveTextContent('macOS');
    expect(earlyMsg.querySelector('blockquote')).toHaveTextContent(
      'Quoted note for <script>alert(1)</script>',
    );
    expect(earlyMsg.querySelector('script')).toBeNull();
    expect(earlyMsg.querySelector('ul li')).toHaveTextContent('Item alpha');
    expect(earlyMsg.textContent).toContain('#release-0.9');
    expect(earlyMsg.textContent).toContain('cmd | grep ok');

    // 6. Collapse back retains focus on toggle button
    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
    expect(document.activeElement).toBe(toggleBtn);
    expect(
      activityList.querySelectorAll('[data-testid^="deck-activity-a-"]'),
    ).toHaveLength(4);

    // 7. Expand Card A then switch to Card B -> Card B auto-resets to collapsed (4 visible)
    await user.click(toggleBtn);
    expect(
      activityList.querySelectorAll('[data-testid^="deck-activity-a-"]'),
    ).toHaveLength(50);

    rerender(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={longItemB}
        remainingNeedsYouCount={1}
        onClose={vi.fn()}
      />,
    );
    const resetList = screen.getByTestId('deck-activity-list');
    expect(
      resetList.querySelectorAll('[data-testid^="deck-activity-b-"]'),
    ).toHaveLength(4);
    expect(screen.getByTestId('deck-activity-expand-toggle')).toHaveAttribute(
      'aria-expanded',
      'false',
    );

    // 8. Non-needs_you follow-up zone also stays pinned outside deck-left-scroll-body
    rerender(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={{ ...longItemB, status: 'in_progress', question: null }}
        onClose={vi.fn()}
      />,
    );
    const followUpZone = screen.getByTestId('deck-followup-zone');
    expect(
      screen.getByTestId('deck-left-scroll-body').contains(followUpZone),
    ).toBe(false);
    expect(
      screen.getByTestId('deck-left-pinned-bottom').contains(followUpZone),
    ).toBe(true);
  });

  it('renders English locale cleanly for 50-activity collapse toggle and Markdown transcript with zero leaked Chinese', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('en');

    const enActivities: DeckItem['activities'] = Array.from(
      { length: 50 },
      (_, idx) => ({
        id: `en-act-${idx + 1}`,
        kind: 'system',
        authorKind: 'system',
        authorName: 'System',
        text: `Checkpoint ${idx + 1}`,
        timestampLabel: `11:${String(idx % 60).padStart(2, '0')}`,
        source: null,
      }),
    );

    const enLongItem = createSampleItem({
      id: 'item-long-en',
      title: 'English long activity task',
      doneMeans: 'Confirm pinned decision bar and safe Markdown',
      waitLabel: '52m',
      bot: { id: 'bot-lead', name: 'Lead', avatar: 'preset:lead' },
      sessionTitle: 'Architecture review',
      attachments: [
        { id: 'att-en-1', name: 'PR #418', kind: 'pr', statusLabel: 'Merged' },
      ],
      activities: enActivities,
      question: {
        askId: 'ask-en-long',
        prompt: 'Ship 20% canary tonight?',
        options: [
          { id: 'yes', label: 'Start 20% canary', recommended: true },
          { id: 'no', label: 'Hold overnight' },
        ],
      },
      sourceExcerpt: {
        sessionId: 'sess-en-md',
        sessionTitle: 'Architecture review',
        state: 'anchored',
        anchor: {
          sessionId: 'sess-en-md',
          nodeId: 'n-en-md',
          seq: 1,
          runId: 'run-en-md',
          reachable: true,
        },
        messages: [
          {
            id: 'msg-en-md',
            nodeId: 'n-en-md',
            seq: 1,
            runId: 'run-en-md',
            role: 'assistant',
            content: [
              '#### Release Readiness',
              'Verified **writer lock** and `os.Root` under #release-0.9.',
              '',
              '| Check | Result |',
              '| :--- | ---: |',
              '| Race suite | **Pass** |',
            ].join('\n'),
          },
        ],
      },
    });

    const { container } = render(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={enLongItem}
        remainingNeedsYouCount={1}
        onClose={vi.fn()}
      />,
    );

    const enToggle = screen.getByTestId('deck-activity-expand-toggle');
    expect(enToggle).toHaveTextContent('Show 46 earlier updates');
    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    await user.click(enToggle);
    expect(enToggle).toHaveTextContent('Show fewer updates');
    expect(document.activeElement).toBe(enToggle);
    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('resets scrollTop on card switch, omits tbody on header-only tables, renders nested code in bold, flips anchored surface colors, and toggles bottom scroll fade', () => {
    const itemA = createSampleItem({
      id: 'item-scroll-a',
      title: 'Card A',
      sourceExcerpt: {
        sessionId: 'sess-polish',
        sessionTitle: 'Polish check',
        state: 'anchored',
        anchor: {
          sessionId: 'sess-polish',
          nodeId: 'n-anchored',
          seq: 2,
          runId: 'run-p',
          reachable: true,
        },
        messages: [
          {
            id: 'm-unanchored',
            nodeId: 'n-unanchored',
            seq: 1,
            role: 'assistant',
            content: [
              'Run **check `go test` and `a ** b` now**.',
              '',
              '| Header Only A | Header Only B |',
              '| :--- | ---: |',
              '',
              '```ts',
              'const x = 1;',
              '```',
            ].join('\n'),
          },
          {
            id: 'm-anchored',
            nodeId: 'n-anchored',
            seq: 2,
            runId: 'run-p',
            role: 'assistant',
            content: [
              '```go',
              'fmt.Println("anchored")',
              '```',
              '',
              '| K | V |',
              '| --- | --- |',
              '| ok | true |',
            ].join('\n'),
          },
        ],
      },
    });
    const itemB = createSampleItem({
      id: 'item-scroll-b',
      title: 'Card B',
      sourceExcerpt: itemA.sourceExcerpt,
    });

    const { rerender } = render(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={itemA}
        onClose={vi.fn()}
      />,
    );

    // 1. Nested inline code inside bold renders <strong> containing <code> without raw backticks
    const unanchoredMsg = screen.getByTestId(
      'deck-transcript-msg-m-unanchored',
    );
    const strongEl = unanchoredMsg.querySelector('strong');
    expect(strongEl).not.toBeNull();
    expect(strongEl?.textContent).toBe('check go test and a ** b now');
    expect(
      Array.from(strongEl?.querySelectorAll('code') ?? []).map(
        (el) => el.textContent,
      ),
    ).toEqual(['go test', 'a ** b']);

    // 2. Header-only table omits empty <tbody> and drops bottom border on header row
    const headerOnlyTable = unanchoredMsg.querySelector('table');
    expect(headerOnlyTable?.querySelector('tbody')).toBeNull();
    expect(headerOnlyTable?.querySelector('thead tr')?.className).not.toContain(
      'border-b',
    );

    // 3. Anchored vs unanchored code block & table invert surface background cleanly
    const unanchoredCode = unanchoredMsg.querySelector(
      '[data-testid="deck-md-code-block"]',
    );
    expect(unanchoredCode).toHaveAttribute('data-md-surface', 'inset');
    expect(unanchoredCode?.className).toContain('bg-paper');

    const anchoredMsg = screen.getByTestId('deck-transcript-msg-m-anchored');
    const anchoredCode = anchoredMsg.querySelector(
      '[data-testid="deck-md-code-block"]',
    );
    const anchoredTableWrap = anchoredMsg.querySelector(
      '[data-testid="deck-md-table-wrap"]',
    );
    expect(anchoredCode).toHaveAttribute('data-md-surface', 'paper');
    expect(anchoredCode?.className).toContain('bg-paper-inset');
    expect(anchoredTableWrap).toHaveAttribute('data-md-surface', 'paper');
    expect(anchoredTableWrap?.className).toContain('bg-paper-inset');

    // 4. Scroll fade appears when bottom overflow > 2 and hides at bottom
    const scrollBody = screen.getByTestId('deck-left-scroll-body');
    Object.defineProperty(scrollBody, 'scrollHeight', {
      configurable: true,
      value: 500,
    });
    Object.defineProperty(scrollBody, 'clientHeight', {
      configurable: true,
      value: 200,
    });
    scrollBody.scrollTop = 120;
    fireEvent.scroll(scrollBody);
    expect(screen.getByTestId('deck-left-scroll-fade')).toBeInTheDocument();

    scrollBody.scrollTop = 300;
    fireEvent.scroll(scrollBody);
    expect(screen.queryByTestId('deck-left-scroll-fade')).toBeNull();

    // 5. Card switch resets scrollTop = 0 on left scroll container
    scrollBody.scrollTop = 180;
    rerender(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={itemB}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByTestId('deck-left-scroll-body').scrollTop).toBe(0);
  });

  it('supports image paste and file drop in DeckDialog follow-up input without intercepting plain text paste', () => {
    const onAddFollowUpFiles = vi.fn();

    const runningItem = createSampleItem({
      id: 'item-paste-check',
      title: '校验贴图与拖拽上传',
      status: 'in_progress',
      question: null,
    });

    render(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={runningItem}
        queueIndex={1}
        queueTotal={1}
        onAddFollowUpFiles={onAddFollowUpFiles}
        onClose={vi.fn()}
      />,
    );

    // Single-item queue hides redundant 1 / 1 counter pill
    expect(screen.queryByTestId('deck-queue-counter')).toBeNull();

    // 1. Follow-up input ignores plain text paste (does not preventDefault)
    const input = screen.getByTestId('deck-followup-input');
    const plainPaste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(plainPaste, 'clipboardData', {
      value: {
        files: [],
        items: [{ kind: 'string', getAsFile: () => null }],
        types: ['text/plain'],
      },
    });
    fireEvent(input, plainPaste);
    expect(plainPaste.defaultPrevented).toBe(false);
    expect(onAddFollowUpFiles).not.toHaveBeenCalled();

    // 2. Follow-up input pastes screenshot image via clipboardData.items
    const screenshot = new File([new Uint8Array([137, 80, 78, 71])], '', {
      type: 'image/png',
    });
    const imagePaste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(imagePaste, 'clipboardData', {
      value: {
        files: [],
        items: [{ kind: 'file', getAsFile: () => screenshot }],
        types: ['Files'],
      },
    });
    fireEvent(input, imagePaste);
    expect(imagePaste.defaultPrevented).toBe(true);
    expect(onAddFollowUpFiles).toHaveBeenCalledTimes(1);
    expect(onAddFollowUpFiles.mock.calls[0]?.[0]).toBe('item-paste-check');
    const pastedArg = onAddFollowUpFiles.mock.calls[0]?.[1] as
      File[] | undefined;
    expect(pastedArg?.[0]?.name).toMatch(/^pasted-image-\d+\.png$/);

    // 3. Follow-up dropzone accepts dropped files
    const dropzone = screen.getByTestId('deck-followup-dropzone');
    const dropped = new File(['notes'], 'trace.png', { type: 'image/png' });
    const dt = {
      files: [dropped],
      items: [{ kind: 'file', getAsFile: () => dropped }],
      types: ['Files'],
      dropEffect: 'none',
    };
    fireEvent.dragOver(dropzone, { dataTransfer: dt });
    expect(dropzone).toHaveAttribute('data-drag-over', 'true');
    fireEvent.drop(dropzone, { dataTransfer: dt });
    expect(dropzone).not.toHaveAttribute('data-drag-over');
    expect(onAddFollowUpFiles).toHaveBeenCalledTimes(2);
  });

  it('renders continuous rail with folded answered asks, +N resource chip overflow popover, and clickable right-pane needs_you_anchor & process summaries', async () => {
    const user = userEvent.setup();
    const manyAttachments = Array.from({ length: 10 }, (_, idx) => ({
      id: `att-extra-${idx + 1}`,
      name: `artifact-${idx + 1}.ts`,
      kind: 'file' as const,
    }));

    const flatItem = createSampleItem({
      id: 'item-flat-rail',
      attachments: manyAttachments,
      activities: [
        {
          id: 'act-folded-ask',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-lead',
          authorAvatar: 'preset:lead',
          authorName: '主控',
          text: '已确认先打 macOS 签名包',
          foldedAskQuestion: '先打哪个平台的签名包？',
          foldedAnswerText: '先打 macOS arm64，Windows 明早补齐。',
          timestampLabel: '10:15',
          cardTone: 'quiet',
          source: {
            sessionId: 'sess-1',
            nodeId: 'n-2',
            seq: 2,
            runId: 'run-1',
            reachable: true,
          },
        },
      ],
      sourceExcerpt: {
        sessionId: 'sess-1',
        sessionTitle: '主对话',
        state: 'anchored',
        anchor: {
          sessionId: 'sess-1',
          nodeId: 'n-2',
          seq: 2,
          runId: 'run-1',
          reachable: true,
        },
        messages: [
          {
            id: 'm-proc',
            nodeId: 'n-proc',
            seq: 1,
            runId: 'run-1',
            role: 'process',
            content: '已思考 · 读取了 2 个文件',
            processDetails: ['read_file', 'grep'],
          },
          {
            id: 'm-2',
            nodeId: 'n-2',
            seq: 2,
            runId: 'run-1',
            role: 'assistant',
            content: '建议先打 macOS arm64 签名包。',
          },
          {
            id: 'm-ny',
            nodeId: 'n-ny',
            seq: 3,
            runId: 'run-1',
            role: 'needs_you_anchor',
            content: '设置页方案放 12 月还是 1 月？',
            timestampLabel: '11:40',
          },
        ],
      },
    });

    render(
      <DeckDialog
        open
        autoFocusOnOpen={false}
        item={flatItem}
        onClose={vi.fn()}
      />,
    );

    // Continuous vertical rail & folded historical ask collapsed by default
    expect(screen.getByTestId('deck-activity-rail')).toBeInTheDocument();
    expect(
      screen.queryByTestId('deck-activity-folded-body-act-folded-ask'),
    ).toBeNull();
    const foldToggle = screen.getByTestId(
      'deck-activity-folded-toggle-act-folded-ask',
    );
    expect(foldToggle).toHaveAttribute('aria-expanded', 'false');
    await user.click(foldToggle);
    expect(foldToggle).toHaveAttribute('aria-expanded', 'true');
    expect(
      screen.getByTestId('deck-activity-folded-body-act-folded-ask'),
    ).toHaveTextContent('先打 macOS arm64，Windows 明早补齐。');

    // Resource chips > 8 collapse into +2 overflow popover
    const overflowTrigger = screen.getByTestId('deck-links-overflow-trigger');
    expect(overflowTrigger).toHaveTextContent('+2');
    await user.click(overflowTrigger);
    expect(
      await screen.findByTestId('deck-links-overflow-popover'),
    ).toHaveTextContent('artifact-10.ts');
    await user.keyboard('{Escape}');

    // Collapsible right-pane process summary expands tool details
    const procBtn = screen.getByTestId('deck-transcript-process-m-proc');
    expect(procBtn).toHaveAttribute('aria-expanded', 'false');
    await user.click(procBtn);
    expect(procBtn).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('read_file')).toBeInTheDocument();

    // Clicking right-pane needs_you_anchor focuses left-pane decision zone
    await user.click(
      screen.getByTestId('deck-transcript-needs-you-anchor-m-ny'),
    );
    expect(
      screen.getByTestId('deck-decision-zone').contains(document.activeElement),
    ).toBe(true);
  });
});
