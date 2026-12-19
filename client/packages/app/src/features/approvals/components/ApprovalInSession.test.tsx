import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { NeedsYouInlinePrompt } from './NeedsYouInlinePrompt';

import { SessionView } from '@/features/session';
import type { InboxItem } from '@/lib/api';
import { getPrefsState } from '@/store/prefs';
import { getWorkbenchState } from '@/store/workbench';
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
      within(prompt).getByTestId('needs-you-inline-pill'),
    ).toHaveTextContent('Needs you');
    expect(within(prompt).getByText('选择发布基线策略？')).toBeInTheDocument();
    expect(screen.queryByTestId('approval-call-card')).toBeNull();
    expect(screen.queryByTestId('needs-you-decision-card')).toBeNull();

    await user.click(within(prompt).getByTestId('needs-you-inline-open-btn'));
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe('items');
    expect(getWorkbenchState().selectedItemId).toBe('item-choice-42');

    // Resolved choice converges to permanent single-line record with View button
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

  it('renders standalone ello ask (kind === choice without item_id) inline on monochrome .security-surface, resolves in place without Open button, and anchors after its source turn', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '独立 ello ask 决策演示' });
    const standaloneChoice: InboxItem = {
      id: 'inb_01STANDALONE',
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-ask-1',
      title: '演示前 3 项已跑通。接下来想体验哪个功能？',
      summary: '请在聊天流里直接选择',
      payload: {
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

    // 构造两轮对话：决策卡归属 run-ask-1（Turn 1），后续还有 Turn 2，验证卡片锚定在 Turn 1 后而非滞留底部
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

    // 1. 绝不渲染 NeedsYouInlinePrompt / Open 按钮，不把 inb_01STANDALONE 塞进 selectItem
    const choiceCard = await screen.findByTestId('inline-choice-card');
    expect(choiceCard).toHaveClass('security-surface');
    expect(screen.queryByTestId('needs-you-inline-prompt')).toBeNull();
    expect(screen.queryByTestId('needs-you-inline-open-btn')).toBeNull();
    expect(screen.queryByTestId('transcript-live-approvals')).toBeNull();
    expect(getWorkbenchState().selectedItemId).not.toBe('inb_01STANDALONE');

    // 2. 锚定位置：位于 Turn 1 之后、Turn 2 之前
    const turn1Text = await screen.findByText('第一轮演示汇报已完成。');
    const turn2Text = await screen.findByText('第二轮后续回复正文。');
    expect(
      Boolean(
        turn1Text.compareDocumentPosition(choiceCard) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(
      Boolean(
        choiceCard.compareDocumentPosition(turn2Text) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);

    // 3. 默认推荐项清晰标注，支持改选、附带说明并提交裁决
    expect(
      within(choiceCard).getByTestId('inline-choice-recommended-browser'),
    ).toHaveTextContent('推荐');
    await user.click(
      within(choiceCard).getByTestId('inline-choice-option-terminal'),
    );
    await user.type(
      within(choiceCard).getByTestId('inline-choice-note'),
      '先看终端输出',
    );
    await user.click(within(choiceCard).getByTestId('inline-choice-submit'));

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
      selected_option_ids: ['terminal'],
      note: '先看终端输出',
      decided_via: 'app',
      expected_revision: 1,
    });

    // 4. 答复后原位收敛为安静单行，且不含 Open / View 按钮
    const resolvedLine = await screen.findByTestId('inline-choice-resolved');
    expect(resolvedLine).toHaveTextContent('已答复');
    expect(resolvedLine).toHaveTextContent('内置终端 · 先看终端输出');
    expect(screen.queryByTestId('needs-you-inline-view-btn')).toBeNull();
    expect(screen.queryByTestId('needs-you-inline-open-btn')).toBeNull();
  });

  it('guards InlineChoiceCard note input against IME composition Enter and caps 30-char ULID badge width', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: 'IME 与窄宽 ULID 测试' });
    const longUlid = 'inb_01MA5WQPWR7RW9HCXZ9YYB7YJF';
    backend.inbox.unshift({
      id: longUlid,
      kind: 'choice',
      state: 'pending',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: session.id,
      run_id: 'run-ime-1',
      title: '确认是否启用中文输入法组字保护？',
      summary: '',
      payload: {
        question: '确认是否启用中文输入法组字保护？',
        options: [
          { id: 'yes', label: '启用保护', recommended: true },
          { id: 'no', label: '保持现状', recommended: false },
        ],
      },
      resolution: null,
      created_at: '2026-12-19T08:10:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });
    backend.startRun(session.id, 'run-ime-1');
    backend.appendOwnerMessage(session.id, '测试组字');
    backend.endRun(session.id);

    open(backend, session.id);

    const card = await screen.findByTestId('inline-choice-card');
    const idBadge = within(card).getByTestId('inline-choice-id-badge');
    expect(idBadge).toHaveAttribute('title', `#${longUlid}`);
    expect(idBadge).toHaveClass('max-w-[110px]');

    const noteInput = within(card).getByTestId('inline-choice-note');
    fireEvent.change(noteInput, { target: { value: 'zhongwen' } });

    // 模拟中文 IME 组字确认 Enter（isComposing: true / keyCode: 229）：绝不可误触提交
    fireEvent.keyDown(noteInput, {
      key: 'Enter',
      isComposing: true,
      keyCode: 229,
    });
    expect(
      backend.requests.filter(
        (req) =>
          req.method === 'POST' && req.path === `/v1/inbox/${longUlid}/resolve`,
      ),
    ).toHaveLength(0);
    expect(backend.inbox.find((item) => item.id === longUlid)?.state).toBe(
      'pending',
    );

    // 组字结束后的普通 Enter 正常提交并同步刷新 bots 缓存
    fireEvent.keyDown(noteInput, {
      key: 'Enter',
      isComposing: false,
      keyCode: 13,
    });
    await waitFor(() => {
      expect(backend.inbox.find((item) => item.id === longUlid)?.state).toBe(
        'resolved',
      );
    });
    expect(
      await screen.findByTestId('inline-choice-resolved'),
    ).toHaveTextContent('启用保护 · zhongwen');
  });

  it('C20 R5.6: NeedsYouInlinePrompt renders single-line [Needs you] [Open], opens right panel items tab, and converges when resolved', async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const { unmount } = renderWithProviders(
      <NeedsYouInlinePrompt
        itemId="item-188"
        title="是否合入 PR #96 R2 重构？"
        onOpen={onOpen}
      />,
    );

    expect(screen.getByTestId('needs-you-inline-pill')).toHaveTextContent(
      'Needs you',
    );
    expect(screen.getByText('是否合入 PR #96 R2 重构？')).toBeInTheDocument();

    await user.click(screen.getByTestId('needs-you-inline-open-btn'));
    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().activeTab).toBe('items');
    expect(onOpen).toHaveBeenCalledWith('item-188');

    unmount();
    renderWithProviders(
      <NeedsYouInlinePrompt
        itemId="item-188"
        title="是否合入 PR #96 R2 重构？"
        resolvedAnswer="确认直接合入"
        onOpen={onOpen}
      />,
    );
    const resolved = screen.getByTestId('needs-you-inline-resolved');
    expect(resolved).toHaveTextContent('已答复');
    expect(resolved).toHaveTextContent('确认直接合入');
    expect(screen.getByTestId('needs-you-inline-view-btn')).toHaveTextContent(
      'View',
    );
  });
});
