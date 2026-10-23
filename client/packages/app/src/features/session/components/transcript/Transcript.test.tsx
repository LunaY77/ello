import { ElloClient } from '@ello/client';
import { screen, within } from '@testing-library/react';
import axe from 'axe-core';
import { describe, expect, it } from 'vitest';

import { Transcript } from './Transcript';

import { FakeServer } from '@/testing/fake-server';
import { renderWithProviders } from '@/testing/RenderWithProviders';
import { editedSession, SessionBuilder } from '@/testing/session-builder';

const client = new ElloClient({ connector: new FakeServer().connector });
const show = (state: ReturnType<typeof editedSession>) =>
  renderWithProviders(
    <Transcript
      connectionId="local"
      client={client}
      state={state}
      onRewind={() => undefined}
    />,
  );

describe('Transcript', () => {
  it('shows the answer, collapses reads and expands edits with a diff', async () => {
    show(editedSession());
    const log = screen.getByRole('log', { name: '对话' });
    expect(
      within(log).getByText('把 greeting.py 里的拼写错误修好'),
    ).toBeInTheDocument();
    const read = screen.getByRole('button', { name: /Read/ });
    expect(read).toHaveAttribute('aria-expanded', 'false');
    const edit = screen.getByRole('button', { name: /Edit/ });
    expect(edit).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText(/@@ -1,2 \+1,2 @@/)).toBeInTheDocument();
    // diff 的词级高亮与回答中的加粗各有一处。
    expect(
      (await screen.findAllByText('Hello')).some((node) =>
        node.closest('[data-streamdown="strong"]'),
      ),
    ).toBe(true);
    expect(screen.getByRole('button', { name: /已思考/ })).toHaveAttribute(
      'aria-expanded',
      'false',
    );
  });

  it('groups three or more non-editing calls of one round', () => {
    const builder = new SessionBuilder().user('看看三个文件').runStarted();
    const calls = ['a.py', 'b.py', 'c.py'].map((file, index) => ({
      id: `r${index}`,
      type: 'function',
      function: {
        name: 'read',
        arguments: JSON.stringify({ file_path: file }),
      },
    }));
    builder.assistant({ tool_calls: calls });
    calls.forEach((call, index) =>
      builder
        .toolCalled(
          call.id,
          'read',
          { file_path: `${'abc'[index]}.py` },
          { title: 'Read', summary: `${'abc'[index]}.py` },
        )
        .toolResult(call.id, 'x', {
          path: `${'abc'[index]}.py`,
          start_line: 1,
          num_lines: 1,
          total_lines: 1,
        }),
    );
    show(builder.runEnded().build());
    expect(
      screen.getByRole('button', { name: /3 个工具调用/ }),
    ).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.queryByRole('button', { name: /^Read a\.py/ }),
    ).not.toBeInTheDocument();
  });

  it('expands failed bash output and renders unknown tools generically', () => {
    const state = new SessionBuilder()
      .user('跑测试')
      .runStarted()
      .assistant({
        tool_calls: [
          {
            id: 'b1',
            type: 'function',
            function: { name: 'bash', arguments: '{"command":"pytest"}' },
          },
          {
            id: 'u1',
            type: 'function',
            function: { name: 'mystery', arguments: '{"x":1}' },
          },
        ],
      })
      .toolCalled(
        'b1',
        'bash',
        { command: 'pytest' },
        { title: 'Bash', summary: 'pytest' },
      )
      .toolResult(
        'b1',
        'failed',
        { exit_code: 1, stdout: '1 failed', stderr: 'boom' },
        'success',
      )
      .toolCalled('u1', 'mystery', { x: 1 }, { title: 'mystery', summary: '' })
      .toolResult('u1', 'ok', null)
      .runEnded()
      .build();
    show(state);
    expect(screen.getByRole('button', { name: /Bash/ })).toHaveAttribute(
      'aria-expanded',
      'true',
    );
    expect(screen.getByText('boom')).toBeInTheDocument();
    expect(screen.getByText('stderr')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /mystery/ })).toHaveAttribute(
      'aria-expanded',
      'false',
    );
  });

  it('shows the run error with its code', () => {
    const state = new SessionBuilder()
      .user('hi')
      .runStarted()
      .runEnded('failed', 'run-1', { code: 'C1003', message: 'rate limited' })
      .build();
    show(state);
    expect(screen.getByRole('alert')).toHaveTextContent('模型服务限流');
    expect(screen.getByRole('alert')).toHaveTextContent('C1003');
  });

  it('has no axe violations', async () => {
    const { container } = show(editedSession());
    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations.map((violation) => violation.id)).toEqual([]);
  });
});
