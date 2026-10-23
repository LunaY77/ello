import { screen, waitFor, within } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { Sidebar } from './Sidebar';

import { FakeServer } from '@/testing/fake-server';
import {
  createTestEnv,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const summary = (id: string, cwd: string, title: string) => ({
  id: id.padEnd(32, '0'),
  agent: 'ello',
  cwd,
  title,
  run_status: null,
  updated_at: new Date().toISOString(),
  usage: {
    requests: 0,
    tool_calls: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
  },
});

describe('Sidebar', () => {
  it('groups sessions by working directory with accessible group headers', async () => {
    const server = new FakeServer().on('session.list', () => ({
      result: {
        items: [
          summary('a', '/w/app', '修复登录'),
          summary('b', '/w/notes', '整理笔记'),
          summary('c', '/w/app', '加测试'),
        ],
        next_cursor: null,
      },
    }));
    const { env } = createTestEnv(server);
    const entry = env.registry.get('local')!;
    await entry.client.connect();
    renderWithProviders(<Sidebar entry={entry} footer={null} />, {
      env,
      route: '/c/local',
    });
    const nav = screen.getByRole('navigation', { name: '会话' });
    await waitFor(() =>
      expect(within(nav).getByText('修复登录')).toBeInTheDocument(),
    );
    const app = within(nav).getByRole('button', { name: /^app/ });
    expect(app).toHaveAttribute('aria-expanded', 'true');
    expect(
      within(nav).getByRole('button', { name: '在 notes 中新建会话' }),
    ).toBeInTheDocument();
    expect(
      within(nav)
        .getAllByRole('link')
        .map((link) => link.textContent),
    ).toHaveLength(3);
  });

  it('hides group headers when the connection has a single working directory', async () => {
    const server = new FakeServer().on('session.list', () => ({
      result: {
        items: [summary('a', '/w/app', '修复登录')],
        next_cursor: null,
      },
    }));
    const { env } = createTestEnv(server);
    const entry = env.registry.get('local')!;
    await entry.client.connect();
    renderWithProviders(<Sidebar entry={entry} footer={null} />, {
      env,
      route: '/c/local',
    });
    await screen.findByText('修复登录');
    expect(
      screen.queryByRole('button', { name: /在 app 中新建会话/ }),
    ).not.toBeInTheDocument();
  });
});
