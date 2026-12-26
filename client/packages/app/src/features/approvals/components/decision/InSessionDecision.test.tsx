import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  DecisionInputBlock,
  InSessionDecisionCard,
  LiveDecisionCard,
  ScrolledAwayDecisionPill,
  SessionTasksBar,
  type DecisionAttachment,
  type DecisionOption,
  type SessionTaskEntry,
} from './index';

import type { InboxItem } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const SAMPLE_OPTIONS: readonly DecisionOption[] = [
  {
    id: 'opt-jan',
    label: '挪到 1 月，12 月先发连接器拆分',
    recommended: true,
  },
  {
    id: 'opt-dec',
    label: '仍放 12 月，接受多两天合并成本',
  },
];

describe('Approvals/InSessionDecision', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('supports single-select click, recommended badge, and 1–9 keyboard shortcuts when enabled', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();

    render(
      <InSessionDecisionCard
        question="设置页改版放 12 月还是 1 月？"
        taskTitle="12 月发布范围"
        waitLabel="40 分钟"
        options={SAMPLE_OPTIONS}
        shortcutsEnabled
        onSubmit={onSubmit}
      />,
    );

    expect(screen.getByTestId('decision-card-status')).toHaveTextContent(
      '等你处理',
    );
    expect(screen.getByTestId('decision-card-task-chip')).toHaveTextContent(
      '12 月发布范围',
    );
    expect(screen.getByTestId('decision-option-kbd-1')).toHaveTextContent('1');
    expect(screen.getByTestId('decision-option-kbd-2')).toHaveTextContent('2');
    expect(
      screen.getByTestId('decision-option-recommended-opt-jan'),
    ).toHaveTextContent('推荐');

    // Focus inside reply input: typing "1" must NOT trigger option shortcut
    const input = screen.getByTestId('decision-reply-input');
    await user.click(input);
    await user.type(input, '1');
    expect(onSubmit).not.toHaveBeenCalled();

    // Blur input and press "2": triggers option 2 directly
    input.blur();
    await user.keyboard('2');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit).toHaveBeenLastCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-dec'],
      text: '1',
      attachments: [],
    });

    // Clicking option 1 directly submits option 1
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    expect(onSubmit).toHaveBeenCalledTimes(2);
    expect(onSubmit).toHaveBeenLastCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-jan'],
      text: '1',
      attachments: [],
    });
  });

  it('hides 1–9 keycaps and disables numeric shortcuts when pending command approval disables shortcuts or .security-surface is visible', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();

    const { rerender } = render(
      <InSessionDecisionCard
        question="发布后是否同步向团队飞书群发更新公告？"
        options={SAMPLE_OPTIONS}
        shortcutsEnabled={false}
        onSubmit={onSubmit}
      />,
    );

    expect(screen.queryByTestId('decision-option-kbd-1')).toBeNull();
    expect(screen.queryByTestId('decision-option-kbd-2')).toBeNull();

    await user.keyboard('1');
    await user.keyboard('2');
    expect(onSubmit).not.toHaveBeenCalled();

    // Explicit pointer click still works
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit).toHaveBeenCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-jan'],
      text: '',
      attachments: [],
    });

    // Defense-in-depth: even if shortcutsEnabled is true, visible .security-surface blocks 1–9 keyboard shortcuts
    onSubmit.mockClear();
    rerender(
      <div>
        <section className="security-surface" data-security-surface="true">
          Command approval
        </section>
        <InSessionDecisionCard
          question="发布后是否同步向团队飞书群发更新公告？"
          options={SAMPLE_OPTIONS}
          shortcutsEnabled
          onSubmit={onSubmit}
        />
      </div>,
    );
    await user.keyboard('1');
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('supports multi-select checkboxes, confirm button count, and optional note without numeric keycaps', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const targets: DecisionOption[] = [
      { id: 'mac', label: 'macOS (Apple Silicon)', recommended: true },
      { id: 'win', label: 'Windows (x64)' },
      { id: 'lin', label: 'Linux (AppImage)' },
    ];

    render(
      <DecisionInputBlock
        options={targets}
        multiSelect
        shortcutsEnabled
        onSubmit={onSubmit}
      />,
    );

    // Multi-select never shows 1–9 keycaps
    expect(screen.queryByTestId('decision-option-kbd-1')).toBeNull();
    const submitBtn = screen.getByTestId('decision-submit-btn');
    expect(submitBtn).toBeDisabled();

    await user.click(screen.getByTestId('decision-option-mac'));
    await user.click(screen.getByTestId('decision-option-win'));
    expect(screen.getByTestId('decision-option-mac')).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(submitBtn).toBeEnabled();
    expect(submitBtn).toHaveTextContent('确认选择 (2)');

    await user.type(screen.getByTestId('decision-reply-input'), '今晚打预发包');
    await user.click(submitBtn);

    expect(onSubmit).toHaveBeenCalledWith({
      mode: 'decide',
      selectedOptionIds: ['mac', 'win'],
      text: '今晚打预发包',
      attachments: [],
    });
  });

  it('handles free-input autoFocus, note-only mode without deciding, and guards option clicks in note mode', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();

    const { rerender } = render(
      <DecisionInputBlock options={[]} autoFocusInput onSubmit={onSubmit} />,
    );

    const input = screen.getByTestId('decision-reply-input');
    expect(screen.queryByTestId('decision-options-list')).toBeNull();
    expect(input).toHaveFocus();

    // Switch to Note only ("只补充")
    await user.click(screen.getByTestId('decision-mode-note'));
    expect(screen.getByTestId('decision-submit-btn')).toHaveTextContent(
      '添加补充',
    );

    await user.type(input, '先参考飞书重连策略{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit).toHaveBeenLastCalledWith({
      mode: 'note',
      selectedOptionIds: [],
      text: '先参考飞书重连策略',
      attachments: [],
    });

    // Re-render with options while still in note mode: clicking an option switches back to decide without silently submitting
    rerender(
      <DecisionInputBlock options={SAMPLE_OPTIONS} onSubmit={onSubmit} />,
    );
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('decision-mode-decide')).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(screen.getByTestId('decision-option-opt-jan')).toHaveAttribute(
      'data-selected',
      'true',
    );

    // Clicking the pre-selected single-select option again deselects it without submitting
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('decision-option-opt-jan')).toHaveAttribute(
      'data-selected',
      'false',
    );
  });

  it('blocks 1–9 shortcuts for isComposing, event.repeat, rich-text/ARIA targets, inert keep-alive containers, and foreground dialogs', () => {
    const onSubmit = vi.fn();

    const { rerender } = render(
      <div>
        <div contentEditable suppressContentEditableWarning>
          <span data-testid="rich-child">editor</span>
        </div>
        <div role="textbox" tabIndex={0} data-testid="aria-textbox" />
        <DecisionInputBlock
          options={SAMPLE_OPTIONS}
          shortcutsEnabled
          onSubmit={onSubmit}
        />
      </div>,
    );

    // IME composition & auto-repeat must be ignored
    fireEvent.keyDown(window, { key: '1', isComposing: true });
    fireEvent.keyDown(window, { key: '1', repeat: true });
    // Rich-text child and ARIA textbox must be ignored
    fireEvent.keyDown(screen.getByTestId('rich-child'), { key: '1' });
    fireEvent.keyDown(screen.getByTestId('aria-textbox'), { key: '2' });
    expect(onSubmit).not.toHaveBeenCalled();

    // Keep-alive inert container must block shortcuts
    rerender(
      <div inert>
        <DecisionInputBlock
          options={SAMPLE_OPTIONS}
          shortcutsEnabled
          onSubmit={onSubmit}
        />
      </div>,
    );
    fireEvent.keyDown(window, { key: '1' });
    expect(onSubmit).not.toHaveBeenCalled();

    // Foreground modal/dialog blocks underlying session card but allows DecisionInputBlock inside the dialog
    const underlyingSubmit = vi.fn();
    const deckSubmit = vi.fn();
    rerender(
      <div>
        <DecisionInputBlock
          options={SAMPLE_OPTIONS}
          shortcutsEnabled
          onSubmit={underlyingSubmit}
        />
        <div role="dialog" aria-modal="true" aria-label="Deck">
          <DecisionInputBlock
            options={SAMPLE_OPTIONS}
            shortcutsEnabled
            onSubmit={deckSubmit}
          />
        </div>
      </div>,
    );
    fireEvent.keyDown(window, { key: '1' });
    expect(underlyingSubmit).not.toHaveBeenCalled();
    expect(deckSubmit).toHaveBeenCalledTimes(1);
    expect(deckSubmit).toHaveBeenLastCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-jan'],
      text: '',
      attachments: [],
    });

    // Open Radix Popover on top blocks shortcuts as well
    deckSubmit.mockClear();
    rerender(
      <div>
        <DecisionInputBlock
          options={SAMPLE_OPTIONS}
          shortcutsEnabled
          onSubmit={deckSubmit}
        />
        <div data-radix-popper-content-wrapper="true">Popover menu</div>
      </div>,
    );
    fireEvent.keyDown(window, { key: '1' });
    expect(deckSubmit).not.toHaveBeenCalled();
  });

  it('retries with live edited payload after failure and clears quick-submit fallback across decisionId switches', async () => {
    const user = userEvent.setup();
    const failingOnce = vi
      .fn()
      .mockRejectedValueOnce(new Error('网络错误'))
      .mockResolvedValueOnce(undefined);

    const { rerender } = render(
      <DecisionInputBlock
        decisionId="dec-1"
        options={SAMPLE_OPTIONS}
        multiSelect
        defaultSelectedOptionIds={['opt-jan']}
        defaultDraftText="初版说明"
        onSubmit={failingOnce}
      />,
    );

    await user.click(screen.getByTestId('decision-submit-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('decision-submit-error')).toHaveTextContent(
        '网络错误',
      );
    });

    // User edits draft and checks second option before clicking Retry
    const input = screen.getByTestId('decision-reply-input');
    await user.clear(input);
    await user.type(input, '修订后的说明');
    await user.click(screen.getByTestId('decision-option-opt-dec'));
    await user.click(screen.getByTestId('decision-retry-btn'));

    await waitFor(() => {
      expect(failingOnce).toHaveBeenCalledTimes(2);
    });
    expect(failingOnce).toHaveBeenLastCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-jan', 'opt-dec'],
      text: '修订后的说明',
      attachments: [],
    });

    // Quick single-select failure with controlled empty selectedOptionIds:
    // Retry falls back on same decisionId, but NEVER leaks after switching decisionId in Deck.
    const onRetry = vi.fn();
    const quickFail = vi.fn().mockRejectedValue(new Error('503'));
    rerender(
      <DecisionInputBlock
        decisionId="dec-A"
        options={SAMPLE_OPTIONS}
        selectedOptionIds={[]}
        onSubmit={quickFail}
        onRetry={onRetry}
      />,
    );

    await user.click(screen.getByTestId('decision-option-opt-jan'));
    await waitFor(() => {
      expect(screen.getByTestId('decision-submit-error')).toBeInTheDocument();
    });

    // Same decisionId with empty live form falls back to failed quick-select payload
    await user.click(screen.getByTestId('decision-retry-btn'));
    expect(onRetry).toHaveBeenLastCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-jan'],
      text: '',
      attachments: [],
    });

    // Switch Deck to dec-B: Retry must NOT replay dec-A's opt-jan
    onRetry.mockClear();
    rerender(
      <DecisionInputBlock
        decisionId="dec-B"
        options={[
          { id: 'opt-b1', label: '新问题选项 1' },
          { id: 'opt-b2', label: '新问题选项 2' },
        ]}
        selectedOptionIds={[]}
        submitPhase="error"
        errorMessage="503"
        onRetry={onRetry}
      />,
    );

    await user.click(screen.getByTestId('decision-retry-btn'));
    expect(onRetry).toHaveBeenCalledWith({
      mode: 'decide',
      selectedOptionIds: [],
      text: '',
      attachments: [],
    });
  });

  it('allows attachment-only submission and uses free-input placeholder in decide mode without options', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const attachments: DecisionAttachment[] = [
      {
        id: 'att-only',
        name: 'approval-proof.pdf',
        kind: 'file',
        removable: true,
      },
    ];

    const { rerender } = render(
      <DecisionInputBlock
        options={[]}
        draftAttachments={attachments}
        onSubmit={onSubmit}
      />,
    );

    const input = screen.getByTestId('decision-reply-input');
    expect(input).toHaveAttribute('placeholder', '输入你的决定…');

    const submitBtn = screen.getByTestId('decision-submit-btn');
    expect(submitBtn).toBeEnabled();
    await user.click(submitBtn);

    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit).toHaveBeenCalledWith({
      mode: 'decide',
      selectedOptionIds: [],
      text: '',
      attachments,
    });

    act(() => {
      getPrefsActions().setLocale('en');
    });
    rerender(
      <DecisionInputBlock
        options={[]}
        draftAttachments={attachments}
        onSubmit={onSubmit}
      />,
    );
    expect(screen.getByTestId('decision-reply-input')).toHaveAttribute(
      'placeholder',
      'Type your decision…',
    );
  });

  it('supports draft attachments preview and removal', async () => {
    const user = userEvent.setup();
    const onRemove = vi.fn();
    const attachments: DecisionAttachment[] = [
      { id: 'a1', name: 'spec.md', kind: 'file', removable: true },
      { id: 'a2', name: 'PR #392', kind: 'pr', removable: true },
    ];

    render(
      <DecisionInputBlock
        options={[]}
        draftAttachments={attachments}
        onRemoveDraftAttachment={onRemove}
      />,
    );

    expect(
      screen.getByTestId('decision-draft-attachment-a1'),
    ).toHaveTextContent('spec.md');
    await user.click(screen.getByTestId('decision-remove-attachment-a1'));
    expect(onRemove).toHaveBeenCalledWith('a1');
  });

  it('preserves draft on error and retries, and converges seamlessly on 409 conflict without error styling', async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();

    const { rerender } = render(
      <InSessionDecisionCard
        question="是否立即推送热更新？"
        options={SAMPLE_OPTIONS}
        multiSelect
        defaultSelectedOptionIds={['opt-jan']}
        defaultDraftText="保留我的草稿文本"
        submitPhase="error"
        errorMessage="网络超时，请重试"
        onRetry={onRetry}
      />,
    );

    expect(screen.getByTestId('decision-submit-error')).toHaveTextContent(
      '网络超时，请重试',
    );
    expect(screen.getByTestId('decision-reply-input')).toHaveValue(
      '保留我的草稿文本',
    );
    expect(screen.getByTestId('decision-option-opt-jan')).toHaveAttribute(
      'aria-checked',
      'true',
    );

    await user.click(screen.getByTestId('decision-retry-btn'));
    expect(onRetry).toHaveBeenCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-jan'],
      text: '保留我的草稿文本',
      attachments: [],
    });

    // 409 Conflict: transitions seamlessly into converged receipt with remote answer
    rerender(
      <InSessionDecisionCard
        question="是否立即推送热更新？"
        options={SAMPLE_OPTIONS}
        submitPhase="conflict"
        conflictResolution={{
          answer: '挪到 1 月',
          decidedBy: '飞书',
        }}
        onOpenDeck={vi.fn()}
      />,
    );

    expect(screen.queryByTestId('decision-submit-error')).toBeNull();
    const receipt = screen.getByTestId('in-session-decision-receipt');
    expect(receipt).toHaveAttribute('data-decision-state', 'conflict');
    expect(receipt).toHaveTextContent('已由他端答复 (飞书)');
    expect(receipt).toHaveTextContent('挪到 1 月');
  });

  it('renders converged states (superseded/voided/mixed), detail button variant, and scrolled-away jump pill cleanly', async () => {
    const user = userEvent.setup();
    const onOpenDeck = vi.fn();
    const onOpenSuperseded = vi.fn();
    const onJump = vi.fn();

    render(
      <div>
        <InSessionDecisionCard
          question="是否合入本次方案 A 决策卡？"
          options={SAMPLE_OPTIONS}
          openDeckVariant="detail"
          onOpenDeck={onOpenDeck}
        />
        <InSessionDecisionCard
          question="已取代问题"
          state="superseded"
          supersededItems={[
            {
              id: 's1',
              question: '旧提问 A',
              state: 'superseded',
              workItemId: 'wi_1',
            },
            {
              id: 's2',
              question: '已作废旧提问 B',
              state: 'voided',
              workItemId: 'wi_1',
            },
          ]}
          onOpenSupersededItem={onOpenSuperseded}
        />
        <InSessionDecisionCard question="作废提问" state="voided" />
        <ScrolledAwayDecisionPill count={2} onJump={onJump} />
      </div>,
    );

    const openDetailBtn = screen.getByTestId('decision-card-open-deck');
    expect(openDetailBtn).toHaveTextContent('打开详情');
    await user.click(openDetailBtn);
    expect(onOpenDeck).toHaveBeenCalledTimes(1);

    // Mixed superseded + voided fold row never mislabels as Answered
    const supersededToggle = screen.getByTestId(
      'in-session-decision-superseded-toggle',
    );
    expect(supersededToggle).toHaveTextContent('2 条旧提问已取代或作废');
    expect(supersededToggle).not.toHaveTextContent('已答复');
    await user.click(supersededToggle);
    await user.click(screen.getByText('旧提问 A'));
    expect(onOpenSuperseded).toHaveBeenCalledWith({
      id: 's1',
      question: '旧提问 A',
      state: 'superseded',
      workItemId: 'wi_1',
    });

    expect(screen.getByTestId('in-session-decision-voided')).toHaveTextContent(
      '已作废 · 作废提问',
    );

    const pill = screen.getByTestId('scrolled-away-decision-pill');
    expect(pill).toHaveTextContent('2 条待你决定 · 跳回最近提问');
    await user.click(pill);
    expect(onJump).toHaveBeenCalledTimes(1);
  });

  it('hides SessionTasksBar when only a single needs_you task is shown inline, while rendering single background/completed tasks and multi-task lists', () => {
    const { rerender, container } = render(
      <SessionTasksBar
        tasks={[
          { id: 'only-needs', title: '唯一待决任务', status: 'needs_you' },
        ]}
      />,
    );
    expect(container).toBeEmptyDOMElement();

    // Explicitly opting out of inline decision card renders the single needs_you pill
    rerender(
      <SessionTasksBar
        tasks={[
          { id: 'only-needs', title: '唯一待决任务', status: 'needs_you' },
        ]}
        hasInlineDecisionCard={false}
      />,
    );
    expect(
      screen.getByTestId('session-task-pill-only-needs'),
    ).toBeInTheDocument();

    // Single background in_progress task still renders for quick Deck access
    rerender(
      <SessionTasksBar
        tasks={[
          { id: 'only-bg', title: '后台执行中任务', status: 'in_progress' },
        ]}
      />,
    );
    expect(screen.getByTestId('session-task-pill-only-bg')).toBeInTheDocument();

    // Single completed task still renders Completed trigger for quick Deck access
    rerender(
      <SessionTasksBar
        tasks={[{ id: 'only-done', title: '已完成任务', status: 'done' }]}
      />,
    );
    expect(
      screen.getByTestId('session-tasks-completed-trigger'),
    ).toBeInTheDocument();
  });

  it('truncates SessionTasksBar to 3 active pills with overflow and completed popovers, and returns null when empty', async () => {
    const user = userEvent.setup();
    const onSelectTask = vi.fn();

    const { rerender, container } = render(<SessionTasksBar tasks={[]} />);
    expect(container).toBeEmptyDOMElement();

    const tasks: SessionTaskEntry[] = [
      { id: 'w1', title: '等待任务 1', status: 'waiting', ageLabel: '5m' },
      {
        id: 'p1',
        title: '进行中任务 1',
        status: 'in_progress',
        ageLabel: '10m',
      },
      { id: 'n1', title: '待决定任务 1', status: 'needs_you', ageLabel: '40m' },
      { id: 'n2', title: '待决定任务 2', status: 'needs_you', ageLabel: '18m' },
      {
        id: 'p2',
        title: '进行中任务 2',
        status: 'in_progress',
        ageLabel: '7m',
      },
      { id: 'w2', title: '等待任务 2', status: 'waiting', ageLabel: '2m' },
      { id: 'd1', title: '已完成任务 1', status: 'done', ageLabel: '1h' },
      { id: 'c1', title: '已取消任务 2', status: 'cancelled', ageLabel: '2h' },
    ];

    rerender(<SessionTasksBar tasks={tasks} onSelectTask={onSelectTask} />);

    // First 3 pills prioritized: needs_you (n1, n2), then in_progress (p1)
    expect(screen.getByTestId('session-task-pill-n1')).toBeInTheDocument();
    expect(screen.getByTestId('session-task-pill-n2')).toBeInTheDocument();
    expect(screen.getByTestId('session-task-pill-p1')).toBeInTheDocument();
    expect(screen.queryByTestId('session-task-pill-p2')).toBeNull();
    expect(screen.queryByTestId('session-task-pill-w1')).toBeNull();

    // Overflow trigger shows remaining 3 active tasks
    const overflowTrigger = screen.getByTestId(
      'session-tasks-overflow-trigger',
    );
    expect(overflowTrigger).toHaveTextContent('还有 3 个');
    await user.click(overflowTrigger);
    const overflowItem = screen.getByTestId('session-task-overflow-item-w1');
    expect(overflowItem).toHaveAttribute('title', '等待任务 1');
    await user.click(overflowItem);
    expect(onSelectTask).toHaveBeenCalledWith(tasks[0]);

    // Completed trigger shows 2 completed/cancelled tasks
    const completedTrigger = screen.getByTestId(
      'session-tasks-completed-trigger',
    );
    expect(completedTrigger).toHaveTextContent('已完成 2');
    await user.click(completedTrigger);
    const completedItem = screen.getByTestId('session-task-completed-item-d1');
    expect(completedItem).toHaveAttribute('title', '已完成任务 1');
    await user.click(completedItem);
    expect(onSelectTask).toHaveBeenCalledWith(tasks[6]);
  });

  it('switches all labels cleanly between zh-CN and en without hardcoded Chinese leftovers', () => {
    getPrefsActions().setLocale('en');

    const tasks: SessionTaskEntry[] = [
      { id: 't1', title: 'Release scope', status: 'needs_you' },
      { id: 't2', title: 'Split connectors', status: 'in_progress' },
      { id: 't3', title: 'Update changelog', status: 'in_progress' },
      { id: 't4', title: 'Verify notarization', status: 'waiting' },
      { id: 'd1', title: 'Sync OpenAPI', status: 'done' },
    ];

    render(
      <div>
        <SessionTasksBar tasks={tasks} />
        <InSessionDecisionCard
          question="Ship settings overhaul in Dec or Jan?"
          taskTitle="Dec release"
          waitLabel="40m"
          options={[
            { id: 'a', label: 'Move to Jan', recommended: true },
            { id: 'b', label: 'Keep in Dec' },
          ]}
          multiSelect
          defaultSelectedOptionIds={['a', 'b']}
          onOpenDeck={vi.fn()}
        />
        <ScrolledAwayDecisionPill count={1} onJump={vi.fn()} />
      </div>,
    );

    expect(
      screen.getByTestId('session-tasks-overflow-trigger'),
    ).toHaveTextContent('+1 more');
    expect(
      screen.getByTestId('session-tasks-completed-trigger'),
    ).toHaveTextContent('Done 1');
    expect(screen.getByTestId('decision-card-status')).toHaveTextContent(
      'Needs you',
    );
    expect(screen.getByTestId('decision-card-open-deck')).toHaveTextContent(
      'Open in Deck',
    );
    expect(
      screen.getByTestId('decision-option-recommended-a'),
    ).toHaveTextContent('Recommended');
    expect(screen.getByTestId('decision-mode-decide')).toHaveTextContent(
      'Decide',
    );
    expect(screen.getByTestId('decision-mode-note')).toHaveTextContent(
      'Note only',
    );
    expect(screen.getByTestId('decision-submit-btn')).toHaveTextContent(
      'Confirm (2)',
    );
    expect(screen.getByTestId('scrolled-away-decision-pill')).toHaveTextContent(
      '1 waiting · Jump to question',
    );
  });

  it('does not smuggle a previously failed single-select option when the user switches to free-text submission', async () => {
    const user = userEvent.setup();
    const onSubmit = vi
      .fn()
      .mockRejectedValueOnce(new Error('503'))
      .mockResolvedValueOnce(undefined);

    render(
      <DecisionInputBlock
        decisionId="dec-single-sticky"
        options={SAMPLE_OPTIONS}
        onSubmit={onSubmit}
      />,
    );

    // 1. Quick single-select fails -> Retry would replay opt-jan, option shows temporary active highlight
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    await waitFor(() => {
      expect(screen.getByTestId('decision-submit-error')).toBeInTheDocument();
    });
    expect(screen.getByTestId('decision-option-opt-jan')).toHaveAttribute(
      'data-selected',
      'true',
    );

    // 2. User changes mind, types free-text decision, and hits Enter -> MUST NOT carry opt-jan
    const input = screen.getByTestId('decision-reply-input');
    await user.type(input, '直接改用自定义方案 C{Enter}');

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(2);
    });
    expect(onSubmit).toHaveBeenLastCalledWith({
      mode: 'decide',
      selectedOptionIds: [],
      text: '直接改用自定义方案 C',
      attachments: [],
    });
  });

  it('keeps attachment upload error isolated from form submit retry and arbitrates 1–9 shortcuts to the latest mounted card', async () => {
    const user = userEvent.setup();
    const onSubmitOld = vi.fn();
    const onSubmitNew = vi.fn();
    const onAddAttachment = vi.fn();

    render(
      <div>
        <DecisionInputBlock
          decisionId="dec-older"
          options={SAMPLE_OPTIONS}
          shortcutsEnabled
          attachmentError="附件上传失败（500）"
          onAddDraftAttachment={onAddAttachment}
          onSubmit={onSubmitOld}
        />
        <DecisionInputBlock
          decisionId="dec-newer"
          options={SAMPLE_OPTIONS}
          shortcutsEnabled
          onSubmit={onSubmitNew}
        />
      </div>,
    );

    // Upload error renders dedicated banner without form retry button
    expect(screen.getByTestId('decision-attachment-error')).toHaveTextContent(
      '附件上传失败（500）',
    );
    expect(screen.queryByTestId('decision-retry-btn')).toBeNull();
    await user.click(screen.getByTestId('decision-attachment-retry-btn'));
    expect(onAddAttachment).toHaveBeenCalledTimes(1);
    expect(onSubmitOld).not.toHaveBeenCalled();

    // Pressing "1" routes ONLY to the latest card, never the older mounted card
    await user.keyboard('1');
    expect(onSubmitOld).not.toHaveBeenCalled();
    expect(onSubmitNew).toHaveBeenCalledTimes(1);
    expect(onSubmitNew).toHaveBeenLastCalledWith({
      mode: 'decide',
      selectedOptionIds: ['opt-jan'],
      text: '',
      attachments: [],
    });
  });

  it('supports pasting images and dropping files in DecisionInputBlock without intercepting plain text paste', () => {
    const onAddFiles = vi.fn();
    render(
      <DecisionInputBlock
        decisionId="dec-paste-drop"
        options={[]}
        onAddFiles={onAddFiles}
      />,
    );

    const input = screen.getByTestId('decision-reply-input');
    const dropzone = screen.getByTestId('decision-reply-dropzone');

    // 1. Plain text paste must NOT call preventDefault() or onAddFiles
    const plainPasteEvent = new Event('paste', {
      bubbles: true,
      cancelable: true,
    });
    Object.defineProperty(plainPasteEvent, 'clipboardData', {
      value: {
        files: [],
        items: [{ kind: 'string', getAsFile: () => null }],
        types: ['text/plain'],
      },
    });
    fireEvent(input, plainPasteEvent);
    expect(plainPasteEvent.defaultPrevented).toBe(false);
    expect(onAddFiles).not.toHaveBeenCalled();

    // 2. Pasting an unnamed screenshot image from clipboardData.items calls preventDefault() & onAddFiles
    const unnamedPng = new File([new Uint8Array([137, 80, 78, 71])], '', {
      type: 'image/png',
    });
    const imagePasteEvent = new Event('paste', {
      bubbles: true,
      cancelable: true,
    });
    Object.defineProperty(imagePasteEvent, 'clipboardData', {
      value: {
        files: [],
        items: [{ kind: 'file', getAsFile: () => unnamedPng }],
        types: ['Files'],
      },
    });
    fireEvent(input, imagePasteEvent);
    expect(imagePasteEvent.defaultPrevented).toBe(true);
    expect(onAddFiles).toHaveBeenCalledTimes(1);
    const pastedFiles = onAddFiles.mock.calls[0]?.[0] as File[] | undefined;
    expect(pastedFiles?.[0]?.name).toMatch(/^pasted-image-\d+\.png$/);

    // 3. Dragging and dropping a file on the reply dropzone highlights and calls onAddFiles
    const droppedFile = new File(['diagram'], 'arch.png', {
      type: 'image/png',
    });
    const transfer = {
      files: [droppedFile],
      items: [{ kind: 'file', getAsFile: () => droppedFile }],
      types: ['Files'],
      dropEffect: 'none',
    };
    fireEvent.dragEnter(dropzone, { dataTransfer: transfer });
    expect(dropzone).toHaveAttribute('data-drag-over', 'true');
    fireEvent.drop(dropzone, { dataTransfer: transfer });
    expect(dropzone).not.toHaveAttribute('data-drag-over');
    expect(onAddFiles).toHaveBeenCalledTimes(2);
    const droppedArg = onAddFiles.mock.calls[1]?.[0] as File[] | undefined;
    expect(droppedArg?.[0]?.name).toBe('arch.png');
  });

  it('uploads pasted screenshots via POST /v1/items/{id}/attachments in LiveDecisionCard', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      {
        id: 'wi_live_paste',
        owner_bot_id: SEED_BOT_IDS.devLead,
        owner_bot_name: 'Dev Lead',
        parent_item_id: null,
        depth: 0,
        title: '验证 Needs you 贴图',
        description: '',
        done_means: '',
        status: 'needs_you',
        priority: 'p1',
        project_id: null,
        worktree_id: null,
        session_id: null,
        swarm_task_id: null,
        pending_inbox_count: 1,
        pending_inbox_ids: ['inb_live_paste'],
        blocked_by_item_ids: [],
        progress: {
          total: 0,
          done: 0,
          cancelled: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
        },
        revision: 1,
        created_at: '2026-12-24T03:00:00.000Z',
        updated_at: '2026-12-24T03:00:00.000Z',
        waiting_since: '2026-12-24T03:00:00.000Z',
      },
    ];
    const approval: InboxItem = {
      id: 'inb_live_paste',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: null,
      run_id: 'run_live_paste',
      title: '请贴一张现场截图',
      summary: '',
      payload: {
        work_item_id: 'wi_live_paste',
        question: '请贴一张现场截图',
        options: [],
      },
      resolution: null,
      created_at: '2026-12-24T03:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox = [approval];

    renderWithProviders(
      <LiveDecisionCard approval={approval} fallbackTitle="请贴一张现场截图" />,
      {
        shell: createTestShell(backend),
      },
    );

    // 等待 ConnectionProvider 握手完成（shell 就绪后挂载附件按钮）
    await screen.findByTestId('decision-add-attachment-btn');
    const input = screen.getByTestId('decision-reply-input');
    const screenshot = new File([new Uint8Array([137, 80, 78, 71])], '', {
      type: 'image/png',
    });
    const pasteEvent = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(pasteEvent, 'clipboardData', {
      value: {
        files: [],
        items: [{ kind: 'file', getAsFile: () => screenshot }],
        types: ['Files'],
      },
    });
    fireEvent(input, pasteEvent);
    expect(pasteEvent.defaultPrevented).toBe(true);

    await waitFor(() => {
      expect(
        screen.getByTestId('decision-draft-attachments'),
      ).toHaveTextContent(/pasted-image-\d+\.png/);
    });
    expect(
      backend.requests.some(
        (req) =>
          req.method === 'POST' &&
          req.path === '/v1/items/wi_live_paste/attachments',
      ),
    ).toBe(true);
  });

  it('pre-validates empty/oversized attachments before upload and keeps succeeded files when a later file fails in LiveDecisionCard', async () => {
    const backend = new FakeBackend();
    backend.workItems = [
      {
        id: 'wi_live_guard',
        owner_bot_id: SEED_BOT_IDS.devLead,
        owner_bot_name: 'Dev Lead',
        parent_item_id: null,
        depth: 0,
        title: '验证附件预校验与部分成功保留',
        description: '',
        done_means: '',
        status: 'needs_you',
        priority: 'p1',
        project_id: null,
        worktree_id: null,
        session_id: null,
        swarm_task_id: null,
        pending_inbox_count: 1,
        pending_inbox_ids: ['inb_live_guard'],
        blocked_by_item_ids: [],
        progress: {
          total: 0,
          done: 0,
          cancelled: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
        },
        revision: 1,
        created_at: '2026-12-24T03:00:00.000Z',
        updated_at: '2026-12-24T03:00:00.000Z',
        waiting_since: '2026-12-24T03:00:00.000Z',
      },
    ];
    const approval: InboxItem = {
      id: 'inb_live_guard',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: null,
      run_id: 'run_live_guard',
      title: '请上传附件',
      summary: '',
      payload: {
        work_item_id: 'wi_live_guard',
        question: '请上传附件',
        options: [],
      },
      resolution: null,
      created_at: '2026-12-24T03:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox = [approval];

    const shell = createTestShell(backend);
    const baseFetch = backend.fetch;
    let uploadCalls = 0;
    shell.shellOptions.fetch = async (input, init) => {
      const target =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (
        init?.method === 'POST' &&
        target.includes('/v1/items/wi_live_guard/attachments')
      ) {
        uploadCalls += 1;
        if (uploadCalls === 2) {
          return new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'disk full',
              origin: 'system',
              retryable: false,
            }),
            {
              status: 500,
              headers: {
                'Content-Type': 'application/problem+json; charset=utf-8',
              },
            },
          );
        }
      }
      return baseFetch(input, init);
    };

    renderWithProviders(
      <LiveDecisionCard approval={approval} fallbackTitle="请上传附件" />,
      { shell },
    );

    await screen.findByTestId('decision-add-attachment-btn');
    const input = screen.getByTestId('decision-reply-input');

    // 1. 0 字节空文件直接被拦截，绝不发起上传请求
    const emptyFile = new File([], 'zero.png', { type: 'image/png' });
    const emptyPaste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(emptyPaste, 'clipboardData', {
      value: { files: [emptyFile], items: [], types: ['Files'] },
    });
    fireEvent(input, emptyPaste);
    await waitFor(() => {
      expect(screen.getByTestId('decision-attachment-error')).toHaveTextContent(
        'zero.png',
      );
    });
    expect(
      backend.requests.filter((r) => r.path.endsWith('/attachments')),
    ).toHaveLength(0);

    // 2. 超过 20 MiB 文件在读 Base64 前直接被拦截，绝不发起上传请求
    const bigFile = new File(['x'], 'huge-dump.bin', {
      type: 'application/octet-stream',
    });
    Object.defineProperty(bigFile, 'size', { value: 20 * 1024 * 1024 + 10 });
    const bigPaste = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(bigPaste, 'clipboardData', {
      value: { files: [bigFile], items: [], types: ['Files'] },
    });
    fireEvent(input, bigPaste);
    await waitFor(() => {
      expect(screen.getByTestId('decision-attachment-error')).toHaveTextContent(
        'huge-dump.bin',
      );
    });
    expect(
      backend.requests.filter((r) => r.path.endsWith('/attachments')),
    ).toHaveLength(0);

    // 3. 多文件上传：第 1 个成功、第 2 个服务端 500 -> 保留已成功的第 1 个附件不丢弃
    const fileOk = new File(['ok-bytes'], 'first-ok.png', {
      type: 'image/png',
    });
    const fileFail = new File(['fail-bytes'], 'second-fail.png', {
      type: 'image/png',
    });
    const multiDrop = new Event('drop', { bubbles: true, cancelable: true });
    Object.defineProperty(multiDrop, 'dataTransfer', {
      value: { files: [fileOk, fileFail], items: [], types: ['Files'] },
    });
    fireEvent(screen.getByTestId('decision-reply-dropzone'), multiDrop);

    await waitFor(() => {
      expect(
        screen.getByTestId('decision-draft-attachments'),
      ).toHaveTextContent('first-ok.png');
    });
    expect(screen.getByTestId('decision-attachment-error')).toBeInTheDocument();
  });
});
