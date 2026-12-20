import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ForkThreadTab } from './ForkThreadTab';

import { getSideChatState } from '@/features/session';
import type { PanelTab } from '@/store/workbench';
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
    renderWithProviders(
      <ForkThreadTab
        tab={SAMPLE_TAB}
        fallbackBotId="dev-lead"
        chunkDelayMs={0}
        onAddToChat={onAddToChat}
      />,
    );

    const addBtn = screen.getByRole('button', { name: '回并主对话' });
    expect(addBtn).toBeDisabled();

    const input = screen.getByTestId('composer-editor');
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
    expect(screen.getAllByText(/结论已回并主对话尾部/).length).toBeGreaterThan(
      0,
    );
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

    const input = screen.getByTestId('composer-editor');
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

  it('promotes side chat via real fork + Per-Session SSE + promote endpoints', async () => {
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

    const input = screen.getByTestId('composer-editor');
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

  it('forwards expected_args_hash, legal decided_via, and Idempotency-Key when resolving live side-chat approval', async () => {
    const backend = new FakeBackend({
      onMessage: (sid) => {
        setTimeout(() => {
          backend.emitSessionEvent(sid, 'approval.requested', {
            inbox_item_id: 'inb-side-cmd-1',
            tool: 'bash',
            command: 'rm -rf tmp-cache',
            summary: '清理临时缓存',
            args_hash: 'sha256:side-cmd-hash',
            revision: 1,
          });
        }, 5);
      },
    });
    const source = backend.addSession({ id: 's-main-apr', title: '主会话' });
    backend.inbox.unshift({
      id: 'inb-side-cmd-1',
      kind: 'cmd',
      state: 'pending',
      bot_id: backend.bots[0]?.id ?? 'dev-lead',
      session_id: source.id,
      run_id: 'run-side-1',
      title: '清理临时缓存',
      summary: 'rm -rf tmp-cache',
      payload: { tool: 'bash', command: 'rm -rf tmp-cache' },
      resolution: null,
      args_hash: 'sha256:side-cmd-hash',
      created_at: '2026-12-06T06:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    });
    const user = userEvent.setup();

    renderWithProviders(
      <ForkThreadTab
        tab={{
          ...SAMPLE_TAB,
          id: 'fork:s-main-apr:approval',
          sourceSessionId: source.id,
        }}
        fallbackBotId={backend.bots[0]?.id ?? null}
        chunkDelayMs={0}
      />,
      { shell: createTestShell(backend) },
    );

    const input = screen.getByTestId('composer-editor');
    await user.type(input, '执行清理脚本{Enter}');

    const approvalCard = await screen.findByTestId('side-chat-approval');
    await user.click(
      within(approvalCard).getByRole('button', { name: '允许执行' }),
    );

    await waitFor(() => {
      const resolveReq = backend.requests.find(
        (req) =>
          req.method === 'POST' &&
          req.path === '/v1/inbox/inb-side-cmd-1/resolve',
      );
      expect(resolveReq).toBeDefined();
      expect(resolveReq?.body).toMatchObject({
        kind: 'cmd',
        decision: 'allow',
        decided_via: 'app',
        expected_args_hash: 'sha256:side-cmd-hash',
        expected_revision: 1,
      });
      expect(
        resolveReq?.headers?.['idempotency-key'] ??
          resolveReq?.headers?.['Idempotency-Key'],
      ).toBeTruthy();
    });
  });

  it('Issue #328: isolates pre-first-message permission/model overrides from sourceSessionId and applies them only to the newly forked btw session', async () => {
    const backend = new FakeBackend({
      onMessage: (sid) => {
        queueMicrotask(() => {
          backend.emitSessionEvent(sid, 'text.delta', {
            text: '旁路隔离回复成功。',
          });
          backend.emitSessionEvent(sid, 'run.state', { status: 'completed' });
        });
      },
    });
    const source = backend.addSession({
      id: 's-main-isolated',
      title: '主会话',
    });
    const user = userEvent.setup();

    renderWithProviders(
      <ForkThreadTab
        tab={{
          ...SAMPLE_TAB,
          id: 'fork:s-main-isolated:1',
          sourceSessionId: source.id,
        }}
        fallbackBotId={backend.bots[0]?.id ?? null}
        chunkDelayMs={0}
      />,
      { shell: createTestShell(backend) },
    );

    // Before sending the first message, change permission mode in ForkThreadTab's composer
    const permTrigger = await screen.findByTestId('permission-trigger');
    await user.click(permTrigger);
    const permMenu = await screen.findByTestId('permission-menu');
    const fullAccessItem = permMenu.querySelector<HTMLElement>(
      '[data-perm-mode="full_access"]',
    );
    if (!fullAccessItem) throw new Error('missing full_access menu item');
    await user.click(fullAccessItem);

    // MUST NOT have mutated the main source session!
    expect(
      backend.requests.some(
        (req) =>
          req.method === 'PATCH' && req.path === `/v1/sessions/${source.id}`,
      ),
    ).toBe(false);

    // Send first message -> creates btw session and patches ONLY the new btw session
    const input = screen.getByTestId('composer-editor');
    await user.type(input, '验证首条消息隔离{Enter}');
    expect(await screen.findByText(/旁路隔离回复成功/)).toBeInTheDocument();

    expect(
      backend.requests.some(
        (req) =>
          req.method === 'PATCH' && req.path === `/v1/sessions/${source.id}`,
      ),
    ).toBe(false);
    const sidePatch = backend.requests.find(
      (req) =>
        req.method === 'PATCH' &&
        req.path.startsWith('/v1/sessions/') &&
        req.path !== `/v1/sessions/${source.id}`,
    );
    expect(sidePatch?.body).toMatchObject({
      permission_mode_override: 'full_access',
    });
  });
});
