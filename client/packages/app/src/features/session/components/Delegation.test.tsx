import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { Route, Routes, useNavigate, useParams } from 'react-router';
import { describe, expect, it, vi } from 'vitest';

import type { DelegationStep } from '../model/steps';

import { SessionView } from './SessionView';
import {
  DelegationCard,
  DelegationStreamGroup,
} from './transcript/DelegationCard';

import { registerNavigator } from '@/lib/navigation';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

vi.mock('sonner', () => ({
  toast: Object.assign(vi.fn(), { error: vi.fn() }),
}));

function SessionRoute() {
  const { sessionId } = useParams();
  if (!sessionId) throw new Error('missing sessionId param');
  return <SessionView key={sessionId} sessionId={sessionId} />;
}

function Routed() {
  const go = useNavigate();
  useEffect(
    () => registerNavigator((to, options) => void go(to, options)),
    [go],
  );
  return (
    <Routes>
      <Route path="/s/:sessionId" element={<SessionRoute />} />
    </Routes>
  );
}

function open(backend: FakeBackend, id: string) {
  return renderWithProviders(<Routed />, {
    route: `/s/${id}`,
    shell: createTestShell(backend),
  });
}

function delegated(backend: FakeBackend) {
  const parent = backend.addSession({ title: '整理 PDF' });
  const child = backend.addSession({
    title: '按月份归档 inbox 里的 PDF',
    parent_session_id: parent.id,
    session_kind: 'delegation',
  });
  backend.startRun(parent.id);
  backend.appendItem(parent.id, {
    type: 'function_call',
    call_id: 'call_del_1',
    name: 'delegate',
    arguments: JSON.stringify({
      agent: 'coder',
      task: '按月份归档 inbox 里的 PDF\n不要删原文件',
    }),
  });
  backend.appendItem(
    parent.id,
    {
      type: 'function_call_output',
      call_id: 'call_del_1',
      output: JSON.stringify({ child_session_id: child.id }),
    },
    { outcome: 'success' },
  );
  backend.endRun(parent.id);
  backend.startRun(child.id, 'run-child-1');
  backend.appendOwnerMessage(
    child.id,
    '按月份归档 inbox 里的 PDF\n不要删原文件',
  );
  return { parent: parent.id, child: child.id };
}

describe('delegation UI', () => {
  it('renders delegate call as an outgoing Handed to stream row with direct bot link', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    open(backend, parent);
    const row = await screen.findByTestId('delegation-stream-row');
    expect(within(row).getByTestId('delegation-verb')).toHaveTextContent(
      'Handed to',
    );
    const link = within(row).getByTestId('delegation-bot-link');
    expect(link).toHaveTextContent('coder');
    expect(link).not.toHaveTextContent('@coder');
    expect(link).toHaveAttribute('href', `/s/${child}`);
    expect(
      within(row).getByText(/按月份归档 inbox 里的 PDF/),
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^delegate/ })).toBeNull();
  });

  it('shows a failed delegate call without a link and reveals error in silent drawer', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    const parent = backend.addSession();
    backend.startRun(parent.id);
    backend.appendItem(parent.id, {
      type: 'function_call',
      call_id: 'c1',
      name: 'delegate',
      arguments: JSON.stringify({ agent: 'nobody', task: '做点事' }),
    });
    backend.appendItem(
      parent.id,
      { type: 'function_call_output', call_id: 'c1', output: '没有这个 Agent' },
      { outcome: 'failed' },
    );
    open(backend, parent.id);
    const row = await screen.findByTestId('delegation-stream-row');
    expect(within(row).getByTestId('delegation-bot-name')).toHaveTextContent(
      'nobody',
    );
    expect(within(row).queryByRole('link')).toBeNull();
    await user.click(within(row).getByTestId('delegation-row-toggle'));
    expect(within(row).getByText(/分派失败：没有这个 Agent/)).toBeVisible();
  });

  it('renders child session breadcrumb, full interactive composer, and supports cancel confirmation', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend);
    const user = userEvent.setup();
    open(backend, child);
    const crumbs = await screen.findByRole('navigation', { name: '位置' });
    expect(
      await within(crumbs).findByRole('link', { name: '整理 PDF' }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole('textbox', { name: '消息' }),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(
        '这是分派出去的子任务会话，要调整请返回父会话继续对话。',
      ),
    ).toBeNull();

    await user.click(await screen.findByRole('button', { name: /^停止：/ }));
    const dialog = screen.getByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '停止' }));
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    expect(
      backend.requests.some(
        (req) =>
          req.method === 'POST' && req.path === `/v1/sessions/${child}/stop`,
      ),
    ).toBe(true);
  });

  it('maps outgoing question purpose to Asked with timestamp and incoming delegation.task event to Incoming DelegationStreamRow', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    const origin = backend.addSession({ title: '发起方原对话' });
    const session = backend.addSession({ title: '真实对话流派发测试' });
    const reviewerSession = backend.addSession({
      title: '独立复审会话',
      parent_session_id: session.id,
      session_kind: 'delegation',
    });

    backend.startRun(session.id);
    // Incoming delegation.task event -> should render Incoming DelegationStreamRow (not EventCard)
    backend.appendItem(
      session.id,
      {
        type: 'message',
        role: 'user',
        content: [
          {
            type: 'input_text',
            text: '<event kind="delegation.task" origin_bot_handle="lead" origin_session_id="sess-origin">\n请按 R5.5 规格落地 Incoming 派发流并补齐真实流接线。\n</event>',
          },
        ],
      },
      {
        event: {
          id: 901,
          kind: 'delegation.task',
          source: 'delegation',
          external_id: 'del-inc-901',
          payload: {
            origin_bot_handle: 'lead',
            origin_session_id: origin.id,
            subject: 'R5.5 Incoming 真实流接线',
            task: '请按 R5.5 规格落地 Incoming 派发流并补齐真实流接线。',
          },
        },
      },
    );
    // Outgoing delegate call with purpose: "question" -> should render "Asked"
    backend.appendItem(session.id, {
      type: 'function_call',
      call_id: 'call_ask_1',
      name: 'delegate',
      arguments: JSON.stringify({
        agent: 'frontend-reviewer',
        purpose: 'question',
        task: '请复审 PR #96 R5.5/R5.6 接线补齐',
      }),
    });
    backend.appendItem(
      session.id,
      {
        type: 'function_call_output',
        call_id: 'call_ask_1',
        output: JSON.stringify({ child_session_id: reviewerSession.id }),
      },
      { outcome: 'success' },
    );
    backend.endRun(session.id);

    open(backend, session.id);

    const rows = await screen.findAllByTestId('delegation-stream-row');
    expect(rows).toHaveLength(2);

    const [incomingRow, outgoingRow] = rows;
    expect(incomingRow).toBeDefined();
    expect(outgoingRow).toBeDefined();
    if (!incomingRow || !outgoingRow) return;
    expect(incomingRow).toHaveAttribute('data-direction', 'incoming');
    const originLink = within(incomingRow).getByTestId('delegation-bot-link');
    expect(originLink).toHaveTextContent('lead');
    expect(originLink).toHaveAttribute('href', `/s/${origin.id}`);
    await user.click(within(incomingRow).getByTestId('delegation-row-toggle'));
    expect(
      within(incomingRow).getByTestId('delegation-drawer'),
    ).toHaveTextContent('请按 R5.5 规格落地 Incoming 派发流并补齐真实流接线。');

    expect(outgoingRow).toHaveAttribute('data-direction', 'outgoing');
    expect(
      within(outgoingRow).getByTestId('delegation-verb'),
    ).toHaveTextContent('Asked');
    expect(
      within(outgoingRow).getByTestId('delegation-bot-link'),
    ).toHaveTextContent('frontend-reviewer');
  });

  it('C19 R5.5: Incoming/Outgoing stream renders pure bot names without @, worktree, or View Diff, supports Show more and separate bot links', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const longBody =
      '第一段详细派发说明内容足够长以触发底部渐变遮罩与渐进展开。'.repeat(6);

    const incomingStep: DelegationStep = {
      kind: 'delegation',
      key: 'del-inc-1',
      turn: false,
      direction: 'incoming',
      agent: 'lead',
      originBotHandle: 'lead',
      originSessionId: 'sess-lead-origin',
      childSessionId: null,
      at: '10:06 PM',
      detailBody: longBody,
      error: null,
      rounds: [
        {
          callId: 'c-inc',
          task: '请落地 R5.5 极简派发流',
          queuedBehind: null,
          done: null,
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    };

    const outgoingAskStep: DelegationStep = {
      kind: 'delegation',
      key: 'del-out-ask',
      turn: false,
      direction: 'outgoing',
      purpose: 'question',
      agent: 'frontend-reviewer',
      assignedBotHandle: 'frontend-reviewer',
      childSessionId: 'sess-reviewer-1',
      subDelegationCount: 2,
      at: '10:42 PM',
      error: null,
      rounds: [
        {
          callId: 'c-ask',
          task: '请复审 PR #96 R2 视觉重构',
          queuedBehind: null,
          done: null,
          error: null,
          approval: null,
          args: '{}',
        },
      ],
    };

    const { unmount } = renderWithProviders(
      <DelegationStreamGroup steps={[incomingStep, outgoingAskStep]} />,
      { shell: createTestShell(backend) },
    );

    const rows = screen.getAllByTestId('delegation-stream-row');
    expect(rows).toHaveLength(2);

    for (const row of rows) {
      expect(row.textContent).not.toContain('看 Diff');
      expect(row.textContent).not.toContain('查看会话');
      expect(row.textContent).not.toContain('去审批');
      expect(row.textContent).not.toContain('@lead');
      expect(row.textContent).not.toContain('@frontend-reviewer');
    }

    const botLinks = screen.getAllByTestId('delegation-bot-link');
    expect(botLinks[0]).toHaveTextContent('lead');
    expect(botLinks[0]).toHaveAttribute('href', '/s/sess-lead-origin');
    expect(botLinks[0]?.closest('button')).toBeNull();

    expect(screen.getByTestId('delegation-verb')).toHaveTextContent('Asked');
    expect(botLinks[1]).toHaveTextContent('frontend-reviewer');
    expect(botLinks[1]).toHaveAttribute('href', '/s/sess-reviewer-1');

    const [firstToggle] = screen.getAllByTestId('delegation-row-toggle');
    expect(firstToggle).toBeDefined();
    if (firstToggle) {
      await user.click(firstToggle);
    }
    const showMore = screen.getByTestId('delegation-show-more');
    expect(showMore).toHaveTextContent('展开全部');
    await user.click(showMore);
    expect(showMore).toHaveTextContent('收起');

    unmount();
    renderWithProviders(
      <DelegationCard
        step={{ ...outgoingAskStep, key: 'del-out-hand', purpose: 'handoff' }}
      />,
      { shell: createTestShell(backend) },
    );
    expect(screen.getByTestId('delegation-verb')).toHaveTextContent(
      'Handed to',
    );

    const mailBody = '我已接管子项并更新为 in_progress，正在检索阅读清单。';
    const mailView = renderWithProviders(
      <DelegationCard
        defaultExpanded
        step={{
          kind: 'delegation',
          key: 'del-mail-no-dup',
          turn: false,
          direction: 'incoming',
          agent: 'lead',
          originBotHandle: 'lead',
          originSessionId: 'sess-lead-origin',
          childSessionId: null,
          drawerTitle: null,
          detailBody: mailBody,
          error: null,
          rounds: [
            {
              callId: 'c-mail-1',
              task: mailBody,
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        }}
      />,
      { shell: createTestShell(backend) },
    );
    expect(
      mailView.container.querySelector(
        '[data-testid="delegation-drawer-title"]',
      ),
    ).toBeNull();
    expect(mailView.getAllByText(mailBody)).toHaveLength(1);
    mailView.unmount();
  });

  it('C19 UAT rework: DelegationCard is frameless without worktree/View Diff', () => {
    const backend = new FakeBackend();
    const step: DelegationStep = {
      kind: 'delegation',
      key: 'del-rework',
      turn: false,
      direction: 'outgoing',
      purpose: 'handoff',
      agent: 'backend-dev',
      childSessionId: 'sess-child-rework',
      error: null,
      originBotHandle: 'lead',
      assignedBotHandle: 'backend-dev',
      subDelegationCount: 2,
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

    renderWithProviders(<DelegationCard step={step} />, {
      shell: createTestShell(backend),
    });

    expect(screen.queryByTestId('delegation-view-diff-btn')).toBeNull();
    expect(screen.getByTestId('delegation-bot-link')).toHaveTextContent(
      'backend-dev',
    );
  });
});
