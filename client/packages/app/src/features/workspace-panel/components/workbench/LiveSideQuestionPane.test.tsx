// @vitest-environment jsdom
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { LiveSideQuestionPane } from './LiveSideQuestionPane';

import { getSideChatState } from '@/features/session';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('LiveSideQuestionPane', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getSideChatState().reset();
  });

  it('auto-sends pendingPrompt from side-chat-store, resolves real inb_* approval (never apr-*), and handles 409 SESSION_BUSY gracefully', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_live_btw',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Main Task',
    });

    const resolvePayloads: Array<{
      path: string;
      body: Record<string, unknown>;
    }> = [];
    const mergeCalls: string[] = [];
    const encoder = new TextEncoder();
    let streamController: ReadableStreamDefaultController<Uint8Array> | null =
      null;
    let activeSideSessionId = 'sess_side_99';

    const formatFrame = (
      seq: number,
      event: string,
      payload: Record<string, unknown>,
    ): Uint8Array =>
      encoder.encode(
        `id: ${String(seq)}\nevent: ${event}\ndata: ${JSON.stringify({
          seq,
          event,
          session_id: activeSideSessionId,
          run_id: 'run_side_99',
          harness: 'native',
          at: '2026-12-23T08:00:00Z',
          payload,
        })}\n\n`,
      );

    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url,
      );
      const method = (init?.method ?? 'GET').toUpperCase();

      if (
        method === 'GET' &&
        /^\/v1\/sessions\/([^/]+)\/stream$/.test(url.pathname) &&
        !url.pathname.includes(sourceSession.id)
      ) {
        const match = /^\/v1\/sessions\/([^/]+)\/stream$/.exec(url.pathname);
        if (match?.[1]) activeSideSessionId = match[1];
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            streamController = controller;
            controller.enqueue(
              formatFrame(1, 'approval.requested', {
                inbox_item_id: 'inb_real_99',
                tool_name: 'bash',
                summary: 'go test ./...',
                arguments: { command: 'go test ./...' },
                args_hash: 'sha256_abc',
                revision: 1,
              }),
            );
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
        });
      }

      if (
        method === 'POST' &&
        url.pathname === '/v1/inbox/inb_real_99/resolve'
      ) {
        const rawBody = typeof init?.body === 'string' ? init.body : '{}';
        const parsed = JSON.parse(rawBody) as Record<string, unknown>;
        resolvePayloads.push({ path: url.pathname, body: parsed });
        // 授权通过后服务端继续流式输出正文并推送 run.state = completed
        streamController?.enqueue(
          formatFrame(2, 'text.delta', {
            delta: '校验通过，结论安全可带回。',
          }),
        );
        streamController?.enqueue(
          formatFrame(3, 'run.state', {
            status: 'completed',
          }),
        );
        streamController?.close();
        streamController = null;
        return new Response(
          JSON.stringify({
            id: 'inb_real_99',
            bot_id: SEED_BOT_IDS.devLead,
            session_id: activeSideSessionId,
            run_id: 'run_side_99',
            kind: 'cmd',
            state: 'resolved',
            title: 'Run check',
            summary: 'go test ./...',
            payload: {},
            revision: 2,
            created_at: '2026-12-23T08:00:00Z',
          }),
          {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }

      if (
        method === 'POST' &&
        /^\/v1\/sessions\/sess_main_live_btw\/side-chats\/[^/]+\/merge$/.test(
          url.pathname,
        )
      ) {
        mergeCalls.push(url.pathname);
        return new Response(
          JSON.stringify({
            error: {
              code: 'SESSION_BUSY',
              message: 'Main session is currently busy',
            },
          }),
          {
            status: 409,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }

      return baseFetch(input, init);
    };

    const tabId = 'fork:sess_main_live_btw:1';
    getSideChatState().ensureThread({
      id: tabId,
      sourceSessionId: sourceSession.id,
      botId: SEED_BOT_IDS.devLead,
      title: 'Main Task',
      pendingPrompt: '帮我核对一下重试逻辑',
    });

    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          botId: SEED_BOT_IDS.devLead,
          title: 'Main Task',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    // Pending prompt auto-dispatches and receives real inb_* approval (zero apr-* fabrication)
    const approvalCard = await screen.findByTestId('side-chat-approval');
    expect(approvalCard).toHaveAttribute('data-approval-id', 'inb_real_99');

    await user.click(screen.getByRole('button', { name: '允许执行' }));
    await waitFor(() => {
      expect(resolvePayloads).toHaveLength(1);
    });
    expect(resolvePayloads[0]?.path).toBe('/v1/inbox/inb_real_99/resolve');
    expect(resolvePayloads[0]?.body).toMatchObject({
      kind: 'cmd',
      decision: 'allow',
      expected_args_hash: 'sha256_abc',
      expected_revision: 1,
    });

    // After stream completes, 409 SESSION_BUSY on merge displays natural-language hint without exposing raw error code
    const mergeBtn = await screen.findByTestId('side-question-merge-btn');
    await waitFor(() => {
      expect(mergeBtn).toBeEnabled();
    });
    await user.click(mergeBtn);

    await waitFor(() => {
      expect(mergeCalls).toHaveLength(1);
    });
    const conflictHint = await screen.findByTestId(
      'side-question-conflict-hint',
    );
    expect(conflictHint).toBeInTheDocument();
    expect(conflictHint.textContent).not.toContain('409');
    expect(conflictHint.textContent).not.toContain('SESSION_BUSY');
  });
});
