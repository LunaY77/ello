import { act, fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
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
    subtasks: [
      {
        id: 'sub-1',
        title: '连接器拆分',
        status: 'in_progress',
        ownerBotName: '@后端',
        targetItemId: 'item-sub-1',
      },
    ],
    dependencies: [
      {
        id: 'dep-1',
        title: 'C1 原话锚点迁移',
        status: 'done',
        relation: 'blocked_by',
        targetItemId: 'item-dep-1',
      },
    ],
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
        text: '建议把设置页改版挪到 1 月。',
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
      prompt: '设置页改版放 12 月还是 1 月？',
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

describe('Redesign/05-Deck DeckDialog', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
  });

  it('reuses DecisionInputBlock, strips @ from Bot names, supports clicking subtasks/dependencies, and highlights anchored transcript on activity click', async () => {
    const user = userEvent.setup();
    const onDecisionSubmit = vi.fn();
    const onSelectItem = vi.fn();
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
        onSelectItem={onSelectItem}
        onJumpToSource={onJumpToSource}
        onLoadEarlierTranscript={onLoadEarlier}
        onLoadLaterTranscript={onLoadLater}
        onClose={vi.fn()}
      />,
    );

    // Pure Bot display name (zero leading '@')
    expect(screen.getByTestId('deck-bot-name')).toHaveTextContent('主控');
    expect(screen.getByTestId('deck-bot-name').textContent).not.toContain('@');
    expect(screen.getByTestId('deck-queue-counter')).toHaveTextContent('1 / 3');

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

    // Clicking subtask & dependency invokes onSelectItem
    await user.click(screen.getByTestId('deck-subtask-sub-1'));
    expect(onSelectItem).toHaveBeenCalledWith('item-sub-1');
    await user.click(screen.getByTestId('deck-dependency-dep-1'));
    expect(onSelectItem).toHaveBeenCalledWith('item-dep-1');

    // Anchored activity is a clickable button; non-anchored system activity is a static div
    const anchoredActivity = screen.getByTestId('deck-activity-act-anchored');
    const systemActivity = screen.getByTestId('deck-activity-act-system');
    expect(anchoredActivity.tagName).toBe('BUTTON');
    expect(systemActivity.tagName).toBe('DIV');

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

    // Switch back to Item A: Item A draft is intact and unpolluted by B
    rerender(<DeckDialog open item={itemA} onClose={onClose} />);
    const restoredInputA = screen.getByTestId('decision-reply-input');
    expect(restoredInputA).toHaveValue('保留的草稿 A');

    // Because input stayed focused across rerender and Item A has an unsaved draft,
    // 1st Esc blurs it while preserving draft; 2nd Esc closes Deck cleanly.
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    expect(restoredInputA).not.toHaveFocus();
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

    const submitBtn = screen.getByTestId('decision-submit-btn');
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
      subtasks: [
        {
          id: 'sub-en',
          title: 'Split connectors',
          status: 'in_progress',
          ownerBotName: 'Backend',
        },
      ],
      dependencies: [
        {
          id: 'dep-en',
          title: 'Source anchor schema',
          status: 'done',
          relation: 'blocked_by',
        },
      ],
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
});
