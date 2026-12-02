import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ForkThreadTab } from './ForkThreadTab';

import { getSideChatState } from '@/features/session';
import type { PanelTab } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const SAMPLE_TAB: PanelTab = {
  id: 'fork:s-local:3',
  kind: 'fork',
  sourceSessionId: 's-local',
  sourceSeq: 3,
  botId: 'dev-lead',
  title: 'SQLite WAL 事务设计',
  excerpt: '写路径必须使用 BEGIN IMMEDIATE 防止读升级写绕过 busy_timeout。',
};

describe('ForkThreadTab (FE-P0-7: Streaming, Approval, Add to chat & Lossless Promote)', () => {
  beforeEach(() => {
    getSideChatState().reset();
  });

  it('streams side-chat replies and merges structured summary via Add to chat while preserving KV cache', async () => {
    const onAddToChat = vi.fn();
    const user = userEvent.setup();
    const { container } = renderWithProviders(
      <ForkThreadTab
        tab={SAMPLE_TAB}
        fallbackBotId="dev-lead"
        chunkDelayMs={0}
        onAddToChat={onAddToChat}
      />,
    );

    const addBtn = screen.getByRole('button', { name: '回并主对话' });
    expect(addBtn).toBeDisabled();

    const input = screen.getByPlaceholderText('就此处顺便追问，不影响主对话…');
    await user.type(input, '为什么 WAL 模式下读连接不需要加进程锁？{Enter}');

    expect(
      await screen.findByText(/主对话历史与前缀 KV Cache 保持纯净/),
    ).toBeInTheDocument();
    expect(addBtn).toBeEnabled();

    await user.click(addBtn);
    expect(onAddToChat).toHaveBeenCalledTimes(1);
    const merged = getSideChatState().mergedBySession['s-local'] ?? [];
    expect(merged).toHaveLength(1);
    expect(merged[0]?.kvCachePreserved).toBe(true);
    expect(screen.getByText(/结论已回并主对话尾部/)).toBeInTheDocument();

    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations).toEqual([]);
  });

  it('pauses on command prompts for inline Allow/Deny approval and streams result after decision', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <ForkThreadTab
        tab={{ ...SAMPLE_TAB, id: 'fork:s-main:approval' }}
        fallbackBotId="dev-lead"
        chunkDelayMs={0}
      />,
    );

    const input = screen.getByPlaceholderText('就此处顺便追问，不影响主对话…');
    await user.type(input, '帮我运行测试 pytest 验证权限边界{Enter}');

    const approvalCard = await screen.findByTestId('side-chat-approval');
    expect(approvalCard).toHaveTextContent('pytest tests/test_agents.py -q');
    await user.click(
      within(approvalCard).getByRole('button', { name: '允许执行' }),
    );

    expect(
      await screen.findByText(/已执行你批准的检查命令/),
    ).toBeInTheDocument();
    expect(within(approvalCard).getByText('已允许并执行')).toBeInTheDocument();
  });

  it('promotes side chat via real v2 fork + Per-Session SSE + promote endpoints', async () => {
    const backend = new FakeBackend({
      onMessage: (sid) => {
        setTimeout(() => {
          backend.emitSessionEvent(sid, 'text.delta', {
            text: '这是实时旁路流式分析结论。',
          });
          backend.emitSessionEvent(sid, 'run.state', { status: 'completed' });
        }, 5);
      },
    });
    const source = backend.addSession({ id: 's-main', title: '主会话' });
    const onPromote = vi.fn();
    const user = userEvent.setup();

    renderWithProviders(
      <ForkThreadTab
        tab={{
          ...SAMPLE_TAB,
          id: 'fork:s-main:promote',
          sourceSessionId: source.id,
        }}
        fallbackBotId={backend.bots[0]?.id ?? null}
        chunkDelayMs={0}
        onPromote={onPromote}
      />,
      { shell: createTestShell(backend) },
    );

    const input = screen.getByPlaceholderText('就此处顺便追问，不影响主对话…');
    await user.type(input, '保留这条重要结论用于转正{Enter}');
    expect(
      await screen.findByText(/这是实时旁路流式分析结论/),
    ).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '转正会话' }));
    await waitFor(() => {
      expect(onPromote).toHaveBeenCalledTimes(1);
    });
    expect(
      backend.requests.some(
        (req) =>
          req.method === 'POST' &&
          req.path === `/v1/sessions/${source.id}/fork`,
      ),
    ).toBe(true);
    expect(
      backend.requests.some(
        (req) =>
          req.method === 'POST' &&
          /^\/v1\/sessions\/[^/]+\/promote$/.test(req.path),
      ),
    ).toBe(true);
  });
});
