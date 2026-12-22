import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { toolView, type ToolCall } from '../../model/tool-view';
import { TranscriptErrorBoundary } from '../transcript/TranscriptErrorBoundary';

import { ToolBody } from './ToolBodies';
import { ToolRound } from './ToolRound';

import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

afterEach(() => {
  vi.restoreAllMocks();
});

describe('ToolBodies and ToolRound crash protection', () => {
  it('expands a non-builtin tool call with an object output without throwing', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const call: ToolCall = {
      callId: 'call_schedule_1',
      name: 'schedule',
      arguments: JSON.stringify({ action: 'create', name: 'daily-check' }),
      output: { exit_code: 0, output: '已创建定时任务 daily-check' },
      outcome: 'success',
      metadata: undefined,
    };

    renderWithProviders(
      <ToolRound sessionId="sess_tool_obj" roundKey="r1" calls={[call]} />,
      { shell: createTestShell(backend) },
    );

    const toggle = screen.getByRole('button', { name: /schedule/ });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');

    await user.click(toggle);

    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('已创建定时任务 daily-check')).toBeVisible();
    expect(
      screen.queryByTestId('transcript-error-boundary-fallback'),
    ).toBeNull();
  });

  it('renders GenericBody safely when call.output is a circular object or call.arguments is non-string', () => {
    const circular: Record<string, unknown> = { status: 'running' };
    circular.self = circular;

    const call = {
      callId: 'call_circular_1',
      name: 'manage_task',
      arguments: { action: 'list' },
      output: circular,
      outcome: 'success',
      metadata: undefined,
    } as unknown as ToolCall;

    render(<ToolBody view={toolView(call)} call={call} />);

    expect(screen.getByText(/"action": "list"/)).toBeInTheDocument();
    expect(screen.getByText(/"self": "\[Circular\]"/)).toBeInTheDocument();
  });
});

describe('TranscriptErrorBoundary', () => {
  it('isolates render errors to a single neutral fallback and recovers on retry or resetKey change', async () => {
    const user = userEvent.setup();
    const consoleSpy = vi.spyOn(console, 'error').mockImplementation(() => {});

    let shouldThrow = true;
    function Bomb() {
      if (shouldThrow) {
        throw new Error('simulated corrupt record');
      }
      return <div data-testid="recovered-child">正常恢复内容</div>;
    }

    const { rerender } = render(
      <div>
        <div data-testid="healthy-sibling">其他正常对话不受影响</div>
        <TranscriptErrorBoundary resetKey="item-1">
          <Bomb />
        </TranscriptErrorBoundary>
      </div>,
    );

    expect(screen.getByTestId('healthy-sibling')).toBeInTheDocument();
    expect(
      screen.getByTestId('transcript-error-boundary-fallback'),
    ).toHaveTextContent('该条记录渲染异常，已安全降级');
    expect(consoleSpy).toHaveBeenCalled();

    // 点击重试按钮恢复
    shouldThrow = false;
    await user.click(screen.getByTestId('transcript-error-boundary-retry'));
    expect(screen.getByTestId('recovered-child')).toHaveTextContent(
      '正常恢复内容',
    );

    // 再次抛错后通过 resetKey 变化自动清除降级态
    shouldThrow = true;
    rerender(
      <div>
        <div data-testid="healthy-sibling">其他正常对话不受影响</div>
        <TranscriptErrorBoundary resetKey="item-1">
          <Bomb />
        </TranscriptErrorBoundary>
      </div>,
    );
    expect(
      screen.getByTestId('transcript-error-boundary-fallback'),
    ).toBeInTheDocument();

    shouldThrow = false;
    rerender(
      <div>
        <div data-testid="healthy-sibling">其他正常对话不受影响</div>
        <TranscriptErrorBoundary resetKey="item-2">
          <Bomb />
        </TranscriptErrorBoundary>
      </div>,
    );
    expect(screen.getByTestId('recovered-child')).toBeInTheDocument();
  });
});
