import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import { act, cleanup, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { NeedsYouInlinePrompt } from './NeedsYouInlinePrompt';

import { SessionView } from '@/features/session';
import type { InboxItem } from '@/lib/api';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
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

  it('routes kind === choice in transcript to single-line NeedsYouInlinePrompt and opens right panel item', async () => {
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
      summary: '请在右栏确认发布分支策略',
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

    const prompt = await screen.findByTestId('needs-you-inline-prompt');
    expect(
      within(prompt).getByTestId('needs-you-inline-label'),
    ).toHaveTextContent('Needs you');
    expect(within(prompt).getByText('选择发布基线策略？')).toBeInTheDocument();
    expect(screen.queryByTestId('approval-call-card')).toBeNull();
    expect(screen.queryByTestId('inline-choice-card')).toBeNull();
    expect(screen.queryByTestId('needs-you-decision-card')).toBeNull();

    // 整行按钮点击即打开右栏并选中关联 WorkItem（清空 selectedInboxId）
    await user.click(prompt);
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe('info');
    expect(getWorkbenchState().selectedItemId).toBe('item-choice-42');
    expect(getWorkbenchState().selectedInboxId).toBeNull();

    // Resolved choice converges to permanent single-line clickable record
    choiceItem.state = 'resolved';
    choiceItem.resolution = {
      kind: 'choice',
      answer: '直接基于 Batch 4 HEAD 施工',
    };
    unmount();
    open(backend, session.id);
    const resolved = await screen.findByTestId('needs-you-inline-resolved');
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

  it('renders auto-bound ello ask (kind === choice with work_item_id) as single-line NeedsYouInlinePrompt anchored after its source turn, opens right-sidebar ItemDetailView via selectItem, and converges in place when resolved', async () => {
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
      summary: '请在右栏直接选择',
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

    // 构造两轮对话：决策条归属 run-ask-1（Turn 1），后续还有 Turn 2，验证永久原位锚定在 Turn 1 后而非跳底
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
    const { unmount } = open(backend, session.id);

    // 1. 对话流内绝不出现 InlineChoiceCard 多选表单，统一收口为极简单行 NeedsYouInlinePrompt
    const promptRow = await screen.findByTestId('needs-you-inline-prompt');
    expect(screen.queryByTestId('inline-choice-card')).toBeNull();
    expect(screen.queryByTestId('transcript-live-approvals')).toBeNull();
    expect(
      within(promptRow).getByTestId('needs-you-inline-label'),
    ).toHaveTextContent('Needs you');
    expect(promptRow).toHaveTextContent(
      '演示前 3 项已跑通。接下来想体验哪个功能？',
    );

    // 2. 永久原位锚定：位于 Turn 1 之后、Turn 2 之前
    const turn1Text = await screen.findByText('第一轮演示汇报已完成。');
    const turn2Text = await screen.findByText('第二轮后续回复正文。');
    expect(
      Boolean(
        turn1Text.compareDocumentPosition(promptRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(
      Boolean(
        promptRow.compareDocumentPosition(turn2Text) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);

    // 3. 点击整行打开右栏，切回 Home 并选中绑定的 WorkItem（绝不设置 selectedInboxId）
    await user.click(promptRow);
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe('info');
    expect(getWorkbenchState().inspectorTab).toBe('home');
    expect(getWorkbenchState().selectedItemId).toBe('witem_01AUTO_ASK');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
    expect(promptRow).toHaveAttribute('data-active', 'true');

    // 4. 在右栏答复后，原位收敛为安静单行 ✓ 已答复 · <标题> → <答案>，且仍锚定在 Turn 1 与 Turn 2 之间
    standaloneChoice.state = 'resolved';
    standaloneChoice.resolution = {
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: ['terminal'],
      note: '先看终端输出',
    };
    standaloneChoice.resolved_at = '2026-12-19T08:01:00.000Z';
    unmount();
    open(backend, session.id);

    const resolvedRow = await screen.findByTestId('needs-you-inline-resolved');
    expect(resolvedRow).toHaveTextContent('已答复');
    expect(resolvedRow).toHaveTextContent('内置终端 · 先看终端输出');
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

    // 点击已答复单行仍可在右栏打开对应 WorkItem 详情回看决策记录
    act(() => {
      resetWorkbenchState();
    });
    await user.click(resolvedRow);
    expect(getWorkbenchState().selectedItemId).toBe('witem_01AUTO_ASK');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
  });

  it('NeedsYouInlinePrompt always routes to right-panel Home / ItemDetailView and never sets selectedInboxId', async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const { unmount } = renderWithProviders(
      <NeedsYouInlinePrompt
        itemId="item-188"
        title="是否合入 PR #96 R2 重构？"
        onOpen={onOpen}
      />,
    );

    const prompt = screen.getByTestId('needs-you-inline-prompt');
    expect(
      within(prompt).getByTestId('needs-you-inline-label'),
    ).toHaveTextContent('Needs you');
    expect(screen.getByText('是否合入 PR #96 R2 重构？')).toBeInTheDocument();

    await user.click(prompt);
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe('info');
    expect(getWorkbenchState().inspectorTab).toBe('home');
    expect(getWorkbenchState().selectedItemId).toBe('item-188');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
    expect(onOpen).toHaveBeenCalledWith('item-188');

    unmount();
    onOpen.mockClear();
    renderWithProviders(
      <NeedsYouInlinePrompt
        itemId="witem_01SOLO_PROMPT"
        inboxId="inb_01SOLO_PROMPT"
        title="是否保留热环境？"
        resolvedAnswer="确认直接合入"
        onOpen={onOpen}
      />,
    );
    const resolved = screen.getByTestId('needs-you-inline-resolved');
    expect(resolved).toHaveTextContent('已答复');
    expect(resolved).toHaveTextContent('确认直接合入');
    await user.click(resolved);
    expect(getWorkbenchState().selectedItemId).toBe('witem_01SOLO_PROMPT');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
    expect(onOpen).toHaveBeenCalledWith('witem_01SOLO_PROMPT');
  });

  it('keeps NeedsYouInlinePrompt mounted without disappearing during the race window where pendingQuery empties before historyQuery refetches', async () => {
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

    // 1. 初始渲染待决单行
    expect(
      await screen.findByTestId('needs-you-inline-prompt'),
    ).toHaveTextContent('竞态窗口内不能从对话流闪烁消失？');

    // 2. 精确复现竞态窗口：pendingQuery 已先清空返回 []，而 historyQuery 仍暂存旧的 state: 'pending'
    let disappeared = false;
    const observer = new MutationObserver(() => {
      const hasPrompt =
        container.querySelector('[data-testid="needs-you-inline-prompt"]') !==
          null ||
        container.querySelector('[data-testid="needs-you-inline-resolved"]') !==
          null;
      if (!hasPrompt) {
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
      expect(screen.getByTestId('needs-you-inline-prompt')).toBeInTheDocument();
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
});
