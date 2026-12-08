import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { NeedsYouDecisionCard } from '@/features/approvals';
import { DiffView } from '@/features/session/components/tools/DiffView';
import { AssistantItemRefChip } from '@/features/session/components/transcript/AssistantRefChip';
import {
  DelegationCard,
  DelegationStreamGroup,
} from '@/features/session/components/transcript/DelegationCard';
import { UserMessage } from '@/features/session/components/transcript/UserMessage';
import type { DelegationStep } from '@/features/session/model/steps';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Batch 5 (C17–C20) unit tests', () => {
  it('C17: UserMessage renders image_ref chips, non-native rewind fallback, running disabled rewind, and 3-level branch capsule', async () => {
    const user = userEvent.setup();
    const onSelectBranch = vi.fn();
    const onEditAndFork = vi.fn();
    const onRewind = vi.fn();

    const { unmount } = renderWithProviders(
      <UserMessage
        text="查看参考图"
        segments={[
          { type: 'text', text: '查看 ' },
          { type: 'image_ref', attachment_id: 'att-1', index: 1 },
          { type: 'text', text: ' 与 ' },
          { type: 'image_ref', attachment_id: 'att-2', missing: true },
        ]}
        nativeRewindSupported={false}
        onRewind={onRewind}
        onEditAndFork={onEditAndFork}
        onSelectBranch={onSelectBranch}
        branchGroup={{
          forked_at_node_id: 'nd_1',
          current_index: 1,
          total: 3,
          branches: [
            {
              session_id: 's-root',
              title: 'Root',
              is_current: false,
              latest_seq: 1,
              created_at: '2026-12-06T08:00:00.000Z',
              updated_at: '2026-12-06T08:00:00.000Z',
            },
            {
              session_id: 's-b',
              title: 'Branch B',
              is_current: true,
              latest_seq: 2,
              created_at: '2026-12-06T08:01:00.000Z',
              updated_at: '2026-12-06T08:01:00.000Z',
            },
            {
              session_id: 's-c',
              title: 'Branch C',
              is_current: false,
              latest_seq: 3,
              created_at: '2026-12-06T08:02:00.000Z',
              updated_at: '2026-12-06T08:02:00.000Z',
            },
          ],
        }}
      />,
    );

    expect(screen.getByText('Image #1')).toBeInTheDocument();
    expect(
      screen.getByText('Image (missing) · Attach again'),
    ).toBeInTheDocument();
    // Non-native rewind hides Rewind button and keeps Edit & Fork
    expect(screen.queryByTestId('user-message-rewind-btn')).toBeNull();
    const editForkBtn = screen.getByTestId('user-message-edit-fork-btn');
    await user.click(editForkBtn);
    expect(onEditAndFork).toHaveBeenCalledTimes(1);

    // 3-level nested branch capsule shows "2 / 3" and navigates accurately
    const capsule = screen.getByTestId('branch-switcher-capsule');
    expect(capsule).toHaveTextContent('2 / 3');
    await user.click(screen.getByTestId('branch-switcher-prev'));
    expect(onSelectBranch).toHaveBeenCalledWith('s-root');
    await user.click(screen.getByTestId('branch-switcher-next'));
    expect(onSelectBranch).toHaveBeenCalledWith('s-c');

    // Native rewind supported while running disables Rewind button
    unmount();
    renderWithProviders(
      <UserMessage
        text="运行中消息"
        nativeRewindSupported={true}
        running={true}
        onRewind={onRewind}
        onEditAndFork={onEditAndFork}
      />,
    );
    expect(screen.getByTestId('user-message-rewind-btn')).toBeDisabled();
  });

  it('C18: DiffView computes dynamic ch gutter width for 10,000+ line files', () => {
    renderWithProviders(
      <DiffView
        path="src/large.ts"
        hunks={[
          {
            old_start: 10240,
            old_lines: 2,
            new_start: 10240,
            new_lines: 2,
            lines: ['-const a = 1;', '+const a = 2;', ' const b = 3;'],
          },
        ]}
      />,
    );
    const diff = screen.getByTestId('diff-view');
    expect(diff).toHaveAttribute('data-gutter-ch', '5');
    expect(screen.getAllByText('10241')).toHaveLength(2);
  });

  it('C19: DelegationStreamRow & DelegationStreamGroup render frameless stream rail, adaptive grouping, expandable drawer, and zero nested buttons', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const step: DelegationStep = {
      kind: 'delegation',
      key: 'del-1',
      turn: false,
      agent: 'backend-dev',
      childSessionId: 'sess-child-91',
      error: null,
      originBotHandle: 'lead',
      assignedBotHandle: 'backend-dev',
      worktreeBranch: 'feat/91-batch5',
      subDelegationCount: 3,
      hasDiffChanges: true,
      statusOverride: 'completed',
      rounds: [
        {
          callId: 'c1',
          task: '实现三层分支聚合接口',
          queuedBehind: null,
          done: { status: 'completed', text: 'ok' },
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    };

    // Single delegation: frameless row with no group header or rail
    const { unmount } = renderWithProviders(
      <DelegationStreamGroup steps={[step]} />,
      {
        shell: createTestShell(backend),
      },
    );

    expect(screen.queryByTestId('delegation-stream-group')).toBeNull();
    expect(screen.getByText('@backend-dev')).toBeInTheDocument();
    expect(screen.getByTestId('delegation-branch-inline')).toHaveTextContent(
      'feat/91-batch5',
    );

    // Accessibility: "看 Diff" button MUST NOT be nested inside <a>/<Link> or toggle <button>
    const diffBtn = screen.getByTestId('delegation-view-diff-btn');
    expect(diffBtn.closest('a')).toBeNull();
    await user.click(diffBtn);
    expect(getPrefsState().rightPanel.open).toBe(true);

    // Click row toggle to expand silent drawer with attribution & sub-delegation count
    await user.click(screen.getByTestId('delegation-row-toggle'));
    const drawer = screen.getByTestId('delegation-drawer');
    expect(drawer).toBeVisible();
    expect(drawer).toHaveTextContent('@lead → @backend-dev');
    expect(screen.getByTestId('delegation-sub-count')).toHaveTextContent(
      '· 含 3 项子执行',
    );

    // Multi-delegation: auto-grouped with collapsible header + 1px rail, zero amber/red full-row fill
    unmount();
    renderWithProviders(
      <DelegationStreamGroup
        steps={[
          { ...step, key: 'del-a', statusOverride: 'waiting_for_user' },
          {
            ...step,
            key: 'del-b',
            statusOverride: 'running',
            hasDiffChanges: false,
          },
        ]}
      />,
      { shell: createTestShell(backend) },
    );
    expect(screen.getByTestId('delegation-stream-group')).toBeInTheDocument();
    expect(screen.getByTestId('delegation-group-header')).toHaveTextContent(
      '并行分派 2 项协作',
    );
    expect(screen.getByTestId('delegation-stream-rail')).toBeInTheDocument();

    const runningBadge = screen.getByText('运行中').closest('[data-status]');
    expect(runningBadge?.className).not.toContain('text-success');

    const rows = screen.getAllByTestId('delegation-stream-row');
    for (const row of rows) {
      expect(row.innerHTML).not.toContain('warning-surface');
    }
  });

  it('C20: NeedsYouDecisionCard scopes 1-9 shortcuts to focused container and ignores input/outside keys', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const onDismiss = vi.fn();

    renderWithProviders(
      <div>
        <input aria-label="外部输入框" />
        <NeedsYouDecisionCard
          id="ny-1"
          question="选择发布策略？"
          allowNote
          options={[
            { id: 'a', label: '选项 A', recommended: true },
            { id: 'b', label: '选项 B' },
            { id: 'c', label: '选项 C' },
          ]}
          onSubmit={onSubmit}
          onDismiss={onDismiss}
        />
      </div>,
    );

    const card = screen.getByTestId('needs-you-decision-card');
    expect(card).toHaveClass('security-surface');

    // Typing "2" in external input does NOT change selection
    const externalInput = screen.getByLabelText('外部输入框');
    await user.click(externalInput);
    await user.keyboard('2');
    expect(screen.getByTestId('needs-you-option-1')).toHaveAttribute(
      'aria-checked',
      'true',
    );

    // Typing "3" in card's own note input does NOT change selection
    const noteInput = screen.getByTestId('needs-you-note-input');
    await user.click(noteInput);
    await user.keyboard('3');
    expect(screen.getByTestId('needs-you-option-1')).toHaveAttribute(
      'aria-checked',
      'true',
    );

    // Focusing card container: pressing "2" pre-selects without submitting, Enter submits
    card.focus();
    await user.keyboard('2');
    expect(screen.getByTestId('needs-you-option-2')).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(onSubmit).not.toHaveBeenCalled();

    await user.keyboard('{Enter}');
    expect(onSubmit).toHaveBeenCalledWith('b', '3');
    expect(
      await screen.findByTestId('needs-you-resolved-inline'),
    ).toBeInTheDocument();
  });

  it('C20: AssistantItemRefChip renders BotItemStatusIcon + #N + title and opens right panel items tab', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    renderWithProviders(
      <AssistantItemRefChip
        itemId="item-46"
        number={46}
        title="实现 Batch 5 宿主隔离审批"
        status="needs_you"
        onSelect={onSelect}
      />,
    );

    const chip = screen.getByRole('button', {
      name: '打开工作项 #46：实现 Batch 5 宿主隔离审批',
    });
    expect(chip).toHaveTextContent('#46');
    await user.click(chip);
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getUiState().activeTab).toBe('items');
    expect(onSelect).toHaveBeenCalledWith('item-46');
  });

  it('C20 rework: .security-surface is inside @layer components with R5.1 neutral tokens and remaps host semantic variables', async () => {
    const cssText = (await import('@/index.css?raw')).default;
    expect(cssText).toMatch(
      /@layer components\s*\{[\s\S]*\.security-surface\s*\{/,
    );
    expect(cssText).toContain('--sec-code-bg:');
    expect(cssText).toContain('--sec-option-bg:');
    expect(cssText).toContain('--sec-selected-ring:');
    expect(cssText).toContain('--sec-dot-amber:');
    expect(cssText).toContain('--sec-shadow:');
    expect(cssText).toContain('--muted-foreground: var(--sec-muted);');
    expect(cssText).toContain('--warning: var(--sec-warning);');
    expect(cssText).toContain('--background: var(--sec-bg);');
  });

  it('C19/C20 UAT rework: DelegationCard is frameless without amber fills, and NeedsYouDecisionCard uses neutral surface with inverted check badge and wraps long tokens', () => {
    const backend = new FakeBackend();
    const step: DelegationStep = {
      kind: 'delegation',
      key: 'del-rework',
      turn: false,
      agent: 'backend-dev',
      childSessionId: 'sess-child-rework',
      error: null,
      originBotHandle: 'lead',
      assignedBotHandle: 'backend-dev',
      worktreeBranch: 'feat/very-long-branch-name-for-360px-narrow-test',
      subDelegationCount: 2,
      hasDiffChanges: true,
      statusOverride: 'completed',
      rounds: [
        {
          callId: 'c-rework',
          task: '窄屏防叠压校验摘要',
          queuedBehind: null,
          done: { status: 'completed', text: 'ok' },
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    };

    renderWithProviders(
      <div>
        <DelegationCard step={step} />
        <NeedsYouDecisionCard
          id="ny-wrap"
          question="CONFLICT_RESOLUTION_POLICY_2026_BATCH5"
          options={[{ id: '1', label: 'UNBREAKABLE_OPTION_LABEL_2026' }]}
          onSubmit={vi.fn()}
        />
      </div>,
      { shell: createTestShell(backend) },
    );

    const diffBtn = screen.getByTestId('delegation-view-diff-btn');
    expect(diffBtn.closest('a')).toBeNull();

    const nyCard = screen.getByTestId('needs-you-decision-card');
    expect(nyCard.className).not.toContain('sec-surface-amber');
    expect(nyCard.className).not.toContain('sec-border-amber');
    expect(nyCard.className).toContain('bg-[var(--sec-surface)]');

    const selectedBadge = screen.getByTestId('needs-you-badge-1');
    expect(selectedBadge.className).toContain('bg-[var(--sec-primary-bg)]');
    expect(selectedBadge.querySelector('svg')).not.toBeNull();

    const questionEl = screen.getByText(
      'CONFLICT_RESOLUTION_POLICY_2026_BATCH5',
    );
    expect(questionEl.className).toContain('[overflow-wrap:anywhere]');
  });
});
