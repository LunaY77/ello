import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { Route, Routes, useNavigate, useParams } from 'react-router';
import { describe, expect, it, vi } from 'vitest';

import { SessionView } from './SessionView';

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

describe('delegation UI (v2)', () => {
  it('renders delegate call as a card linking to the child session', async () => {
    const backend = new FakeBackend();
    const { parent, child } = delegated(backend);
    open(backend, parent);
    const card = await screen.findByRole('link', {
      name: '分派给 coder：按月份归档 inbox 里的 PDF，打开看过程',
    });
    expect(card).toHaveAttribute('href', `/s/${child}`);
    expect(screen.queryByRole('button', { name: /^delegate/ })).toBeNull();
    await within(card).findByText('运行中');
  });

  it('shows a failed delegate call without a link', async () => {
    const backend = new FakeBackend();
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
    const card = await screen.findByRole('region', {
      name: '分派给 nobody：做点事',
    });
    expect(within(card).getByText(/分派失败：没有这个 Agent/)).toBeVisible();
  });

  it('renders child session breadcrumb, no composer, and supports cancel confirmation', async () => {
    const backend = new FakeBackend();
    const { child } = delegated(backend);
    const user = userEvent.setup();
    open(backend, child);
    const crumbs = await screen.findByRole('navigation', { name: '位置' });
    expect(
      await within(crumbs).findByRole('link', { name: '整理 PDF' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('textbox', { name: '消息' })).toBeNull();
    expect(
      screen.getByText(
        '这是分派出去的子任务会话，要调整请返回父会话继续对话。',
      ),
    ).toBeInTheDocument();

    await user.click(await screen.findByRole('button', { name: /^停止/ }));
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
});
