import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { SessionView } from '@/features/session';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function setup() {
  const backend = new FakeBackend();
  const session = backend.createSession({ title: '整理仓库' });
  backend.startRun(session.id);
  backend.deliverEvent(session.id, 'owner.message', '创建 approved.txt');
  const approval = backend.approvals.add({
    sessionId: session.id,
    tool: 'bash',
    arguments: { command: 'touch approved.txt' },
  });
  backend.endRun(session.id);
  return { backend, session, approval };
}

function open(backend: FakeBackend, sessionId: string) {
  return renderWithProviders(<SessionView sessionId={sessionId} />, {
    route: `/s/${sessionId}`,
    shell: createTestShell(backend),
  });
}

describe('an asked call in the conversation', () => {
  it('is a card waiting for approval, not a successful tool call', async () => {
    const { backend, session } = setup();
    open(backend, session.id);
    const card = await screen.findByRole('region', { name: '等你批准 #1' });
    expect(within(card).getByText('等你批准')).toBeInTheDocument();
    expect(within(card).getByText('touch approved.txt')).toBeInTheDocument();
    expect(
      within(card).getByRole('button', { name: '允许 #1' }),
    ).toBeInTheDocument();
    expect(within(card).getByRole('button', { name: '拒绝 #1' })).toBeEnabled();
    // 没有普通工具行的“完成”对勾。
    expect(screen.queryByLabelText('完成')).toBeNull();
  });

  it('allows from the card, then shows the receipt with the start of the result and the full text on request', async () => {
    const { backend, session } = setup();
    const user = userEvent.setup();
    open(backend, session.id);
    await user.click(await screen.findByRole('button', { name: '允许 #1' }));
    // 卡片收成一行，状态随审批变化。
    const row = await screen.findByRole('region', { name: '审批 #1' });
    expect(within(row).getByText('已同意，等待执行')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '允许 #1' })).toBeNull();

    backend.approvals.startExecuting(1);
    await within(row).findByText('执行中');
    const result = `${'第一行输出'.repeat(30)}\n第二行`;
    backend.approvals.finish(1, result);
    await within(row).findByText('已执行');
    const receipt = await screen.findByRole('region', {
      name: '你同意了 #1',
    });
    expect(receipt).toHaveTextContent('…');
    expect(receipt).not.toHaveTextContent('第二行');
    await user.click(within(receipt).getByRole('button', { name: '展开全文' }));
    expect(receipt).toHaveTextContent('第二行');
  });

  it('shows a refusal receipt', async () => {
    const { backend, session } = setup();
    const user = userEvent.setup();
    open(backend, session.id);
    await user.click(await screen.findByRole('button', { name: '拒绝 #1' }));
    expect(
      await screen.findByRole('region', { name: '你拒绝了 #1' }),
    ).toBeInTheDocument();
    const row = await screen.findByRole('region', { name: '审批 #1' });
    expect(within(row).getByText('已拒绝')).toBeInTheDocument();
  });

  it('follows an answer made in Feishu', async () => {
    const { backend, session } = setup();
    open(backend, session.id);
    await screen.findByRole('button', { name: '允许 #1' });
    backend.approvals.answer(1, false, 'feishu');
    await waitFor(() => {
      expect(screen.queryByRole('button', { name: '允许 #1' })).toBeNull();
    });
    expect(
      await screen.findByRole('region', { name: '你拒绝了 #1' }),
    ).toBeInTheDocument();
  });

  it('shows a failed approval card and failure receipt with the reason', async () => {
    const { backend, session } = setup();
    const user = userEvent.setup();
    backend.approvals.answer(1, true);
    backend.approvals.startExecuting(1);
    backend.approvals.fail(1, '执行失败（B2101）：权限不足');
    open(backend, session.id);
    const receipt = await screen.findByRole('region', {
      name: '你同意了 #1，但执行失败',
    });
    expect(receipt).toHaveTextContent('执行失败（B2101）：权限不足');
    const row = await screen.findByRole('region', { name: '审批 #1' });
    expect(within(row).getByText('执行失败')).toHaveClass('text-destructive');
    await user.click(within(row).getByRole('button'));
    expect(within(row).getByText('执行失败，原因如下：')).toBeInTheDocument();
    expect(
      within(row).getByText('执行失败（B2101）：权限不足'),
    ).toBeInTheDocument();
  });

  it('says an uncertain approval is uncertain', async () => {
    const { backend, session } = setup();
    backend.approvals.answer(1, true);
    backend.approvals.startExecuting(1);
    backend.approvals.crash(1);
    open(backend, session.id);
    const receipt = await screen.findByRole('region', {
      name: '你同意了 #1，但执行时外壳重启，结果不确定',
    });
    expect(receipt).toBeInTheDocument();
    const row = await screen.findByRole('region', { name: '审批 #1' });
    expect(within(row).getByText('结果不确定')).toBeInTheDocument();
  });

  it('does not invent a state for an approval older than the loaded history', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    backend.toolCall(
      session.id,
      { call_id: 'call_old', name: 'bash', arguments: '{"command":"ls"}' },
      '已提交主人审批（#99）',
      { outcome: 'success', metadata: { approval_id: 99 } },
    );
    backend.endRun(session.id);
    open(backend, session.id);
    const card = await screen.findByRole('group', { name: '审批 #99' });
    await waitFor(() => expect(card).toHaveTextContent('已经处理过了'));
    expect(
      within(card).getByRole('link', { name: '去审批页看' }),
    ).toHaveAttribute('href', '/approvals');
  });

  it('says it could not read the approval, and retries, instead of calling it handled', async () => {
    const { backend, session } = setup();
    backend.failNext(
      (request) =>
        request.path === '/v1/approvals' && request.query.has('status'),
      { status: 500, code: 'A0001' },
    );
    const user = userEvent.setup();
    open(backend, session.id);
    const group = await screen.findByRole('group', { name: '审批 #1' });
    await waitFor(() =>
      expect(group).toHaveTextContent('没读到这张审批的状态'),
    );
    expect(group).not.toHaveTextContent('已经处理过了');
    await user.click(within(group).getByRole('button', { name: '重试' }));
    expect(
      await screen.findByRole('region', { name: '等你批准 #1' }),
    ).toBeInTheDocument();
  });
});
