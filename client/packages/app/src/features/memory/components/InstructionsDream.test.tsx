import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { MemoryView } from './MemoryView';

import { paths, type MemoryTab } from '@/config/paths';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

vi.mock('sonner', () => ({
  toast: Object.assign(vi.fn(), {
    error: vi.fn(),
    info: vi.fn(),
    success: vi.fn(),
  }),
}));

const listening = (backend: FakeBackend) =>
  waitFor(() => {
    expect(backend.pollsWaiting).toBe(1);
  });

function openTab(backend: FakeBackend, tab: MemoryTab) {
  return renderWithProviders(<MemoryView tab={tab} />, {
    route: paths.memory.getHref(tab),
    shell: createTestShell(backend),
  });
}

describe('instructions', () => {
  it('explains the two files and shows both, one of them not written yet', async () => {
    const backend = new FakeBackend();
    backend.memory.setInstruction('agents_md', '# 规则');
    openTab(backend, 'instructions');
    expect(await screen.findByText(/你手写的指令/)).toBeVisible();
    expect(await screen.findByLabelText('AGENTS.md 的内容')).toHaveValue(
      '# 规则',
    );
    expect(screen.getByLabelText('ELLO.md 的内容')).toHaveValue('');
    expect(screen.getByText('还没有这个文件')).toBeVisible();
  });

  it('saves ELLO.md with the revision', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    openTab(backend, 'instructions');
    const box = await screen.findByLabelText('ELLO.md 的内容');
    await user.type(box, '回答的结尾都加一个 ✅');
    const section = screen.getByRole('region', { name: 'ELLO.md' });
    await user.click(within(section).getByRole('button', { name: '保存' }));
    await waitFor(() => {
      expect(backend.memory.instruction('ello_md').text).toBe(
        '回答的结尾都加一个 ✅',
      );
    });
  });

  it('on a conflict keeps the owner’s text next to the latest file', async () => {
    const backend = new FakeBackend();
    backend.memory.setInstruction('ello_md', '旧');
    const user = userEvent.setup();
    openTab(backend, 'instructions');
    const box = await screen.findByLabelText('ELLO.md 的内容');
    await user.type(box, '我加的');
    await listening(backend);
    backend.memory.setInstruction('ello_md', '别处改的');
    const section = screen.getByRole('region', { name: 'ELLO.md' });
    const alert = await within(section).findByRole('alert');
    expect(alert).toHaveTextContent('ELLO.md 刚被改过');
    expect(within(alert).getByText('别处改的')).toBeVisible();
    expect(box).toHaveValue('旧我加的');
    expect(
      within(section).getByRole('button', { name: '保存' }),
    ).toBeDisabled();
    await user.click(
      within(section).getByRole('button', { name: '用我的覆盖' }),
    );
    await waitFor(() => {
      expect(backend.memory.instruction('ello_md').text).toBe('旧我加的');
    });
  });

  it('shows the error with a retry', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/instructions', {
      status: 500,
      code: 'A0001',
    });
    const user = userEvent.setup();
    openTab(backend, 'instructions');
    expect(await screen.findByRole('alert')).toHaveTextContent('读取指令失败');
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByLabelText('AGENTS.md 的内容')).toBeVisible();
  });
});

describe('dream records', () => {
  function dreamBackend() {
    const backend = new FakeBackend();
    const timer = backend.createTimer({
      created_by: 'system',
      name: 'dream',
      cron: '0 4 * * *',
    });
    return { backend, timer };
  }

  it('lists a run with what it wrote and deleted, and links to the session', async () => {
    const { backend, timer } = dreamBackend();
    const session = backend.createSession({
      timer_id: timer.id,
      timer_name: 'dream',
      title: '整理记忆',
    });
    backend.startRun(session.id);
    backend.toolCall(
      session.id,
      {
        call_id: 'c1',
        name: 'memory_write',
        arguments: JSON.stringify({ name: 'owner-role' }),
      },
      'Updated memory owner-role (rev x).',
      { outcome: 'success' },
    );
    backend.toolCall(
      session.id,
      {
        call_id: 'c2',
        name: 'memory_delete',
        arguments: JSON.stringify({ name: 'dup-one' }),
      },
      'Deleted memory dup-one.',
      { outcome: 'success' },
    );
    backend.endRun(session.id);
    openTab(backend, 'dream');
    expect(await screen.findByText(/下次整理/)).toBeVisible();
    expect(await screen.findByText('dup-one')).toBeVisible();
    expect(screen.getByRole('link', { name: 'owner-role' })).toHaveAttribute(
      'href',
      paths.memory.getTopicHref('owner-role'),
    );
    expect(screen.getByRole('link', { name: '查看这次会话' })).toHaveAttribute(
      'href',
      paths.session.getHref(session.id),
    );
  });

  it('says a run changed nothing, and shows a paused schedule', async () => {
    const { backend, timer } = dreamBackend();
    const session = backend.createSession({
      timer_id: timer.id,
      timer_name: 'dream',
    });
    backend.startRun(session.id);
    backend.endRun(session.id);
    const user = userEvent.setup();
    openTab(backend, 'dream');
    expect(await screen.findByText('这次没有改动记忆。')).toBeVisible();
    await user.click(screen.getByRole('button', { name: '暂停' }));
    expect(await screen.findByText(/已暂停/)).toBeVisible();
    await user.click(screen.getByRole('button', { name: '恢复' }));
    expect(await screen.findByText(/下次整理/)).toBeVisible();
  });

  it('shows the empty state before the first run', async () => {
    const { backend } = dreamBackend();
    openTab(backend, 'dream');
    expect(await screen.findByText(/还没有整理过/)).toBeVisible();
  });

  it('explains when there is no dream schedule', async () => {
    openTab(new FakeBackend(), 'dream');
    expect(await screen.findByText(/还没有自动整理的日程/)).toBeVisible();
  });

  it('shows a read failure with a retry', async () => {
    const { backend, timer } = dreamBackend();
    backend.failNext(
      (request) =>
        request.path === '/v1/sessions' && request.query.has('timer'),
      { status: 500, code: 'A0001' },
    );
    const user = userEvent.setup();
    openTab(backend, 'dream');
    expect(await screen.findByText(/下次整理/)).toBeVisible();
    expect(timer.id).toBeGreaterThan(0);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '读取整理的记录失败',
    );
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByText(/还没有整理过/)).toBeVisible();
  });
});
