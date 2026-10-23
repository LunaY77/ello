import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { useSessionState } from '../../api/use-session';

import { Composer } from './Composer';

import { hostFor, registry } from '@/features/commands';
import type { ConnectionEntry } from '@/features/connection';
import { FakeServer } from '@/testing/fake-server';
import { methodResult } from '@/testing/fixtures';
import {
  openLiveSession,
  serveSession,
  SESSION_ID,
} from '@/testing/live-session';
import {
  createTestEnv,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function Live({ entry }: { entry: ConnectionEntry }) {
  const session = useSessionState(entry.id, SESSION_ID);
  return session ? (
    <Composer connectionId={entry.id} host={hostFor(entry)} session={session} />
  ) : null;
}

async function setup(running = false) {
  // 命令宿主从 hash 路由读取当前会话（应用中由 HashRouter 维护）。
  location.hash = `#/c/local/s/${SESSION_ID}`;
  const server = serveSession(
    new FakeServer(),
    running ? { status: { run_id: 'r1', state: 'running' } } : {},
  );
  const { env } = createTestEnv(server);
  const entry = env.registry.get('local')!;
  await openLiveSession(entry.client);
  renderWithProviders(<Live entry={entry} />, { env });
  const box = await screen.findByRole('textbox', { name: '消息' });
  return { server, box, user: userEvent.setup() };
}

describe('Composer', () => {
  it('Enter sends a steer, Shift+Enter inserts a newline', async () => {
    const { server, box, user } = await setup();
    await user.type(box, '第一行{Shift>}{Enter}{/Shift}第二行');
    expect(box).toHaveValue('第一行\n第二行');
    await user.keyboard('{Enter}');
    await waitFor(() => expect(server.sent('session.input')).toHaveLength(1));
    expect(server.sent('session.input')[0]).toMatchObject({
      kind: 'steer',
      content: '第一行\n第二行',
      session_id: SESSION_ID,
    });
    await waitFor(() => expect(box).toHaveValue(''));
  });

  it('Ctrl+Enter queues a follow-up while running', async () => {
    const { server, box, user } = await setup(true);
    expect(screen.getByRole('button', { name: '中断' })).toBeInTheDocument();
    await user.type(box, '本轮之后再做');
    await user.keyboard('{Control>}{Enter}{/Control}');
    await waitFor(() =>
      expect(server.sent('session.input')[0]).toMatchObject({
        kind: 'follow_up',
      }),
    );
  });

  it('/ lists every command in registry order with the textarea keeping focus', async () => {
    const { box, user } = await setup();
    await user.type(box, '/');
    const list = await screen.findByRole('listbox', { name: '命令' });
    const options = within(list).getAllByRole('option');
    const slashes = registry.list().map((spec) => `/${spec.slash}`);
    // 最多显示 8 条，顺序等于注册顺序；aria-setsize 给出总数。
    expect(
      options.map((option) => option.textContent?.match(/^\/[a-z-]+/)?.[0]),
    ).toEqual(slashes.slice(0, 8));
    expect(options[0]).toHaveAttribute('aria-setsize', String(slashes.length));
    expect(box).toHaveFocus();
    expect(box).toHaveAttribute(
      'aria-activedescendant',
      within(list).getAllByRole('option')[0]!.id,
    );
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
    expect(box).toHaveValue('/');
  });

  it('/fo Enter runs /fork', async () => {
    const { server, box, user } = await setup();
    server.on('session.fork', () => ({ result: methodResult('session.fork') }));
    await user.type(box, '/fo');
    expect(box).toHaveValue('/fo');
    await screen.findByRole('listbox', { name: '命令' });
    await user.keyboard('{Enter}');
    await waitFor(() =>
      expect(server.sent('session.fork')).toEqual([{ session_id: SESSION_ID }]),
    );
    expect(box).toHaveValue('');
  });

  it('an unknown /command is sent as plain text', async () => {
    const { server, box, user } = await setup();
    await user.type(box, '/tmp/x 是什么');
    expect(box).toHaveValue('/tmp/x 是什么');
    await user.keyboard('{Enter}');
    await waitFor(() =>
      expect(server.sent('session.input')[0]).toMatchObject({
        content: '/tmp/x 是什么',
      }),
    );
  });

  it('a leading ! runs a shell command instead of submitting input', async () => {
    const { server, box, user } = await setup();
    server.on('shell.run', () => ({
      result: { delivery: 'recorded', exit_code: 0, text: 'ok' },
    }));
    await user.type(box, '!ls');
    expect(screen.getByText('Shell')).toBeInTheDocument();
    await user.keyboard('{Enter}');
    await waitFor(() =>
      expect(server.sent('shell.run')).toEqual([
        { session_id: SESSION_ID, command: 'ls' },
      ]),
    );
    expect(server.sent('session.input')).toEqual([]);
  });

  it('the effort pill is named by its current value', async () => {
    await setup();
    await act(async () => undefined);
    expect(
      screen.getByRole('button', { name: '思考强度：默认' }),
    ).toBeInTheDocument();
  });
});
