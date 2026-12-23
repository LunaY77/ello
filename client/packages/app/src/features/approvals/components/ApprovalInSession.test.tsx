import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import { act, cleanup, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { ApprovalCallCard } from './ApprovalCallCard';

import { SessionView } from '@/features/session';
import type { InboxItem, WorkItemView } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchState, resetWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function setup() {
  const backend = new FakeBackend();
  const session = backend.addSession({ title: '整理仓库' });
  const approval: InboxItem = {
    id: 'inb-cmd-1',
    kind: 'cmd',
    state: 'pending',
    bot_id: SEED_BOT_IDS.devLead,
    session_id: session.id,
    run_id: 'run-1',
    title: '执行命令 touch approved.txt',
    summary: '在仓库根目录创建 approved.txt',
    payload: {
      tool: 'bash',
      command: 'touch approved.txt',
      arguments: { command: 'touch approved.txt' },
    },
    resolution: null,
    args_hash: 'sha256:touch-approved',
    created_at: '2026-12-02T08:00:00.000Z',
    resolved_at: null,
    expires_at: null,
    revision: 1,
  };
  backend.inbox.unshift(approval);
  backend.startRun(session.id, 'run-1');
  backend.appendOwnerMessage(session.id, '创建 approved.txt');
  backend.appendItem(session.id, {
    type: 'function_call',
    call_id: 'call_cmd_1',
    name: 'bash',
    arguments: JSON.stringify({ command: 'touch approved.txt' }),
  });
  backend.appendItem(
    session.id,
    {
      type: 'function_call_output',
      call_id: 'call_cmd_1',
      output: '等待审批',
    },
    { outcome: 'success', metadata: { approval_id: approval.id } },
  );
  backend.endRun(session.id);
  return { backend, session, approval };
}

function open(backend: FakeBackend, sessionId: string) {
  return renderWithProviders(<SessionView sessionId={sessionId} />, {
    route: `/s/${sessionId}`,
    shell: createTestShell(backend),
  });
}

describe('an asked call in the conversation (inbox cmd approval)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetOverlaysState();
    resetWorkbenchState();
  });

  afterEach(() => {
    cleanup();
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders a pending approval card with Allow / Reject actions', async () => {
    const { backend, session } = setup();
    open(backend, session.id);
    const card = await screen.findByRole('region', {
      name: '等你批准 #inb-cmd-1',
    });
    expect(within(card).getByText('运行一条命令')).toBeInTheDocument();
    expect(within(card).getByText('touch approved.txt')).toBeInTheDocument();
    expect(
      within(card).getByRole('button', { name: '允许 #inb-cmd-1' }),
    ).toBeInTheDocument();
    expect(
      within(card).getByRole('button', { name: '拒绝 #inb-cmd-1' }),
    ).toBeEnabled();
  });

  it('resolves approval to approved when Allow is clicked', async () => {
    const { backend, session } = setup();
    const user = userEvent.setup();
    open(backend, session.id);
    await user.click(
      await screen.findByRole('button', { name: '允许 #inb-cmd-1' }),
    );
    await waitFor(() => {
      expect(backend.inbox.find((item) => item.id === 'inb-cmd-1')?.state).toBe(
        'resolved',
      );
    });
    const resolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' && req.path === '/v1/inbox/inb-cmd-1/resolve',
    );
    expect(resolveReq?.body).toMatchObject({
      kind: 'cmd',
      decision: 'allow',
      decided_via: 'app',
      expected_revision: 1,
      expected_args_hash: 'sha256:touch-approved',
    });
    expect(
      resolveReq?.headers?.['idempotency-key'] ??
        resolveReq?.headers?.['Idempotency-Key'],
    ).toBeTruthy();
    expect(
      await screen.findByRole('region', { name: '审批 #inb-cmd-1' }),
    ).toBeInTheDocument();
  });

  it('resolves approval to rejected when Reject is clicked', async () => {
    const { backend, session } = setup();
    const user = userEvent.setup();
    open(backend, session.id);
    await user.click(
      await screen.findByRole('button', { name: '拒绝 #inb-cmd-1' }),
    );
    await waitFor(() => {
      const resolved = backend.inbox.find((item) => item.id === 'inb-cmd-1');
      expect(resolved?.state).toBe('rejected');
      expect(resolved?.resolution?.decision).toBe('deny');
    });
  });

  it('falls back to handled link when approval id is not in inbox', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession();
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'call_old',
      name: 'bash',
      arguments: '{"command":"ls"}',
    });
    backend.appendItem(
      session.id,
      {
        type: 'function_call_output',
        call_id: 'call_old',
        output: '等待你审批',
      },
      { outcome: 'success', metadata: { approval_id: 'inb-old-99' } },
    );
    backend.endRun(session.id);
    open(backend, session.id);
    const card = await screen.findByRole('group', { name: '审批 #inb-old-99' });
    await waitFor(() => expect(card).toHaveTextContent('已经处理过了'));
    expect(
      within(card).getByRole('link', { name: '去待办查看' }),
    ).toHaveAttribute('href', '/mission-control');
  });

  it('shows retry prompt when inbox query fails', async () => {
    const { backend, session } = setup();
    backend.failNext((request) => request.path === '/v1/inbox', {
      status: 500,
      code: 'A0001',
    });
    const user = userEvent.setup();
    open(backend, session.id);
    const group = await screen.findByRole('group', {
      name: '审批 #inb-cmd-1',
    });
    await waitFor(() =>
      expect(group).toHaveTextContent('没读到这条审批的状态'),
    );
    await user.click(within(group).getByRole('button', { name: '重试' }));
    expect(
      await screen.findByRole('region', { name: '等你批准 #inb-cmd-1' }),
    ).toBeInTheDocument();
  });

  it('wraps pending card in .security-surface, forwards expected_args_hash + Idempotency-Key + decided_via, and smoothly converges on 409 conflict', async () => {
    const { backend, session, approval } = setup();
    approval.args_hash = 'a'.repeat(64);
    const user = userEvent.setup();
    open(backend, session.id);

    const card = await screen.findByTestId('approval-call-card');
    expect(card).toHaveClass('security-surface');

    // Simulate another client resolving the item before this click -> 409 conflict
    backend.failNext((req) => req.path === `/v1/inbox/${approval.id}/resolve`, {
      status: 409,
      code: 'B2013',
    });
    await user.click(
      within(card).getByRole('button', { name: '允许 #inb-cmd-1' }),
    );

    // Smoothly converges to permanent inline resolved row with "已在其他端处理" (no crash alert)
    expect(
      await screen.findByTestId('approval-resolved-elsewhere'),
    ).toHaveTextContent('已在其他端处理');
    expect(screen.queryByRole('alert')).toBeNull();

    const resolveReq = backend.requests.find(
      (req) => req.path === `/v1/inbox/${approval.id}/resolve`,
    );
    expect(resolveReq).toBeDefined();
    expect(resolveReq?.body).toMatchObject({
      kind: 'cmd',
      decision: 'allow',
      decided_via: 'app',
      expected_revision: 1,
      expected_args_hash: 'a'.repeat(64),
    });
  });

  it('routes kind === choice in transcript to Scheme A InSessionDecisionCard, opens global Deck via deck button, and converges in place when resolved', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '决策路由测试' });
    const choiceItem: InboxItem = {
      id: 'inb-choice-1',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-choice',
      title: '选择发布基线策略？',
      summary: '请在卡片内确认发布分支策略',
      payload: {
        tool: 'ask_user',
        question: '选择发布基线策略？',
        item_id: 'item-choice-42',
      },
      resolution: null,
      created_at: '2026-12-08T08:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox.unshift(choiceItem);
    backend.startRun(session.id, 'run-choice');
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'call_choice_1',
      name: 'ask_user',
      arguments: JSON.stringify({ question: '选择发布基线策略？' }),
    });
    backend.appendItem(
      session.id,
      {
        type: 'function_call_output',
        call_id: 'call_choice_1',
        output: '等待决策',
      },
      { outcome: 'success', metadata: { approval_id: choiceItem.id } },
    );
    backend.endRun(session.id);

    const user = userEvent.setup();
    const { unmount } = open(backend, session.id);

    const card = await screen.findByTestId('in-session-decision-card');
    expect(within(card).getByTestId('decision-card-status')).toHaveTextContent(
      '等你处理',
    );
    expect(within(card).getByText('选择发布基线策略？')).toBeInTheDocument();
    expect(screen.queryByTestId('approval-call-card')).toBeNull();
    expect(screen.queryByTestId('needs-you-inline-prompt')).toBeNull();
    expect(screen.queryByTestId('needs-you-composer-dock-strip')).toBeNull();

    // 右上角「在一叠中打开 ↗」点击即唤起全局唯一一叠并定位关联 WorkItem（清空 selectedInboxId）
    await user.click(within(card).getByTestId('decision-card-open-deck'));
    expect(getOverlaysState().deck?.itemId).toBe('item-choice-42');
    expect(getWorkbenchState().selectedInboxId).toBeNull();

    // Resolved choice converges to permanent single-line clickable record
    choiceItem.state = 'resolved';
    choiceItem.resolution = {
      kind: 'choice',
      answer: '直接基于 Batch 4 HEAD 施工',
    };
    unmount();
    open(backend, session.id);
    const resolved = await screen.findByTestId('in-session-decision-receipt');
    expect(resolved).toHaveTextContent('已答复');
    expect(resolved).toHaveTextContent('直接基于 Batch 4 HEAD 施工');
  });

  it('mounts live pending /v1/inbox approval card in SessionView without function_call_output.metadata.approval_id, renders Bash block for capitalized tool, and resolves cleanly', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '真实 Claude 审批链路' });
    const liveApproval: InboxItem = {
      id: 'inb-live-bash-1',
      kind: 'cmd',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-live-1',
      title: '运行命令 echo hi',
      summary: '真实 Claude stdio 审批挂起',
      payload: {
        tool: 'Bash',
        command_or_args: { command: 'echo hi' },
        risk_level: 'L2',
      },
      resolution: null,
      args_hash: 'sha256:echo-hi-live',
      created_at: '2026-12-11T08:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    // 另一个会话的审批不应混入当前会话
    const otherSession = backend.addSession({ title: '其他会话' });
    backend.inbox.unshift(
      {
        ...liveApproval,
        id: 'inb-other-session',
        session_id: otherSession.id,
      },
      liveApproval,
    );

    // 严格还原真实后端挂起状态：records 仅含用户消息 + run.started，无 function_call_output.metadata.approval_id
    backend.appendOwnerMessage(session.id, '帮我运行 echo hi');
    backend.startRun(session.id, 'run-live-1');

    const user = userEvent.setup();
    open(backend, session.id);

    const anchoredContainer = await screen.findByTestId(
      'transcript-anchored-approval',
    );
    expect(screen.queryByTestId('transcript-live-approvals')).toBeNull();
    const card =
      await within(anchoredContainer).findByTestId('approval-call-card');
    expect(card).toHaveClass('security-surface');
    // 大写 "Bash" 归一为命令视图（而非 raw JSON）
    expect(within(card).getByText('运行一条命令')).toBeInTheDocument();
    expect(within(card).getByText('echo hi')).toBeInTheDocument();
    expect(within(card).queryByText(/"command"/)).toBeNull();
    // 仅渲染当前会话审批，绝不混入其他会话
    expect(
      screen.queryByRole('region', { name: /inb-other-session/ }),
    ).toBeNull();

    await user.click(
      within(card).getByRole('button', { name: '允许 #inb-live-bash-1' }),
    );
    await waitFor(() => {
      expect(
        backend.inbox.find((item) => item.id === 'inb-live-bash-1')?.state,
      ).toBe('resolved');
    });
    const resolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' &&
        req.path === '/v1/inbox/inb-live-bash-1/resolve',
    );
    expect(resolveReq?.body).toMatchObject({
      kind: 'cmd',
      decision: 'allow',
      decided_via: 'app',
      expected_revision: 1,
      expected_args_hash: 'sha256:echo-hi-live',
    });

    // 审批处理完成后，实时挂载条目自然退场，不留残影
    await waitFor(() => {
      expect(screen.queryByTestId('transcript-anchored-approval')).toBeNull();
    });
  });

  it('deduplicates pending approvals that are already rendered inline via function_call_output.metadata.approval_id', async () => {
    const { backend, session } = setup();
    open(backend, session.id);

    await screen.findByRole('region', { name: '等你批准 #inb-cmd-1' });
    expect(screen.getAllByTestId('approval-call-card')).toHaveLength(1);
    expect(screen.queryByTestId('transcript-anchored-approval')).toBeNull();
  });

  it('renders auto-bound ello ask (kind === choice with work_item_id) as Scheme A InSessionDecisionCard anchored after its source turn, resolves directly via resolveInboxItem, and converges in place', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '独立 ello ask 自动建单演示' });
    const standaloneChoice: InboxItem = {
      id: 'inb_01STANDALONE',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-ask-1',
      title: '演示前 3 项已跑通。接下来想体验哪个功能？',
      summary: '请在对话流原位选择',
      payload: {
        work_item_id: 'witem_01AUTO_ASK',
        question: '演示前 3 项已跑通。接下来想体验哪个功能？',
        options: [
          { id: 'terminal', label: '内置终端', recommended: false },
          { id: 'browser', label: '受管浏览器', recommended: true },
          { id: 'mail', label: '跨 Bot 邮件协作', recommended: false },
        ],
      },
      resolution: null,
      created_at: '2026-12-19T08:00:05.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox.unshift(standaloneChoice);

    // 构造两轮对话：决策卡归属 run-ask-1（Turn 1），后续还有 Turn 2，验证永久原位锚定在 Turn 1 后而非跳底
    backend.startRun(session.id, 'run-ask-1');
    backend.appendOwnerMessage(session.id, '开始演示');
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '第一轮演示汇报已完成。' }],
    });
    backend.endRun(session.id);

    backend.startRun(session.id, 'run-ask-2');
    backend.appendOwnerMessage(session.id, '顺便再说一句');
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '第二轮后续回复正文。' }],
    });
    backend.endRun(session.id);

    const user = userEvent.setup();
    open(backend, session.id);

    // 1. 渲染方案 A 原位决策卡，带 1–9 键帽与推荐标记
    const decisionCard = await screen.findByTestId('in-session-decision-card');
    expect(
      within(decisionCard).getByTestId('decision-card-status'),
    ).toHaveTextContent('等你处理');
    expect(decisionCard).toHaveTextContent(
      '演示前 3 项已跑通。接下来想体验哪个功能？',
    );
    expect(
      within(decisionCard).getByTestId('decision-option-kbd-1'),
    ).toHaveTextContent('1');
    expect(
      within(decisionCard).getByTestId('decision-option-recommended-browser'),
    ).toHaveTextContent('推荐');

    // 2. 永久原位锚定：位于 Turn 1 之后、Turn 2 之前
    const turn1Text = await screen.findByText('第一轮演示汇报已完成。');
    const turn2Text = await screen.findByText('第二轮后续回复正文。');
    expect(
      Boolean(
        turn1Text.compareDocumentPosition(decisionCard) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(
      Boolean(
        decisionCard.compareDocumentPosition(turn2Text) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);

    // 3. 点击右上角「在一叠中打开 ↗」唤起全局唯一一叠并定位绑定的 WorkItem（绝不设置 selectedInboxId）
    await user.click(
      within(decisionCard).getByTestId('decision-card-open-deck'),
    );
    expect(getOverlaysState().deck?.itemId).toBe('witem_01AUTO_ASK');
    expect(getWorkbenchState().selectedInboxId).toBeNull();

    // 4. 在对话流内直接点选推荐选项，走真实 resolveInboxItem 提交并原位收敛为安静单行回执
    await user.click(
      within(decisionCard).getByTestId('decision-option-browser'),
    );

    await waitFor(() => {
      expect(
        backend.inbox.find((item) => item.id === 'inb_01STANDALONE')?.state,
      ).toBe('resolved');
    });
    const resolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' &&
        req.path === '/v1/inbox/inb_01STANDALONE/resolve',
    );
    expect(resolveReq?.body).toMatchObject({
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: ['browser'],
      decided_via: 'app',
      expected_revision: 1,
    });

    const resolvedRow = await screen.findByTestId(
      'in-session-decision-receipt',
    );
    expect(resolvedRow).toHaveTextContent('已答复');
    expect(resolvedRow).toHaveTextContent('受管浏览器');
    const turn1After = await screen.findByText('第一轮演示汇报已完成。');
    const turn2After = await screen.findByText('第二轮后续回复正文。');
    expect(
      Boolean(
        turn1After.compareDocumentPosition(resolvedRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(
      Boolean(
        resolvedRow.compareDocumentPosition(turn2After) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);

    // 点击已答复单行仍可在全局一叠中打开对应 WorkItem 回看决策记录
    act(() => {
      resetOverlaysState();
      resetWorkbenchState();
    });
    await user.click(resolvedRow);
    expect(getOverlaysState().deck?.itemId).toBe('witem_01AUTO_ASK');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
  });

  it('supports multi-select submission, note-only plain: true comment without resolving, 409 conflict morph, and disables 1–9 shortcuts when .security-surface cmd approval coexists', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '多选/只补充/409/互斥回归' });
    const workItem: WorkItemView = {
      id: 'witem_multi_1',
      owner_bot_id: SEED_BOT_IDS.devLead,
      owner_bot_name: 'Dev Lead',
      parent_item_id: null,
      depth: 0,
      title: '发布目标确认',
      description: '',
      done_means: '',
      status: 'needs_you',
      priority: 'p1',
      project_id: null,
      worktree_id: null,
      session_id: session.id,
      swarm_task_id: null,
      pending_inbox_count: 1,
      pending_inbox_ids: ['inb_multi_1'],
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
      created_at: '2026-12-20T08:00:00.000Z',
      updated_at: '2026-12-20T08:00:00.000Z',
    };
    backend.workItems.unshift(workItem);

    const multiChoice: InboxItem = {
      id: 'inb_multi_1',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-m1',
      title: '选择本轮要打的安装包平台？',
      summary: '',
      payload: {
        work_item_id: workItem.id,
        question: '选择本轮要打的安装包平台？',
        multi_select: true,
        options: [
          { id: 'mac', label: 'macOS ARM64', recommended: true },
          { id: 'win', label: 'Windows x64', recommended: false },
        ],
      },
      resolution: null,
      created_at: '2026-12-20T08:00:01.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox.unshift(multiChoice);
    backend.startRun(session.id, 'run-m1');
    backend.appendOwnerMessage(session.id, '准备打包');
    backend.endRun(session.id);

    const user = userEvent.setup();
    const { unmount } = open(backend, session.id);

    const card = await screen.findByTestId('in-session-decision-card');
    expect(
      within(card).getByTestId('decision-card-task-chip'),
    ).toHaveTextContent('发布目标确认');

    // 1. 「只补充」模式走 createWorkItemComment(..., { plain: true })，不改 needs_you 状态
    await user.click(within(card).getByTestId('decision-mode-note'));
    await user.type(
      within(card).getByTestId('decision-reply-input'),
      '先补一条备注不拍板',
    );
    await user.click(within(card).getByTestId('decision-submit-btn'));

    await waitFor(() => {
      const commentReq = backend.requests.find(
        (req) =>
          req.method === 'POST' &&
          req.path === `/v1/items/${workItem.id}/comments`,
      );
      expect(commentReq?.body).toMatchObject({
        body: '先补一条备注不拍板',
        author_kind: 'user',
        plain: true,
      });
    });
    expect(backend.inbox.find((item) => item.id === 'inb_multi_1')?.state).toBe(
      'pending',
    );
    expect(within(card).getByTestId('decision-notes-list')).toHaveTextContent(
      '先补一条备注不拍板',
    );

    // 2. 切回「决定」模式多选提交，发送完整 selected_option_ids + note
    await user.click(within(card).getByTestId('decision-mode-decide'));
    await user.click(within(card).getByTestId('decision-option-mac'));
    await user.click(within(card).getByTestId('decision-option-win'));
    await user.type(
      within(card).getByTestId('decision-reply-input'),
      '优先出 macOS',
    );
    await user.click(within(card).getByTestId('decision-submit-btn'));

    await waitFor(() => {
      expect(
        backend.inbox.find((item) => item.id === 'inb_multi_1')?.state,
      ).toBe('resolved');
    });
    const multiResolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' && req.path === '/v1/inbox/inb_multi_1/resolve',
    );
    expect(multiResolveReq?.body).toMatchObject({
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: ['mac', 'win'],
      note: '优先出 macOS',
      decided_via: 'app',
      expected_revision: 1,
    });
    unmount();

    // 3. HTTP 409 冲突无缝收敛 + 同会话 pending .security-surface 禁 1–9 数字快捷键
    const backend2 = new FakeBackend();
    const session2 = backend2.addSession({ title: '409 与命令审批共存' });
    const choice2: InboxItem = {
      id: 'inb_coexist_choice',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session2.id,
      run_id: 'run-c2',
      title: '是否同时更新发版日志？',
      summary: '',
      payload: {
        question: '是否同时更新发版日志？',
        options: [
          { id: 'yes', label: '立即更新', recommended: true },
          { id: 'no', label: '稍后再说', recommended: false },
        ],
      },
      resolution: null,
      created_at: '2026-12-20T09:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    const cmd2: InboxItem = {
      id: 'inb_coexist_cmd',
      kind: 'cmd',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session2.id,
      run_id: 'run-c2',
      title: '推送标签',
      summary: 'git push --tags',
      payload: { tool: 'bash', command: 'git push --tags' },
      resolution: null,
      args_hash: 'c'.repeat(64),
      created_at: '2026-12-20T09:00:01.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend2.inbox.unshift(cmd2, choice2);
    backend2.startRun(session2.id, 'run-c2');
    backend2.appendOwnerMessage(session2.id, '准备发版');
    backend2.endRun(session2.id);

    open(backend2, session2.id);
    const coexistCard = await screen.findByTestId('in-session-decision-card');
    expect(await screen.findByTestId('approval-call-card')).toHaveClass(
      'security-surface',
    );
    // 同会话存在 pending 命令授权时，1–9 键帽自动隐藏且按键不触发提交
    expect(
      within(coexistCard).queryByTestId('decision-option-kbd-1'),
    ).toBeNull();
    await user.keyboard('1');
    expect(
      backend2.requests.some(
        (req) => req.path === '/v1/inbox/inb_coexist_choice/resolve',
      ),
    ).toBe(false);

    // 显式点击触发 409：无缝收敛为安静回执，零红错
    backend2.failNext(
      (req) => req.path === '/v1/inbox/inb_coexist_choice/resolve',
      { status: 409, code: 'B2013' },
    );
    await user.click(within(coexistCard).getByTestId('decision-option-yes'));
    const conflictReceipt = await screen.findByTestId(
      'in-session-decision-receipt',
    );
    expect(conflictReceipt).toHaveAttribute('data-decision-state', 'conflict');
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('mounts SessionTasksBar for session work items, highlights pending card on click, and shows ScrolledAwayDecisionPill via IntersectionObserver', async () => {
    const OriginalIO = globalThis.IntersectionObserver;

    class MockIntersectionObserver implements IntersectionObserver {
      readonly root: Element | Document | null = null;
      readonly rootMargin = '0px';
      readonly thresholds: readonly number[] = [0, 0.15];
      readonly #cb: IntersectionObserverCallback;
      readonly targets = new Set<Element>();

      constructor(cb: IntersectionObserverCallback) {
        this.#cb = cb;
      }

      observe(target: Element) {
        this.targets.add(target);
      }
      unobserve(target: Element) {
        this.targets.delete(target);
      }
      disconnect() {
        this.targets.clear();
      }
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
      trigger(isIntersecting: boolean) {
        const entries: IntersectionObserverEntry[] = Array.from(
          this.targets,
        ).map((target) => ({
          target,
          isIntersecting,
          intersectionRatio: isIntersecting ? 1 : 0,
          boundingClientRect: target.getBoundingClientRect(),
          intersectionRect: target.getBoundingClientRect(),
          rootBounds: null,
          time: Date.now(),
        }));
        this.#cb(entries, this);
      }
    }

    const instances: MockIntersectionObserver[] = [];
    globalThis.IntersectionObserver = class extends MockIntersectionObserver {
      constructor(cb: IntersectionObserverCallback) {
        super(cb);
        instances.push(this);
      }
    };

    try {
      const backend = new FakeBackend();
      const session = backend.addSession({ title: '任务条与滚离胶囊集成' });
      const otherSession = backend.addSession({ title: '无关会话' });
      const needsYouTask: WorkItemView = {
        id: 'witem_bar_needs_you',
        owner_bot_id: SEED_BOT_IDS.devLead,
        owner_bot_name: 'Dev Lead',
        parent_item_id: null,
        depth: 0,
        title: '决策任务 A',
        description: '',
        done_means: '',
        status: 'needs_you',
        priority: 'p1',
        project_id: null,
        worktree_id: null,
        session_id: session.id,
        swarm_task_id: null,
        pending_inbox_count: 1,
        pending_inbox_ids: ['inb_bar_choice'],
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
        created_at: '2026-12-20T10:00:00.000Z',
        updated_at: '2026-12-20T10:00:00.000Z',
      };
      const sourceLinkedTask: WorkItemView = {
        ...needsYouTask,
        id: 'witem_bar_in_progress',
        title: '来源关联任务 B',
        status: 'in_progress',
        session_id: null,
        source: {
          session_id: session.id,
          node_id: 'nd_1',
          seq: 1,
          reachable: true,
        },
        pending_inbox_count: 0,
        pending_inbox_ids: [],
      };
      const unrelatedTask: WorkItemView = {
        ...needsYouTask,
        id: 'witem_bar_unrelated',
        title: '其他会话任务',
        session_id: otherSession.id,
        pending_inbox_count: 0,
        pending_inbox_ids: [],
      };
      backend.workItems.unshift(needsYouTask, sourceLinkedTask, unrelatedTask);

      const pendingChoice: InboxItem = {
        id: 'inb_bar_choice',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: session.id,
        run_id: 'run-bar-1',
        title: '任务 A 决策题',
        summary: '',
        payload: {
          work_item_id: needsYouTask.id,
          question: '任务 A 决策题',
          options: [{ id: 'go', label: '继续', recommended: true }],
        },
        resolution: null,
        created_at: '2026-12-20T10:00:01.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      };
      backend.inbox.unshift(pendingChoice);
      backend.startRun(session.id, 'run-bar-1');
      backend.appendOwnerMessage(session.id, '开始任务 A');
      backend.endRun(session.id);

      const user = userEvent.setup();
      open(backend, session.id);

      const tasksBar = await screen.findByTestId('session-tasks-bar');
      expect(
        within(tasksBar).getByTestId('session-task-pill-witem_bar_needs_you'),
      ).toHaveTextContent('决策任务 A');
      expect(
        within(tasksBar).getByTestId('session-task-pill-witem_bar_in_progress'),
      ).toHaveTextContent('来源关联任务 B');
      expect(
        within(tasksBar).queryByTestId('session-task-pill-witem_bar_unrelated'),
      ).toBeNull();

      // 点击当前会话待决胶囊：滚动定位到对话流中的 InSessionDecisionCard 并高亮
      const decisionCard = await screen.findByTestId(
        'in-session-decision-card',
      );
      await user.click(
        within(tasksBar).getByTestId('session-task-pill-witem_bar_needs_you'),
      );
      expect(decisionCard).toHaveAttribute('data-highlighted', 'true');

      // 点击非待决任务胶囊：唤起全局一叠定位关联工作项
      await user.click(
        within(tasksBar).getByTestId('session-task-pill-witem_bar_in_progress'),
      );
      expect(getOverlaysState().deck?.itemId).toBe('witem_bar_in_progress');
      expect(getWorkbenchState().selectedInboxId).toBeNull();

      // 初始不显示滚离胶囊；当 IntersectionObserver 报告滚出视口时浮现于 Composer 上方，点击跳回高亮
      expect(screen.queryByTestId('scrolled-away-decision-pill')).toBeNull();
      const activeObserver = () =>
        instances.find((inst) => inst.targets.size > 0);
      await waitFor(() => {
        expect(activeObserver()).toBeDefined();
      });
      act(() => {
        activeObserver()?.trigger(false);
      });
      const pill = await screen.findByTestId('scrolled-away-decision-pill');
      expect(pill).toHaveTextContent('1 条待你决定 · 跳回提问');
      await user.click(pill);
      expect(decisionCard).toHaveAttribute('data-highlighted', 'true');

      // 滚回视口后胶囊自动隐藏
      act(() => {
        activeObserver()?.trigger(true);
      });
      await waitFor(() => {
        expect(screen.queryByTestId('scrolled-away-decision-pill')).toBeNull();
      });
    } finally {
      globalThis.IntersectionObserver = OriginalIO;
    }
  });

  it('folds consecutive superseded/voided choices in Transcript into InSessionDecisionCard without mislabeling as Answered', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '旧提问折叠回归' });
    const old1: InboxItem = {
      id: 'inb_sup_1',
      kind: 'choice',
      state: 'ignored',
      outcome: 'dismissed',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-sup-1',
      title: '旧提问 1',
      summary: '',
      payload: {
        work_item_id: 'witem_sup_1',
        question: '旧提问 1',
        superseded_by: 'inb_sup_2',
      },
      resolution: { reason: 'superseded' },
      created_at: '2026-12-20T11:00:00.000Z',
      resolved_at: '2026-12-20T11:00:05.000Z',
      expires_at: null,
      revision: 2,
    };
    const old2: InboxItem = {
      id: 'inb_sup_2',
      kind: 'choice',
      state: 'expired',
      outcome: null,
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-sup-1',
      title: '已作废旧提问 2',
      summary: '',
      payload: {
        work_item_id: 'witem_sup_1',
        question: '已作废旧提问 2',
      },
      resolution: { reason: 'voided' },
      created_at: '2026-12-20T11:00:02.000Z',
      resolved_at: '2026-12-20T11:00:10.000Z',
      expires_at: null,
      revision: 2,
    };
    backend.inbox.unshift(old2, old1);
    backend.startRun(session.id, 'run-sup-1');
    backend.appendOwnerMessage(session.id, '测试取代折叠');
    backend.endRun(session.id);

    const user = userEvent.setup();
    open(backend, session.id);

    const toggle = await screen.findByTestId(
      'in-session-decision-superseded-toggle',
    );
    expect(toggle).toHaveTextContent('2 条旧提问已取代或作废');
    expect(toggle).not.toHaveTextContent('已答复');

    await user.click(toggle);
    await user.click(await screen.findByText('旧提问 1'));
    expect(getOverlaysState().deck?.itemId).toBe('witem_sup_1');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
  });

  it('keeps InSessionDecisionCard mounted without disappearing during the race window where pendingQuery empties before historyQuery refetches', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '竞态防闪烁回归' });
    const choiceItem: InboxItem = {
      id: 'inb_01RACE_GUARD',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-race-1',
      title: '竞态窗口内不能从对话流闪烁消失？',
      summary: '',
      payload: {
        question: '竞态窗口内不能从对话流闪烁消失？',
        options: [{ id: 'ok', label: '确认保持可见', recommended: true }],
      },
      resolution: null,
      created_at: '2026-12-19T08:30:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox.unshift(choiceItem);
    backend.startRun(session.id, 'run-race-1');
    backend.appendOwnerMessage(session.id, '发起问询');
    backend.endRun(session.id);

    const shell = createTestShell(backend);
    let capturedClient: QueryClient | null = null;
    function Harness() {
      capturedClient = useQueryClient();
      return <SessionView sessionId={session.id} />;
    }
    const { container } = renderWithProviders(<Harness />, {
      route: `/s/${session.id}`,
      shell,
    });

    // 1. 初始渲染待决决策卡
    expect(
      await screen.findByTestId('in-session-decision-card'),
    ).toHaveTextContent('竞态窗口内不能从对话流闪烁消失？');

    // 2. 精确复现竞态窗口：pendingQuery 已先清空返回 []，而 historyQuery 仍暂存旧的 state: 'pending'
    let disappeared = false;
    const observer = new MutationObserver(() => {
      const hasCard =
        container.querySelector('[data-testid="in-session-decision-card"]') !==
          null ||
        container.querySelector(
          '[data-testid="in-session-decision-receipt"]',
        ) !== null;
      if (!hasCard) {
        disappeared = true;
      }
    });
    observer.observe(container, { childList: true, subtree: true });

    try {
      const qc = capturedClient as QueryClient | null;
      if (!qc) throw new Error('expected QueryClient');
      act(() => {
        qc.setQueryData(['inbox', { state: 'pending', limit: 100 }], {
          pages: [{ items: [], has_more: false, next_cursor: null }],
          pageParams: [null],
        });
      });

      // 给 React 完整提交窗口：use-approvals.ts 保留 historyQuery 中的 choice 项，对话流绝不消失
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 30));
      });
      expect(disappeared).toBe(false);
      expect(
        screen.getByTestId('in-session-decision-card'),
      ).toBeInTheDocument();
    } finally {
      observer.disconnect();
    }
  });

  it('omits remember_scope when resolving browser_write and computer_foreground approvals and compacts 30-char ULID badge with full title tooltip', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '高危浏览器与前台审批回归' });
    const browserId = 'inb_01MA95K2F7V9W3X8Y4Z6ABCDEF';
    const computerId = 'inb_01MA95K2F7V9W3X8Y4Z6GHIJKL';

    backend.inbox.unshift(
      {
        id: browserId,
        kind: 'browser_write',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: session.id,
        run_id: 'run-risk-1',
        title:
          '在受管浏览器执行写入点击 https://staging.example.com/checkout/confirm',
        summary: 'Click #submit',
        payload: {
          browser_tab_id: 'btab_risk_1',
          origin: 'https://staging.example.com',
          action_summary: 'Click #submit',
          action_args: { selector: '#submit' },
        },
        resolution: null,
        args_hash: 'e'.repeat(64),
        created_at: '2026-12-20T08:00:00.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
      {
        id: computerId,
        kind: 'computer_foreground',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: session.id,
        run_id: 'run-risk-1',
        title: '前置切窗执行点击',
        summary: 'Bring Safari foreground',
        payload: {
          app_name: 'Safari',
          bundle_id: 'com.apple.Safari',
          action_summary: 'Bring Safari foreground',
          action_args: {},
        },
        resolution: null,
        args_hash: 'f'.repeat(64),
        created_at: '2026-12-20T08:00:01.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 2,
      },
    );

    backend.startRun(session.id, 'run-risk-1');
    backend.appendOwnerMessage(session.id, '执行浏览器提交和窗口切换');
    backend.endRun(session.id);

    const user = userEvent.setup();
    open(backend, session.id);

    const browserCard = await screen.findByRole('region', {
      name: `等你批准 #${browserId}`,
    });
    // 30 字符 ULID 徽标紧凑展示并在 title/aria-label 保留完整 ID
    const badge = within(browserCard).getByTestId('approval-id-badge');
    expect(badge).toHaveTextContent('#inb_…ABCDEF');
    expect(badge).toHaveAttribute('title', `#${browserId}`);
    expect(badge).toHaveAttribute('aria-label', `#${browserId}`);
    expect(badge.className).toContain('max-w-[96px]');

    await user.click(
      within(browserCard).getByRole('button', { name: `允许 #${browserId}` }),
    );
    await waitFor(() => {
      expect(backend.inbox.find((item) => item.id === browserId)?.state).toBe(
        'resolved',
      );
    });
    const browserReq = backend.requests.find(
      (req) =>
        req.method === 'POST' && req.path === `/v1/inbox/${browserId}/resolve`,
    );
    const browserBody = browserReq?.body as Record<string, unknown> | undefined;
    expect(browserBody).toMatchObject({
      kind: 'browser_write',
      decision: 'allow',
      decided_via: 'app',
      expected_revision: 1,
      expected_args_hash: 'e'.repeat(64),
    });
    expect(browserBody && 'remember_scope' in browserBody).toBe(false);

    const computerCard = await screen.findByRole('region', {
      name: `等你批准 #${computerId}`,
    });
    await user.click(
      within(computerCard).getByRole('button', {
        name: `拒绝 #${computerId}`,
      }),
    );
    await waitFor(() => {
      expect(backend.inbox.find((item) => item.id === computerId)?.state).toBe(
        'rejected',
      );
    });
    const computerReq = backend.requests.find(
      (req) =>
        req.method === 'POST' && req.path === `/v1/inbox/${computerId}/resolve`,
    );
    const computerBody = computerReq?.body as
      Record<string, unknown> | undefined;
    expect(computerBody).toMatchObject({
      kind: 'computer_foreground',
      decision: 'deny',
      decided_via: 'app',
      expected_revision: 2,
      expected_args_hash: 'f'.repeat(64),
    });
    expect(computerBody && 'remember_scope' in computerBody).toBe(false);
  });

  it('renders pending, error, resolved, and fallback ApprovalCallCard states cleanly in English with zero Chinese residue', async () => {
    const cjk = /[\u4e00-\u9fff]/;
    getPrefsActions().setLocale('en');
    const backend = new FakeBackend();
    const session = backend.addSession({ title: 'Release check' });
    const approval: InboxItem = {
      id: 'inb-en-1',
      kind: 'cmd',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-en-1',
      title: 'Run touch approved.txt',
      summary: 'Create approved.txt',
      payload: {
        tool: 'bash',
        command: 'touch approved.txt',
        arguments: { command: 'touch approved.txt' },
      },
      resolution: null,
      args_hash: 'sha256:en-test',
      created_at: '2026-12-02T08:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    backend.inbox.unshift(approval);
    backend.startRun(session.id, 'run-en-1');
    backend.appendOwnerMessage(session.id, 'Create approved.txt');
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'call_en_1',
      name: 'bash',
      arguments: JSON.stringify({ command: 'touch approved.txt' }),
    });
    backend.appendItem(
      session.id,
      {
        type: 'function_call_output',
        call_id: 'call_en_1',
        output: 'Waiting',
      },
      { outcome: 'success', metadata: { approval_id: approval.id } },
    );
    backend.endRun(session.id);

    const user = userEvent.setup();
    open(backend, session.id);

    const card = await screen.findByRole('region', {
      name: 'Awaiting approval #inb-en-1',
    });
    expect(card.textContent).toContain('Run a command');
    expect(card.textContent).toContain('Verified with args_hash');
    expect(card.textContent).not.toMatch(cjk);

    // Failed submission renders localized English error alert via describeError(err, locale)
    backend.failNext((req) => req.path === '/v1/inbox/inb-en-1/resolve', {
      status: 403,
      code: 'PERMISSION_DENIED',
    });
    await user.click(
      within(card).getByRole('button', { name: 'Allow #inb-en-1' }),
    );
    const alert = await within(card).findByRole('alert');
    expect(alert).toHaveTextContent(
      'Submission failed: Permission denied. Please try again.',
    );
    expect(alert.textContent).not.toMatch(cjk);

    // Retrying succeeds and collapses to English resolved inline row with ResultBlock + StatusBadge
    await user.click(
      within(card).getByRole('button', { name: 'Allow #inb-en-1' }),
    );
    const resolved = await screen.findByRole('region', {
      name: 'Approval #inb-en-1',
    });
    expect(resolved.textContent).toContain('Handled');
    expect(resolved.textContent).not.toMatch(cjk);

    await user.click(within(resolved).getByRole('button', { expanded: false }));
    expect(resolved.textContent).toContain('Approved and execution resumed.');
    expect(resolved.textContent).not.toMatch(cjk);
  });

  it('P1-1: preserves ScrolledAwayDecisionPill across cached session switches and refreshes observers after prepending older history', async () => {
    const OriginalIO = globalThis.IntersectionObserver;

    class ScopedMockIO implements IntersectionObserver {
      readonly root: Element | Document | null = null;
      readonly rootMargin = '0px';
      readonly thresholds: readonly number[] = [0, 0.15];
      readonly #cb: IntersectionObserverCallback;
      readonly targets = new Set<Element>();
      disconnected = false;

      constructor(cb: IntersectionObserverCallback) {
        this.#cb = cb;
      }

      observe(target: Element) {
        this.targets.add(target);
      }
      unobserve(target: Element) {
        this.targets.delete(target);
      }
      disconnect() {
        this.disconnected = true;
        this.targets.clear();
      }
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
      trigger(isIntersecting: boolean) {
        if (this.disconnected) return;
        const entries: IntersectionObserverEntry[] = Array.from(
          this.targets,
        ).map((target) => ({
          target,
          isIntersecting,
          intersectionRatio: isIntersecting ? 1 : 0,
          boundingClientRect: target.getBoundingClientRect(),
          intersectionRect: target.getBoundingClientRect(),
          rootBounds: null,
          time: Date.now(),
        }));
        this.#cb(entries, this);
      }
    }

    const instances: ScopedMockIO[] = [];
    globalThis.IntersectionObserver = class extends ScopedMockIO {
      constructor(cb: IntersectionObserverCallback) {
        super(cb);
        instances.push(this);
      }
    };

    try {
      const backend = new FakeBackend();
      const sessionA = backend.addSession({ title: '会话 A（待决决策）' });
      const sessionB = backend.addSession({ title: '会话 B（无待决）' });

      backend.inbox.unshift({
        id: 'inb_switch_a',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: sessionA.id,
        run_id: 'run-a-1',
        title: '会话 A 的待决问题',
        summary: '',
        payload: {
          question: '会话 A 的待决问题',
          options: [{ id: 'opt1', label: '确认 A', recommended: true }],
        },
        resolution: null,
        created_at: '2026-12-22T08:00:00.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      });
      backend.startRun(sessionA.id, 'run-a-1');
      backend.appendOwnerMessage(sessionA.id, '会话 A 第一轮');
      backend.endRun(sessionA.id);

      backend.startRun(sessionB.id, 'run-b-1');
      backend.appendOwnerMessage(sessionB.id, '会话 B 普通消息');
      backend.endRun(sessionB.id);

      const shell = createTestShell(backend);
      let capturedQc: QueryClient | null = null;
      let setActiveSid!: (nextSid: string) => void;
      function SwitchableView() {
        capturedQc = useQueryClient();
        const [sid, setSid] = useState(sessionA.id);
        setActiveSid = setSid;
        return <SessionView sessionId={sid} />;
      }

      renderWithProviders(<SwitchableView />, {
        route: `/s/${sessionA.id}`,
        shell,
      });

      await screen.findByTestId('in-session-decision-card');
      const activeIO = () =>
        instances.find((inst) => !inst.disconnected && inst.targets.size > 0);
      await waitFor(() => {
        expect(activeIO()).toBeDefined();
      });

      // 1. Session A 滚离 -> 胶囊出现
      act(() => {
        activeIO()?.trigger(false);
      });
      expect(
        await screen.findByTestId('scrolled-away-decision-pill'),
      ).toHaveTextContent('1 条待你决定 · 跳回提问');

      // 2. 切往 Session B（同一 SessionView 实例直接换 sessionId，不换 key）-> 胶囊立即隐藏
      act(() => {
        setActiveSid(sessionB.id);
      });
      await screen.findByText('会话 B 普通消息');
      expect(screen.queryByTestId('scrolled-away-decision-pill')).toBeNull();

      // 3. 切回已缓存的 Session A -> 父组件不再用 useEffect 覆写清空，滚离胶囊正常重现
      act(() => {
        setActiveSid(sessionA.id);
      });
      await screen.findByTestId('in-session-decision-card');
      await waitFor(() => {
        expect(activeIO()).toBeDefined();
      });
      act(() => {
        activeIO()?.trigger(false);
      });
      expect(
        await screen.findByTestId('scrolled-away-decision-pill'),
      ).toHaveTextContent('1 条待你决定 · 跳回提问');

      // 4. 在顶部前插更早的历史记录（item.key 变化、索引位移）-> virtualRangeKey 刷新重建 Observer，不再持有陈旧锚点
      const ioCountBeforePrepend = instances.length;
      const qc = capturedQc as QueryClient | null;
      if (!qc) throw new Error('expected QueryClient');
      const existingRecords = backend.recordsOf(sessionA.id);
      const prependedRecord = {
        seq: 0,
        kind: 'item' as const,
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [{ type: 'output_text', text: '更早的历史前插记录' }],
          },
          meta: { at: '2026-12-22T07:59:00.000Z' },
        },
      };
      act(() => {
        qc.setQueryData(['transcript', sessionA.id], {
          records: [prependedRecord, ...existingRecords],
          has_more_before: false,
          first_seq: 0,
          last_seq: existingRecords.at(-1)?.seq ?? 1,
        });
      });
      await screen.findByText('更早的历史前插记录');
      await waitFor(() => {
        expect(instances.length).toBeGreaterThan(ioCountBeforePrepend);
      });
      act(() => {
        activeIO()?.trigger(true);
      });
      await waitFor(() => {
        expect(screen.queryByTestId('scrolled-away-decision-pill')).toBeNull();
      });
    } finally {
      globalThis.IntersectionObserver = OriginalIO;
    }
  });

  it('P1-2: decouples upload failure from form submit retry and submits attachments atomically via resolveInboxItem with Idempotency-Key reuse', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '附件上传隔离与幂等重试' });
    const workItemId = 'witem_att_retry_1';
    backend.workItems.unshift({
      id: workItemId,
      owner_bot_id: SEED_BOT_IDS.devLead,
      owner_bot_name: 'Dev Lead',
      parent_item_id: null,
      depth: 0,
      title: '附件决策任务',
      description: '',
      done_means: '',
      status: 'needs_you',
      priority: 'p1',
      project_id: null,
      worktree_id: null,
      session_id: session.id,
      swarm_task_id: null,
      pending_inbox_count: 1,
      pending_inbox_ids: ['inb_att_retry_1'],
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
      created_at: '2026-12-22T09:00:00.000Z',
      updated_at: '2026-12-22T09:00:00.000Z',
    });
    backend.inbox.unshift({
      id: 'inb_att_retry_1',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-att-1',
      title: '请附截图确认是否放行？',
      summary: '',
      payload: {
        work_item_id: workItemId,
        question: '请附截图确认是否放行？',
        options: [{ id: 'ship', label: '确认放行', recommended: true }],
      },
      resolution: null,
      created_at: '2026-12-22T09:00:01.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });
    backend.startRun(session.id, 'run-att-1');
    backend.appendOwnerMessage(session.id, '准备上传截图');
    backend.endRun(session.id);

    const user = userEvent.setup();
    open(backend, session.id);

    const card = await screen.findByTestId('in-session-decision-card');
    const fileInput = screen.getByTestId<HTMLInputElement>(
      'decision-attachment-file-input',
    );

    // 1. 附件上传失败：仅展示独立上传错误，绝不展示表单重试按钮，点击重新选择不触发 resolveInboxItem
    backend.failNext(
      (req) =>
        req.method === 'POST' &&
        req.path === `/v1/items/${workItemId}/attachments`,
      { status: 500, code: 'A0001' },
    );
    const badFile = new File(['broken'], 'broken.png', { type: 'image/png' });
    await user.upload(fileInput, badFile);

    expect(
      await within(card).findByTestId('decision-attachment-error'),
    ).toBeInTheDocument();
    expect(within(card).queryByTestId('decision-retry-btn')).toBeNull();
    await user.click(within(card).getByTestId('decision-attachment-retry-btn'));
    expect(
      backend.requests.some(
        (req) => req.path === '/v1/inbox/inb_att_retry_1/resolve',
      ),
    ).toBe(false);

    // 2. 再次上传成功自动清除上传错误
    const goodFile = new File(['ok-proof'], 'proof.png', { type: 'image/png' });
    await user.upload(fileInput, goodFile);
    await waitFor(() => {
      expect(
        within(card).queryByTestId('decision-attachment-error'),
      ).toBeNull();
      expect(
        within(card).getByTestId('decision-draft-attachments'),
      ).toHaveTextContent('proof.png');
    });

    // 3. 原子附件提交：resolveInboxItem 携带 attachments[] 一次落盘（不拆双请求写 /comments），
    //    首次遇 500 失败后点重试严格复用同一 Idempotency-Key 与同一 attachments[]，最终一次收敛
    backend.failNext(
      (req) =>
        req.method === 'POST' &&
        req.path === '/v1/inbox/inb_att_retry_1/resolve',
      { status: 500, code: 'A0001' },
    );
    await user.click(within(card).getByTestId('decision-option-ship'));
    await waitFor(() => {
      expect(
        within(card).getByTestId('decision-submit-error'),
      ).toBeInTheDocument();
    });
    const firstResolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' &&
        req.path === '/v1/inbox/inb_att_retry_1/resolve',
    );
    const firstIdemKey =
      firstResolveReq?.headers?.['idempotency-key'] ??
      firstResolveReq?.headers?.['Idempotency-Key'];
    expect(firstIdemKey).toBeTruthy();
    const firstBody = firstResolveReq?.body as
      Record<string, unknown> | undefined;
    expect(firstBody).toMatchObject({
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: ['ship'],
      decided_via: 'app',
      expected_revision: 1,
    });
    expect(Array.isArray(firstBody?.attachments)).toBe(true);
    expect((firstBody?.attachments as string[]).length).toBe(1);

    await user.click(within(card).getByTestId('decision-retry-btn'));
    await waitFor(() => {
      expect(
        backend.inbox.find((item) => item.id === 'inb_att_retry_1')?.state,
      ).toBe('resolved');
    });

    const resolvePosts = backend.requests.filter(
      (req) =>
        req.method === 'POST' &&
        req.path === '/v1/inbox/inb_att_retry_1/resolve',
    );
    expect(resolvePosts).toHaveLength(2);
    expect(
      resolvePosts[1]?.headers?.['idempotency-key'] ??
        resolvePosts[1]?.headers?.['Idempotency-Key'],
    ).toBe(firstIdemKey);
    const secondBody = resolvePosts[1]?.body as
      Record<string, unknown> | undefined;
    expect(secondBody?.attachments).toEqual(firstBody?.attachments);
    // 原子单请求提交：全程 0 次额外 /comments 写入
    expect(
      backend.requests.filter(
        (req) =>
          req.method === 'POST' &&
          req.path === `/v1/items/${workItemId}/comments`,
      ),
    ).toHaveLength(0);
  });

  it('P1-2b: keeps draft and mints a fresh Idempotency-Key on 409 IDEMPOTENCY_CONFLICT instead of treating it as answered elsewhere', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '幂等冲突保稿回归' });
    backend.inbox.unshift({
      id: 'inb_idem_card_1',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-idem-1',
      title: '确认重试保稿？',
      summary: '',
      payload: {
        question: '确认重试保稿？',
        multi_select: true,
        options: [{ id: 'go', label: '继续发布', recommended: true }],
      },
      resolution: null,
      created_at: '2026-12-22T09:10:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });
    backend.startRun(session.id, 'run-idem-1');
    backend.appendOwnerMessage(session.id, '准备发布');
    backend.endRun(session.id);

    const user = userEvent.setup();
    open(backend, session.id);

    const card = await screen.findByTestId('in-session-decision-card');
    await user.click(within(card).getByTestId('decision-option-go'));
    await user.type(
      within(card).getByTestId('decision-reply-input'),
      '保留输入草稿',
    );

    backend.failNext(
      (req) =>
        req.method === 'POST' &&
        req.path === '/v1/inbox/inb_idem_card_1/resolve',
      { status: 409, code: 'IDEMPOTENCY_CONFLICT' },
    );
    await user.click(within(card).getByTestId('decision-submit-btn'));

    // 409 IDEMPOTENCY_CONFLICT 保持可重试错误态与草稿，绝不误收敛为他端已答回执
    expect(
      await within(card).findByTestId('decision-submit-error'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('in-session-decision-receipt')).toBeNull();
    expect(within(card).getByTestId('decision-reply-input')).toHaveValue(
      '保留输入草稿',
    );

    await user.click(within(card).getByTestId('decision-retry-btn'));
    await waitFor(() => {
      expect(
        backend.inbox.find((item) => item.id === 'inb_idem_card_1')?.state,
      ).toBe('resolved');
    });

    const resolveReqs = backend.requests.filter(
      (req) =>
        req.method === 'POST' &&
        req.path === '/v1/inbox/inb_idem_card_1/resolve',
    );
    expect(resolveReqs).toHaveLength(2);
    const key1 =
      resolveReqs[0]?.headers?.['idempotency-key'] ??
      resolveReqs[0]?.headers?.['Idempotency-Key'];
    const key2 =
      resolveReqs[1]?.headers?.['idempotency-key'] ??
      resolveReqs[1]?.headers?.['Idempotency-Key'];
    expect(key1).toBeTruthy();
    expect(key2).toBeTruthy();
    expect(key2).not.toBe(key1);
  });

  it('P1-3: clears failed single-select option before free-text submission and isolates LiveDecisionCard state across approval.id changes', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '单选失败退回自由文本与跨卡隔离',
    });
    backend.inbox.unshift(
      {
        id: 'inb_iso_1',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: session.id,
        run_id: 'run-iso-1',
        title: '第一题：是否立即切换？',
        summary: '',
        payload: {
          question: '第一题：是否立即切换？',
          options: [
            { id: 'opt_a', label: '立即切换', recommended: true },
            { id: 'opt_b', label: '延后切换', recommended: false },
          ],
        },
        resolution: null,
        created_at: '2026-12-22T10:00:00.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
      {
        id: 'inb_iso_2',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: session.id,
        run_id: 'run-iso-2',
        title: '第二题：确认回滚窗口？',
        summary: '',
        payload: {
          question: '第二题：确认回滚窗口？',
          options: [{ id: 'opt_c', label: '保留 24h', recommended: true }],
        },
        resolution: null,
        created_at: '2026-12-22T10:01:00.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
    );

    const user = userEvent.setup();
    const shell = createTestShell(backend);
    let setActiveApprovalId!: (nextId: string) => void;
    function SwitchableApprovalCard() {
      const [approvalId, setApprovalId] = useState('inb_iso_1');
      setActiveApprovalId = setApprovalId;
      return (
        <ApprovalCallCard approvalId={approvalId} tool="ask_user" args="{}" />
      );
    }
    renderWithProviders(<SwitchableApprovalCard />, { shell });

    const card1 = await screen.findByTestId('in-session-decision-card');
    // 1. 单选点击 opt_a 触发 500 失败
    backend.failNext(
      (req) =>
        req.method === 'POST' && req.path === '/v1/inbox/inb_iso_1/resolve',
      { status: 500, code: 'A0001' },
    );
    await user.click(within(card1).getByTestId('decision-option-opt_a'));
    await waitFor(() => {
      expect(
        within(card1).getByTestId('decision-submit-error'),
      ).toBeInTheDocument();
    });

    // 2. 切换 approvalId 至 inb_iso_2 -> 内部错误态与草稿彻底隔离，不串台
    await user.type(
      within(card1).getByTestId('decision-reply-input'),
      '第一题草稿',
    );
    act(() => {
      setActiveApprovalId('inb_iso_2');
    });
    const card2 = await screen.findByTestId('in-session-decision-card');
    expect(card2).toHaveTextContent('第二题：确认回滚窗口？');
    expect(within(card2).queryByTestId('decision-submit-error')).toBeNull();
    expect(within(card2).getByTestId('decision-reply-input')).toHaveValue('');

    // 3. 切回 inb_iso_1，复现单选失败后改输自由文本按 Enter 提交 -> 绝不夹带失败的 opt_a
    act(() => {
      setActiveApprovalId('inb_iso_1');
    });
    const card1Again = await screen.findByTestId('in-session-decision-card');
    backend.failNext(
      (req) =>
        req.method === 'POST' && req.path === '/v1/inbox/inb_iso_1/resolve',
      { status: 500, code: 'A0001' },
    );
    await user.click(within(card1Again).getByTestId('decision-option-opt_a'));
    await waitFor(() => {
      expect(
        within(card1Again).getByTestId('decision-submit-error'),
      ).toBeInTheDocument();
    });

    await user.type(
      within(card1Again).getByTestId('decision-reply-input'),
      '改为自定义方案 C{Enter}',
    );
    await waitFor(() => {
      expect(backend.inbox.find((item) => item.id === 'inb_iso_1')?.state).toBe(
        'resolved',
      );
    });

    const resolveReqs = backend.requests.filter(
      (req) =>
        req.method === 'POST' && req.path === '/v1/inbox/inb_iso_1/resolve',
    );
    const lastBody = resolveReqs.at(-1)?.body as Record<string, unknown>;
    expect(lastBody).toMatchObject({
      kind: 'choice',
      decision: 'selected',
      note: '改为自定义方案 C',
    });
    expect('selected_option_ids' in lastBody).toBe(false);
  });

  it('P1-4: enforces fail-closed pending query, browser_handoff keycap suppression, and exclusive 1–9 shortcut ownership across multiple pending choice cards', async () => {
    const user = userEvent.setup();

    // 1. Fail-Closed：pending 列表失败未就绪、仅 history 返回 choice 时，禁止显示 1–9 键帽并禁键
    const backendFailClosed = new FakeBackend();
    const sFail = backendFailClosed.addSession({ title: 'Fail-Closed 回归' });
    backendFailClosed.inbox.unshift({
      id: 'inb_fail_closed',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: sFail.id,
      run_id: 'run-fc-1',
      title: 'pending 未知时严禁抢跑快捷键？',
      summary: '',
      payload: {
        question: 'pending 未知时严禁抢跑快捷键？',
        options: [{ id: 'go', label: '继续', recommended: true }],
      },
      resolution: null,
      created_at: '2026-12-22T11:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });
    // React Query 在新 observer（如子卡片 ApprovalCallCard）挂载时会自动重拉 error 态查询，
    // 连续注入失败确保 pending 查询全程保持 error（status !== 'ready'）。
    for (let i = 0; i < 4; i += 1) {
      backendFailClosed.failNext(
        (req) =>
          req.path === '/v1/inbox' && req.query.get('state') === 'pending',
        { status: 500, code: 'A0001' },
      );
    }
    backendFailClosed.startRun(sFail.id, 'run-fc-1');
    backendFailClosed.appendOwnerMessage(sFail.id, '测试 fail-closed');
    backendFailClosed.endRun(sFail.id);

    const { unmount: unmountFailClosed } = open(backendFailClosed, sFail.id);
    const fcCard = await screen.findByTestId('in-session-decision-card');
    expect(within(fcCard).queryByTestId('decision-option-kbd-1')).toBeNull();
    act(() => {
      if (document.activeElement instanceof HTMLElement) {
        document.activeElement.blur();
      }
    });
    await user.keyboard('1');
    expect(
      backendFailClosed.requests.some(
        (req) => req.path === '/v1/inbox/inb_fail_closed/resolve',
      ),
    ).toBe(false);
    unmountFailClosed();

    // 2. browser_handoff 共存：同会话存在浏览器接管（.security-surface）时隐藏 1–9 键帽并禁键
    const backendHandoff = new FakeBackend();
    const sHandoff = backendHandoff.addSession({
      title: 'Browser Handoff 互斥',
    });
    backendHandoff.inbox.unshift(
      {
        id: 'inb_bh_choice',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: sHandoff.id,
        run_id: 'run-bh-1',
        title: '接管期间不可触发 1–9？',
        summary: '',
        payload: {
          question: '接管期间不可触发 1–9？',
          options: [{ id: 'ok', label: '确认', recommended: true }],
        },
        resolution: null,
        created_at: '2026-12-22T11:10:00.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
      {
        id: 'inb_bh_handoff',
        kind: 'browser_handoff',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: sHandoff.id,
        run_id: 'run-bh-1',
        title: '请完成登录验证',
        summary: 'Login required',
        payload: {
          browser_tab_id: 'btab_1',
          reason: 'login',
          origin: 'https://accounts.example.com',
        },
        resolution: null,
        created_at: '2026-12-22T11:10:01.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
    );
    backendHandoff.startRun(sHandoff.id, 'run-bh-1');
    backendHandoff.appendOwnerMessage(sHandoff.id, '测试浏览器接管互斥');
    backendHandoff.endRun(sHandoff.id);

    const { unmount: unmountHandoff } = open(backendHandoff, sHandoff.id);
    const bhCard = await screen.findByTestId('in-session-decision-card');
    await screen.findByTestId('transcript-browser-handoff-row');
    expect(within(bhCard).queryByTestId('decision-option-kbd-1')).toBeNull();
    act(() => {
      if (document.activeElement instanceof HTMLElement) {
        document.activeElement.blur();
      }
    });
    await user.keyboard('1');
    expect(
      backendHandoff.requests.some(
        (req) => req.path === '/v1/inbox/inb_bh_choice/resolve',
      ),
    ).toBe(false);
    unmountHandoff();

    // 3. 多张待决 choice 卡：仅最新可视待决卡持有 1–9 键帽并响应按键，绝不让旧卡抢答
    const backendMulti = new FakeBackend();
    const sMulti = backendMulti.addSession({ title: '多决策卡防旧卡抢答' });
    backendMulti.inbox.unshift(
      {
        id: 'inb_multi_new',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: sMulti.id,
        run_id: 'run-mc-2',
        title: '最新待决卡 B',
        summary: '',
        payload: {
          question: '最新待决卡 B',
          options: [{ id: 'b1', label: '最新选项 B1', recommended: true }],
        },
        resolution: null,
        created_at: '2026-12-22T11:20:05.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
      {
        id: 'inb_multi_old',
        kind: 'choice',
        state: 'pending',
        bot_id: SEED_BOT_IDS.devLead,
        session_id: sMulti.id,
        run_id: 'run-mc-1',
        title: '较早待决卡 A',
        summary: '',
        payload: {
          question: '较早待决卡 A',
          options: [{ id: 'a1', label: '较早选项 A1', recommended: true }],
        },
        resolution: null,
        created_at: '2026-12-22T11:20:00.000Z',
        resolved_at: null,
        expires_at: null,
        revision: 1,
      },
    );
    backendMulti.startRun(sMulti.id, 'run-mc-1');
    backendMulti.appendOwnerMessage(sMulti.id, '第一轮提问');
    backendMulti.endRun(sMulti.id);
    backendMulti.startRun(sMulti.id, 'run-mc-2');
    backendMulti.appendOwnerMessage(sMulti.id, '第二轮提问');
    backendMulti.endRun(sMulti.id);

    open(backendMulti, sMulti.id);
    const cards = await screen.findAllByTestId('in-session-decision-card');
    expect(cards).toHaveLength(2);
    const oldCard = cards.find(
      (el) => el.getAttribute('data-inbox-id') === 'inb_multi_old',
    );
    const newCard = cards.find(
      (el) => el.getAttribute('data-inbox-id') === 'inb_multi_new',
    );
    if (!oldCard || !newCard) throw new Error('expected both choice cards');

    // 旧卡不显示 1–9 键帽，仅最新卡显示
    expect(within(oldCard).queryByTestId('decision-option-kbd-1')).toBeNull();
    expect(
      within(newCard).getByTestId('decision-option-kbd-1'),
    ).toHaveTextContent('1');

    // 移出 SessionComposer 自动焦点后按数字键 1：仅提交最新卡 B，绝不让先挂载的旧卡 A 抢答
    act(() => {
      if (document.activeElement instanceof HTMLElement) {
        document.activeElement.blur();
      }
    });
    await user.keyboard('1');
    await waitFor(() => {
      expect(
        backendMulti.inbox.find((item) => item.id === 'inb_multi_new')?.state,
      ).toBe('resolved');
    });
    expect(
      backendMulti.inbox.find((item) => item.id === 'inb_multi_old')?.state,
    ).toBe('pending');
  });
});
