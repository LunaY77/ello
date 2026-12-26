// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { StrictMode, useState } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';

import { LiveSideQuestionPane } from './LiveSideQuestionPane';
import { SideQuestionFoldRow } from './SideQuestionFoldRow';

import {
  bindSideChatHostSignal,
  getActiveSideChatFlight,
  getSideChatState,
  setActiveSideChatFlight,
} from '@/features/session';
import { getConnectionActions } from '@/store/connection';
import { getOverlaysState } from '@/store/overlays';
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

  it('auto-sends pendingPrompt from side-chat-store, resolves real inb_* approval (never apr-*), and handles 409 common.resource_busy gracefully', async () => {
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
        /^\/v1\/sessions\/sess_main_live_btw\/side-chats\/[^/]+\/merge-preview$/.test(
          url.pathname,
        )
      ) {
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: activeSideSessionId,
            draft_conclusion: '- 校验通过，结论安全可带回。',
            turns_analyzed: 2,
            distilled_by: 'heuristic',
            model: null,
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
            type: 'urn:ello:error:common.resource_busy',
            title: 'Resource Busy',
            status: 409,
            code: 'common.resource_busy',
            detail: 'Main session is currently busy',
            origin: 'client',
            retryable: true,
          }),
          {
            status: 409,
            headers: {
              'Content-Type': 'application/problem+json; charset=utf-8',
            },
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

    // After stream completes, clicking merge opens editable confirmation modal;
    // confirming against 409 common.resource_busy closes modal and displays natural-language hint
    const mergeBtn = await screen.findByTestId('side-question-merge-btn');
    await waitFor(() => {
      expect(mergeBtn).toBeEnabled();
    });
    await user.click(mergeBtn);

    const confirmBtn = await screen.findByTestId(
      'side-question-merge-confirm-btn',
    );
    await waitFor(() => {
      expect(confirmBtn).toBeEnabled();
    });
    await user.click(confirmBtn);

    await waitFor(() => {
      expect(mergeCalls).toHaveLength(1);
    });
    const conflictHint = await screen.findByTestId(
      'side-question-conflict-hint',
    );
    expect(conflictHint).toBeInTheDocument();
    expect(conflictHint.textContent).not.toContain('409');
    expect(conflictHint.textContent).not.toContain('common.resource_busy');
  });

  it('keeps active SSE alive across locale changes and immediately aborts side SSE when sendMessage fails', async () => {
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_stream_guards',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Stream guard task',
    });

    const streamSignals: AbortSignal[] = [];
    let releaseSendError: (() => void) | null = null;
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
        if (init?.signal) streamSignals.push(init.signal);
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            init?.signal?.addEventListener(
              'abort',
              () => {
                try {
                  controller.close();
                } catch {
                  // already closed
                }
              },
              { once: true },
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
        /^\/v1\/sessions\/([^/]+)\/messages$/.test(url.pathname) &&
        !url.pathname.includes(sourceSession.id)
      ) {
        await new Promise<void>((resolve) => {
          releaseSendError = resolve;
        });
        return new Response(
          JSON.stringify({
            type: 'urn:ello:error:common.internal_error',
            title: 'Internal Server Error',
            status: 500,
            code: 'common.internal_error',
            detail: 'Send failed',
            origin: 'system',
            retryable: false,
          }),
          {
            status: 500,
            headers: {
              'Content-Type': 'application/problem+json; charset=utf-8',
            },
          },
        );
      }

      return baseFetch(input, init);
    };

    const tabId = 'fork:sess_main_stream_guards:1';
    getSideChatState().ensureThread({
      id: tabId,
      sourceSessionId: sourceSession.id,
      botId: SEED_BOT_IDS.devLead,
      title: 'Stream guard task',
      pendingPrompt: '检查流生命周期',
    });

    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          botId: SEED_BOT_IDS.devLead,
          title: 'Stream guard task',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    await waitFor(() => {
      expect(streamSignals).toHaveLength(1);
    });

    // Switching locale must NOT abort the active side SSE
    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(streamSignals[0]?.aborted).toBe(false);

    // When sendMessage rejects, the opened SSE controller MUST abort immediately (zero leak)
    act(() => {
      releaseSendError?.();
    });
    await waitFor(() => {
      expect(streamSignals[0]?.aborted).toBe(true);
    });
    await waitFor(() => {
      expect(getSideChatState().threads[tabId]?.status).toBe('error');
    });
  });

  it('attaches live SSE when reopening a running side chat and guards concurrent merge/promote clicks', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const runningSideId = 'sess_side_running_1';
    const sourceSession = backend.addSession({
      id: 'sess_main_reopen',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Reopen parent',
      side_chats: [
        {
          id: runningSideId,
          title: 'Running side question',
          status: 'active',
          has_active_run: true,
          updated_at: '2026-12-23T08:00:01Z',
        },
      ],
    });

    const encoder = new TextEncoder();
    const formatFrame = (
      seq: number,
      event: string,
      payload: Record<string, unknown>,
    ): Uint8Array =>
      encoder.encode(
        `id: ${String(seq)}\nevent: ${event}\ndata: ${JSON.stringify({
          seq,
          event,
          session_id: runningSideId,
          run_id: 'run_reopen_1',
          harness: 'native',
          at: '2026-12-23T08:00:02Z',
          payload,
        })}\n\n`,
      );

    let reattachedStreamOpens = 0;
    let mergeRequests = 0;
    let promoteRequests = 0;
    let releaseMerge: (() => void) | null = null;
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
        url.pathname === `/v1/sessions/${runningSideId}/records`
      ) {
        return new Response(
          JSON.stringify({
            items: [
              {
                seq: 1,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'user',
                    content: [{ type: 'input_text', text: '正在运行的旁问' }],
                  },
                  meta: { at: '2026-12-23T08:00:00Z' },
                },
              },
            ],
            has_more: false,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      if (
        method === 'GET' &&
        url.pathname === `/v1/sessions/${runningSideId}/stream`
      ) {
        reattachedStreamOpens += 1;
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(
              formatFrame(2, 'text.delta', { delta: '已自动附着并完成回复。' }),
            );
            controller.enqueue(
              formatFrame(3, 'run.state', { status: 'completed' }),
            );
            controller.close();
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
        });
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${runningSideId}/merge-preview`
      ) {
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: runningSideId,
            draft_conclusion: '- 已自动附着并完成回复。',
            turns_analyzed: 2,
            distilled_by: 'heuristic',
            model: null,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${runningSideId}/merge`
      ) {
        mergeRequests += 1;
        await new Promise<void>((resolve) => {
          releaseMerge = resolve;
        });
        return new Response(JSON.stringify({ merged: true }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      if (
        method === 'POST' &&
        url.pathname === `/v1/sessions/${runningSideId}/promote`
      ) {
        promoteRequests += 1;
        return new Response(JSON.stringify({ id: 'sess_promoted_bad' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      return baseFetch(input, init);
    };

    const tabId = `fork:${runningSideId}`;
    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          sideSessionId: runningSideId,
          botId: SEED_BOT_IDS.devLead,
          title: 'Running side question',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    // Reopening a has_active_run side chat attaches live SSE, receives text, and settles to active (merge enabled)
    await waitFor(() => {
      expect(reattachedStreamOpens).toBe(1);
    });
    expect(
      await screen.findByText('已自动附着并完成回复。'),
    ).toBeInTheDocument();

    const mergeBtn = screen.getByTestId('side-question-merge-btn');
    const promoteBtn = screen.getByTestId('side-question-promote-btn');
    await waitFor(() => {
      expect(mergeBtn).toBeEnabled();
      expect(promoteBtn).toBeEnabled();
    });

    // Open preview modal, confirm merge, and verify synchronous mutex blocks concurrent promote
    await user.click(mergeBtn);
    const confirmBtn = await screen.findByTestId(
      'side-question-merge-confirm-btn',
    );
    await waitFor(() => {
      expect(confirmBtn).toBeEnabled();
    });
    await user.click(confirmBtn);
    fireEvent.click(promoteBtn);
    expect(mergeRequests).toBe(1);
    expect(promoteRequests).toBe(0);
    expect(promoteBtn).toBeDisabled();

    act(() => {
      releaseMerge?.();
    });
    await waitFor(() => {
      expect(getSideChatState().threads[tabId]?.status).toBe('merged');
    });
    expect(promoteRequests).toBe(0);
  });

  it('survives React StrictMode double-mount for /btw <question>, sends forkSession -> sendMessage once, renders Markdown, and shows origin snippet', async () => {
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_strict_btw',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'StrictMode Parent',
    });

    const forkPayloads: Array<Record<string, unknown>> = [];
    const sendPayloads: Array<{ path: string; body: Record<string, unknown> }> =
      [];
    const encoder = new TextEncoder();
    let streamController: ReadableStreamDefaultController<Uint8Array> | null =
      null;
    let createdSideId = '';

    const formatFrame = (
      seq: number,
      event: string,
      payload: Record<string, unknown>,
    ): Uint8Array =>
      encoder.encode(
        `id: ${String(seq)}\nevent: ${event}\ndata: ${JSON.stringify({
          seq,
          event,
          session_id: createdSideId,
          run_id: 'run_strict_1',
          harness: 'native',
          at: '2026-12-24T09:00:00Z',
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
        method === 'POST' &&
        url.pathname === `/v1/sessions/${sourceSession.id}/fork`
      ) {
        const parsed = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as Record<string, unknown>;
        forkPayloads.push(parsed);
        // 模拟真实网络微延迟，确保 StrictMode 同步卸载/重挂落在 forkSession 返回之前
        await Promise.resolve();
        const res = await baseFetch(input, init);
        const cloned = res.clone();
        const data = (await cloned.json()) as { session?: { id?: string } };
        if (data.session?.id) {
          createdSideId = data.session.id;
        }
        return res;
      }

      if (
        method === 'GET' &&
        /^\/v1\/sessions\/([^/]+)\/stream$/.test(url.pathname) &&
        !url.pathname.includes(sourceSession.id)
      ) {
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            streamController = controller;
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
        });
      }

      if (
        method === 'POST' &&
        /^\/v1\/sessions\/([^/]+)\/messages$/.test(url.pathname) &&
        !url.pathname.includes(sourceSession.id)
      ) {
        const parsed = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as Record<string, unknown>;
        sendPayloads.push({ path: url.pathname, body: parsed });
        streamController?.enqueue(
          formatFrame(1, 'text.delta', {
            delta:
              '重点结论：**只读旁路** 支持 `backoff()` 与列表：\n\n- 保持主线纯净\n- 支持独立模型',
          }),
        );
        streamController?.enqueue(
          formatFrame(2, 'run.state', { status: 'completed' }),
        );
        streamController?.close();
        streamController = null;
        return new Response(
          JSON.stringify({
            session_id: createdSideId,
            disposition: 'started',
            delivery_mode: 'auto',
            input_id: 'inp_strict_1',
            run_id: 'run_strict_1',
          }),
          { status: 202, headers: { 'Content-Type': 'application/json' } },
        );
      }

      return baseFetch(input, init);
    };

    const tabId = 'fork:sess_main_strict_btw:strict1';
    getSideChatState().ensureThread({
      id: tabId,
      sourceSessionId: sourceSession.id,
      sourceNodeId: 'nd_anchor_turn1',
      sourceSeq: 2,
      originSnippet: '核对指数退避重试参数',
      botId: SEED_BOT_IDS.devLead,
      title: '为什么选指数退避？',
      pendingPrompt: '为什么选指数退避？',
    });

    renderWithProviders(
      <StrictMode>
        <LiveSideQuestionPane
          tab={{
            id: tabId,
            kind: 'fork',
            sourceSessionId: sourceSession.id,
            sourceNodeId: 'nd_anchor_turn1',
            sourceSeq: 2,
            botId: SEED_BOT_IDS.devLead,
            title: '为什么选指数退避？',
            excerpt: '核对指数退避重试参数',
          }}
          fallbackBotId={SEED_BOT_IDS.devLead}
        />
      </StrictMode>,
      { shell },
    );

    // Must execute forkSession exactly once and sendMessage exactly once (zero StrictMode swallow/orphan)
    await waitFor(() => {
      expect(sendPayloads).toHaveLength(1);
    });
    expect(forkPayloads).toHaveLength(1);
    expect(forkPayloads[0]).toMatchObject({
      mode: 'btw',
      up_to_node_id: 'nd_anchor_turn1',
    });

    // Origin provenance banner renders cleanly
    expect(screen.getByTestId('side-question-origin')).toHaveTextContent(
      '源自「核对指数退避重试参数」',
    );

    // Assistant reply renders structured Markdown (strong, inline code, list) with zero raw ** syntax
    const assistantMsg = await screen.findByTestId(
      'side-question-assistant-msg',
    );
    await waitFor(() => {
      expect(
        assistantMsg.querySelector('[data-streamdown="strong"], strong')
          ?.textContent,
      ).toBe('只读旁路');
    });
    expect(assistantMsg.querySelector('code')?.textContent).toBe('backoff()');
    expect(assistantMsg.querySelectorAll('li').length).toBeGreaterThanOrEqual(
      2,
    );
    expect(assistantMsg.textContent).not.toContain('**只读旁路**');
  });

  it('supports independent model switching via ModelPickerPopover without mutating parent session and slices records after btw.branch_boundary', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const sideId = 'sess_side_model_pick';
    const sourceSession = backend.addSession({
      id: 'sess_main_model_isolation',
      bot_id: SEED_BOT_IDS.devLead,
      harness_id: 'claude',
      title: 'Parent Model Session',
      side_chats: [
        {
          id: sideId,
          title: 'Model Switch Side',
          status: 'active',
          has_active_run: false,
          updated_at: '2026-12-24T09:00:00Z',
          origin_snippet: '父会话摘录首行',
        },
      ],
    });
    backend.addSession({
      id: sideId,
      bot_id: SEED_BOT_IDS.devLead,
      harness_id: 'claude',
      session_kind: 'btw',
      forked_from_session_id: sourceSession.id,
      title: 'Model Switch Side',
    });

    const patchCalls: Array<{ path: string; body: Record<string, unknown> }> =
      [];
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
        url.pathname === `/v1/sessions/${sideId}/records`
      ) {
        return new Response(
          JSON.stringify({
            items: [
              {
                seq: 1,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'user',
                    content: [
                      {
                        type: 'input_text',
                        text: '父会话旧消息不应出现在旁问',
                      },
                    ],
                  },
                  meta: { at: '2026-12-24T08:50:00Z' },
                },
              },
              {
                seq: 2,
                kind: 'system.notice',
                data: {
                  code: 'btw.branch_boundary',
                  text: '--- [Branch Boundary] ---',
                },
              },
              {
                seq: 3,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'user',
                    content: [{ type: 'input_text', text: '旁问真实问题' }],
                  },
                  meta: { at: '2026-12-24T09:00:00Z' },
                },
              },
              {
                seq: 4,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'assistant',
                    content: [{ type: 'output_text', text: '旁问真实答复' }],
                  },
                  meta: { at: '2026-12-24T09:00:01Z' },
                },
              },
            ],
            has_more: false,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      if (method === 'PATCH' && /^\/v1\/sessions\/[^/]+$/.test(url.pathname)) {
        const parsed = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as Record<string, unknown>;
        patchCalls.push({ path: url.pathname, body: parsed });
      }

      return baseFetch(input, init);
    };

    const tabId = `fork:${sideId}`;
    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          sideSessionId: sideId,
          botId: SEED_BOT_IDS.devLead,
          title: 'Model Switch Side',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    // Reopening slices cleanly at btw.branch_boundary: parent message hidden, side Q&A visible
    expect(await screen.findByText('旁问真实问题')).toBeInTheDocument();
    expect(await screen.findByText('旁问真实答复')).toBeInTheDocument();
    expect(screen.queryByText('父会话旧消息不应出现在旁问')).toBeNull();

    // Open ModelPickerPopover in side pane and choose another available model
    const pickerTrigger = await screen.findByTestId('model-picker-trigger');
    await user.click(pickerTrigger);
    const menu = await screen.findByTestId('model-picker-menu');
    const optionButtons = Array.from(
      menu.querySelectorAll<HTMLButtonElement>('button[data-model-id]'),
    );
    const targetOption = optionButtons.find(
      (btn) => btn.getAttribute('aria-checked') !== 'true',
    );
    expect(targetOption).toBeTruthy();
    if (!targetOption) {
      throw new Error('expected alternative model option');
    }
    const chosenModelId = targetOption.getAttribute('data-model-id') ?? '';
    await user.click(targetOption);

    // PATCH must target ONLY the side session with expected_revision and never touch parent session
    await waitFor(() => {
      expect(patchCalls).toHaveLength(1);
    });
    expect(patchCalls[0]?.path).toBe(`/v1/sessions/${sideId}`);
    expect(patchCalls[0]?.body).toMatchObject({
      model_override: chosenModelId,
    });
    expect(typeof patchCalls[0]?.body.expected_revision).toBe('number');
    // Server confirmation clears local/store optimistic override so server truth wins
    await waitFor(() => {
      expect(getSideChatState().threads[tabId]?.modelOverride).toBeUndefined();
    });
  });

  it('aborts SSE immediately when transitioning launching -> streaming after permanent unmount, and resets flights on host switch/disconnect', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_launch_unmount',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Launch Unmount Main',
    });

    const streamSignals: AbortSignal[] = [];
    let releaseSendMessage: () => void = () => undefined;
    const sendGate = new Promise<void>((resolve) => {
      releaseSendMessage = resolve;
    });
    let sendStarted = false;
    const sideId = 'sess_side_launch_unmount';

    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof Request
            ? input.url
            : input.toString(),
      );
      const method = (init?.method ?? 'GET').toUpperCase();

      if (
        method === 'POST' &&
        url.pathname === `/v1/sessions/${sourceSession.id}/fork`
      ) {
        const sideSession = backend.addSession({
          id: sideId,
          bot_id: SEED_BOT_IDS.devLead,
          title: 'Launch Unmount Side',
          session_kind: 'btw',
          forked_from_session_id: sourceSession.id,
        });
        return new Response(
          JSON.stringify({
            session: sideSession,
            forked_from_session_id: sourceSession.id,
            forked_at_node_id: null,
            copied_nodes: 1,
          }),
          { status: 201, headers: { 'content-type': 'application/json' } },
        );
      }

      if (
        method === 'GET' &&
        url.pathname === `/v1/sessions/${sideId}/stream`
      ) {
        const signal = init?.signal;
        if (signal) streamSignals.push(signal);
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            signal?.addEventListener('abort', () => {
              try {
                controller.close();
              } catch {
                // already closed
              }
            });
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'content-type': 'text/event-stream' },
        });
      }

      if (
        method === 'POST' &&
        url.pathname === `/v1/sessions/${sideId}/messages`
      ) {
        sendStarted = true;
        await sendGate;
        return new Response(
          JSON.stringify({
            input_id: 'in_unmount_1',
            run_id: 'run_unmount_1',
            session_id: sideId,
            delivery: 'started',
          }),
          { status: 202, headers: { 'content-type': 'application/json' } },
        );
      }

      return baseFetch(input, init);
    };

    const tabId = 'fork:launch-unmount';
    function ToggleablePane() {
      const [open, setOpen] = useState(true);
      return (
        <div>
          <button
            type="button"
            data-testid="close-tab-now"
            onClick={() => {
              setOpen(false);
            }}
          >
            Close
          </button>
          {open ? (
            <LiveSideQuestionPane
              tab={{
                id: tabId,
                kind: 'fork',
                sourceSessionId: sourceSession.id,
                botId: SEED_BOT_IDS.devLead,
                title: 'Launch Unmount',
              }}
              initialPrompt="测试建链阶段关标签"
              fallbackBotId={SEED_BOT_IDS.devLead}
            />
          ) : null}
        </div>
      );
    }

    renderWithProviders(<ToggleablePane />, { shell });

    // Wait until SSE opened and sendMessage is in-flight while flight is still launching
    await waitFor(() => {
      expect(sendStarted).toBe(true);
      expect(streamSignals).toHaveLength(1);
    });
    expect(getActiveSideChatFlight(tabId)?.stage).toBe('launching');

    // Permanently unmount pane during launching (host connection stays alive)
    await user.click(screen.getByTestId('close-tab-now'));
    await new Promise((resolve) => setTimeout(resolve, 10));
    expect(streamSignals[0]?.aborted).toBe(false);

    // Finish sendMessage -> promoting to streaming must re-check mount count and abort SSE immediately
    await act(async () => {
      releaseSendMessage();
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(streamSignals[0]?.aborted).toBe(true);
      expect(getActiveSideChatFlight(tabId)).toBeUndefined();
    });

    // Host switch / disconnect resets module-level flights and cached side-chat state
    const hostLife = new AbortController();
    bindSideChatHostSignal(hostLife.signal);
    const flightController = new AbortController();
    getSideChatState().ensureThread({
      id: 'fork:host-switch',
      sourceSessionId: sourceSession.id,
      botId: SEED_BOT_IDS.devLead,
      title: 'Host Switch Thread',
    });
    setActiveSideChatFlight('fork:host-switch', {
      tabId: 'fork:host-switch',
      controller: flightController,
      stage: 'launching',
      sideSessionId: null,
      turnId: 'a-host-switch',
      prompt: 'test',
    });
    hostLife.abort();
    expect(flightController.signal.aborted).toBe(true);
    expect(getActiveSideChatFlight('fork:host-switch')).toBeUndefined();
    expect(Object.keys(getSideChatState().threads)).toHaveLength(0);

    // Connection store transition from live -> new host beginConnection also clears side-chat store
    const reconnectFlight = new AbortController();
    getSideChatState().ensureThread({
      id: 'fork:reconnect',
      sourceSessionId: sourceSession.id,
      botId: SEED_BOT_IDS.devLead,
      title: 'Reconnect Thread',
    });
    setActiveSideChatFlight('fork:reconnect', {
      tabId: 'fork:reconnect',
      controller: reconnectFlight,
      stage: 'streaming',
      sideSessionId: null,
      turnId: 'a-reconnect',
      prompt: 'test',
    });
    getConnectionActions().markLive();
    getConnectionActions().beginConnection();
    expect(reconnectFlight.signal.aborted).toBe(true);
    expect(getActiveSideChatFlight('fork:reconnect')).toBeUndefined();
    expect(Object.keys(getSideChatState().threads)).toHaveLength(0);
  });

  it('rolls back optimistic model selection on PATCH failure and safely retries once on 409 common.revision_conflict', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_model_rollback',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Model Rollback Main',
    });
    const sideId = 'sess_side_model_rollback';
    const sideSession = backend.addSession({
      id: sideId,
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Model Rollback Side',
      session_kind: 'btw',
      forked_from_session_id: sourceSession.id,
    });
    const initialModel =
      sideSession.overrides.model ?? sideSession.effective_config.model;

    let failMode: '500' | '409-then-ok' = '500';
    let conflictCount = 0;
    const patchCalls: Array<Record<string, unknown>> = [];

    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof Request
            ? input.url
            : input.toString(),
      );
      const method = (init?.method ?? 'GET').toUpperCase();

      if (method === 'PATCH' && url.pathname === `/v1/sessions/${sideId}`) {
        const rawBody = typeof init?.body === 'string' ? init.body : '{}';
        const parsed = JSON.parse(rawBody) as Record<string, unknown>;
        patchCalls.push(parsed);
        if (failMode === '500') {
          return new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'Model switch failed',
              origin: 'system',
              retryable: false,
            }),
            {
              status: 500,
              headers: {
                'content-type': 'application/problem+json; charset=utf-8',
              },
            },
          );
        }
        if (conflictCount === 0) {
          conflictCount += 1;
          // Bump server revision so refetch observes the fresh revision
          sideSession.revision += 1;
          return new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.revision_conflict',
              title: 'Revision Conflict',
              status: 409,
              code: 'common.revision_conflict',
              detail: 'Stale revision',
              origin: 'client',
              retryable: true,
            }),
            {
              status: 409,
              headers: {
                'content-type': 'application/problem+json; charset=utf-8',
              },
            },
          );
        }
      }

      return baseFetch(input, init);
    };

    const tabId = `fork:${sideId}`;
    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          sideSessionId: sideId,
          botId: SEED_BOT_IDS.devLead,
          title: 'Model Rollback Side',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    const pickerTrigger = await screen.findByTestId('model-picker-trigger');
    // Wait until useSession + useHarnesses hydrate the real server model label
    await waitFor(() => {
      expect(pickerTrigger.textContent).toMatch(/Claude|Gemini|GPT|MiniMax/i);
    });
    const initialTriggerLabel = pickerTrigger.textContent;

    // 1. Trigger 500 failure -> UI and store override must roll back to previous model
    await user.click(pickerTrigger);
    const menu1 = await screen.findByTestId('model-picker-menu');
    const option1 = Array.from(
      menu1.querySelectorAll<HTMLButtonElement>('button[data-model-id]'),
    ).find((btn) => btn.getAttribute('aria-checked') !== 'true');
    if (!option1) throw new Error('expected alternative model option');
    const chosenModelId = option1.getAttribute('data-model-id') ?? '';
    expect(chosenModelId).not.toBe(initialModel);
    await user.click(option1);

    await waitFor(() => {
      expect(patchCalls).toHaveLength(1);
      expect(getSideChatState().threads[tabId]?.modelOverride).toBeUndefined();
      expect(screen.getByTestId('model-picker-trigger').textContent).toBe(
        initialTriggerLabel,
      );
    });

    // 2. Trigger 409 common.revision_conflict -> refreshes fresh revision and retries once to server truth
    failMode = '409-then-ok';
    await user.click(screen.getByTestId('model-picker-trigger'));
    const menu2 = await screen.findByTestId('model-picker-menu');
    const option2 = menu2.querySelector<HTMLButtonElement>(
      `button[data-model-id="${chosenModelId}"]`,
    );
    if (!option2) throw new Error('expected target model option on retry');
    await user.click(option2);

    await waitFor(() => {
      expect(patchCalls).toHaveLength(3);
    });
    expect(patchCalls[2]?.model_override).toBe(chosenModelId);
    expect(patchCalls[2]?.expected_revision).toBe(sideSession.revision - 1);
    await waitFor(() => {
      expect(getSideChatState().threads[tabId]?.modelOverride).toBeUndefined();
      expect(screen.getByTestId('model-picker-trigger').textContent).not.toBe(
        initialTriggerLabel,
      );
    });
  });

  it('supports editable merge preview modal with mode switch, re-distill, native browser occlusion, and edited Markdown submission', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_distill_modal',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Distill Main',
    });
    const sideId = 'sess_side_distill_modal';
    backend.addSession({
      id: sideId,
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'btw',
      forked_from_session_id: sourceSession.id,
      title: 'WAL 锁机制排查',
    });

    const previewCalls: Array<{ mode?: string }> = [];
    const mergeBodies: Array<Record<string, unknown>> = [];
    let previewSeq = 0;

    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof Request
            ? input.url
            : input.toString(),
      );
      const method = (init?.method ?? 'GET').toUpperCase();

      if (
        method === 'GET' &&
        url.pathname === `/v1/sessions/${sideId}/records`
      ) {
        return new Response(
          JSON.stringify({
            items: [
              {
                seq: 1,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'user',
                    content: [{ type: 'input_text', text: 'WAL 会阻塞读吗？' }],
                  },
                  meta: { at: '2026-12-24T10:00:00Z' },
                },
              },
              {
                seq: 2,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'assistant',
                    content: [{ type: 'output_text', text: '读不阻塞写。' }],
                  },
                  meta: { at: '2026-12-24T10:00:01Z' },
                },
              },
            ],
            has_more: false,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${sideId}/merge-preview`
      ) {
        previewSeq += 1;
        const parsed = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as { mode?: string };
        previewCalls.push(parsed);
        const isVerbatim = parsed.mode === 'verbatim_tail';
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: sideId,
            draft_conclusion: isVerbatim
              ? '- **user**: WAL 会阻塞读吗？\n- **assistant**: 读不阻塞写。'
              : `- **要点 #${String(previewSeq)}**：WAL 读写分离不阻塞`,
            turns_analyzed: 4,
            distilled_by: isVerbatim ? 'verbatim' : 'llm',
            model: isVerbatim ? null : 'gemini-2.5-flash',
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${sideId}/merge`
      ) {
        const parsed = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as Record<string, unknown>;
        mergeBodies.push(parsed);
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: sideId,
            merged_node_id: 'nd_merged_1',
            merged_seq: 10,
            summary: `<side_chat_conclusion session_id="${sideId}">\n${typeof parsed.conclusion === 'string' ? parsed.conclusion : ''}\n</side_chat_conclusion>`,
            turns_merged: 4,
            kv_cache_preserved: true,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      return baseFetch(input, init);
    };

    const tabId = `fork:${sideId}`;
    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          sideSessionId: sideId,
          botId: SEED_BOT_IDS.devLead,
          title: 'WAL 锁机制排查',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    await screen.findByText('读不阻塞写。');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByTestId('side-question-merge-btn'));

    // Modal opens, occludes native browser, and hydrates distilled preview
    expect(
      await screen.findByTestId('side-question-merge-modal'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    const editor = await screen.findByTestId('side-question-merge-editor');
    await waitFor(() => {
      expect(editor).toHaveValue('- **要点 #1**：WAL 读写分离不阻塞');
    });
    expect(
      screen.getByTestId('side-question-merge-distill-meta'),
    ).toHaveTextContent('基于 4 条旁问记录');

    // Switch to verbatim_tail mode
    await user.click(screen.getByTestId('side-question-merge-mode-verbatim'));
    await waitFor(() => {
      expect(editor).toHaveValue(
        '- **user**: WAL 会阻塞读吗？\n- **assistant**: 读不阻塞写。',
      );
    });

    // Switch back to distilled summary and click re-distill
    await user.click(screen.getByTestId('side-question-merge-mode-summary'));
    await waitFor(() => {
      expect(editor).toHaveValue('- **要点 #3**：WAL 读写分离不阻塞');
    });
    await user.click(screen.getByTestId('side-question-merge-redistill-btn'));
    await waitFor(() => {
      expect(editor).toHaveValue('- **要点 #4**：WAL 读写分离不阻塞');
    });
    expect(previewCalls.map((c) => c.mode)).toEqual([
      'summary',
      'verbatim_tail',
      'summary',
      'summary',
    ]);

    // User edits the Markdown conclusion and confirms merge
    await user.clear(editor);
    await user.type(editor, '- **最终决定**：使用 WriterDB(1) + ReaderDB(4)');
    await user.click(screen.getByTestId('side-question-merge-confirm-btn'));

    await waitFor(() => {
      expect(mergeBodies).toHaveLength(1);
    });
    expect(mergeBodies[0]).toEqual({
      mode: 'summary',
      conclusion: '- **最终决定**：使用 WriterDB(1) + ReaderDB(4)',
    });
    await waitFor(() => {
      expect(screen.queryByTestId('side-question-merge-modal')).toBeNull();
    });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(getSideChatState().threads[tabId]?.status).toBe('merged');
  });

  it('offers skip-distill quick merge while preview is loading and shows gentle fallback hint without error when distilled_by is heuristic', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_skip_fallback',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Skip Fallback Main',
    });
    const sideId = 'sess_side_skip_fallback';
    backend.addSession({
      id: sideId,
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'btw',
      forked_from_session_id: sourceSession.id,
      title: 'Quick Side',
    });

    let previewMode: 'heuristic' | 'hang' = 'heuristic';
    let previewSignal: AbortSignal | undefined;
    const mergeBodies: Array<Record<string, unknown>> = [];

    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof Request
            ? input.url
            : input.toString(),
      );
      const method = (init?.method ?? 'GET').toUpperCase();

      if (
        method === 'GET' &&
        url.pathname === `/v1/sessions/${sideId}/records`
      ) {
        return new Response(
          JSON.stringify({
            items: [
              {
                seq: 1,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'user',
                    content: [{ type: 'input_text', text: '简单问一句' }],
                  },
                  meta: { at: '2026-12-24T10:00:00Z' },
                },
              },
              {
                seq: 2,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'assistant',
                    content: [{ type: 'output_text', text: '直接答复。' }],
                  },
                  meta: { at: '2026-12-24T10:00:01Z' },
                },
              },
            ],
            has_more: false,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${sideId}/merge-preview`
      ) {
        previewSignal = init?.signal ?? undefined;
        if (previewMode === 'hang') {
          return await new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener(
              'abort',
              () => {
                reject(new DOMException('Aborted', 'AbortError'));
              },
              { once: true },
            );
          });
        }
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: sideId,
            draft_conclusion:
              '- **Question**: 简单问一句\n- **Conclusion**: 直接答复。',
            turns_analyzed: 2,
            distilled_by: 'heuristic',
            model: null,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${sideId}/merge`
      ) {
        const parsed = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as Record<string, unknown>;
        mergeBodies.push(parsed);
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: sideId,
            merged_node_id: 'nd_skip_1',
            merged_seq: 6,
            summary: `<side_chat_conclusion session_id="${sideId}">\n- 直接答复。\n</side_chat_conclusion>`,
            turns_merged: 2,
            kv_cache_preserved: true,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      return baseFetch(input, init);
    };

    const tabId = `fork:${sideId}`;
    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          sideSessionId: sideId,
          botId: SEED_BOT_IDS.devLead,
          title: 'Quick Side',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    await screen.findByText('直接答复。');

    // 1. Heuristic fallback shows a gentle non-error hint (no error alert)
    await user.click(screen.getByTestId('side-question-merge-btn'));
    expect(
      await screen.findByTestId('side-question-merge-fallback-hint'),
    ).toHaveTextContent('已按规则整理要点，可微调后带回');
    expect(screen.queryByRole('alert')).toBeNull();

    // Cancel and re-open while preview is slow/hanging -> stale draft & meta clear immediately during loading
    await user.click(screen.getByTestId('side-question-merge-cancel-btn'));
    await waitFor(() => {
      expect(screen.queryByTestId('side-question-merge-modal')).toBeNull();
    });

    previewMode = 'hang';
    await user.click(screen.getByTestId('side-question-merge-btn'));
    expect(
      await screen.findByTestId('side-question-merge-loading'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('side-question-merge-editor')).toHaveValue('');
    expect(
      screen.queryByTestId('side-question-merge-fallback-hint'),
    ).toBeNull();

    // Click "跳过提炼，直接带回" -> aborts slow preview and submits merge immediately
    await user.click(screen.getByTestId('side-question-merge-skip-btn'));
    await waitFor(() => {
      expect(mergeBodies).toHaveLength(1);
    });
    expect(previewSignal?.aborted).toBe(true);
    expect(mergeBodies[0]).toEqual({ mode: 'summary', conclusion: null });
    expect(getSideChatState().threads[tabId]?.status).toBe('merged');
  });

  it('preserves modal and user-edited draft when merge submission fails with non-409 error', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const sourceSession = backend.addSession({
      id: 'sess_main_preserve_draft',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Preserve Draft Main',
    });
    const sideId = 'sess_side_preserve_draft';
    backend.addSession({
      id: sideId,
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'btw',
      forked_from_session_id: sourceSession.id,
      title: 'Preserve Draft Side',
    });

    let failMergeOnce = true;
    let mergeCalls = 0;
    const baseFetch = backend.fetch;
    const shell = createTestShell(backend);
    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof Request
            ? input.url
            : input.toString(),
      );
      const method = (init?.method ?? 'GET').toUpperCase();

      if (
        method === 'GET' &&
        url.pathname === `/v1/sessions/${sideId}/records`
      ) {
        return new Response(
          JSON.stringify({
            items: [
              {
                seq: 1,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'user',
                    content: [{ type: 'input_text', text: '测试失败保留草稿' }],
                  },
                  meta: { at: '2026-12-24T10:00:00Z' },
                },
              },
              {
                seq: 2,
                kind: 'item',
                data: {
                  item: {
                    type: 'message',
                    role: 'assistant',
                    content: [{ type: 'output_text', text: '原始结论' }],
                  },
                  meta: { at: '2026-12-24T10:00:01Z' },
                },
              },
            ],
            has_more: false,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${sideId}/merge-preview`
      ) {
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: sideId,
            draft_conclusion: '- 初始提炼草稿',
            turns_analyzed: 2,
            distilled_by: 'heuristic',
            model: null,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      if (
        method === 'POST' &&
        url.pathname ===
          `/v1/sessions/${sourceSession.id}/side-chats/${sideId}/merge`
      ) {
        mergeCalls += 1;
        if (failMergeOnce) {
          failMergeOnce = false;
          return new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.internal_error',
              title: 'Internal Server Error',
              status: 500,
              code: 'common.internal_error',
              detail: 'Temporary failure',
              origin: 'system',
              retryable: false,
            }),
            {
              status: 500,
              headers: {
                'content-type': 'application/problem+json; charset=utf-8',
              },
            },
          );
        }
        return new Response(
          JSON.stringify({
            main_session_id: sourceSession.id,
            side_chat_id: sideId,
            merged_node_id: 'nd_retry_ok',
            merged_seq: 9,
            summary: `<side_chat_conclusion session_id="${sideId}">\n- 用户精修后的结论\n</side_chat_conclusion>`,
            turns_merged: 2,
            kv_cache_preserved: true,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      }

      return baseFetch(input, init);
    };

    const tabId = `fork:${sideId}`;
    renderWithProviders(
      <LiveSideQuestionPane
        tab={{
          id: tabId,
          kind: 'fork',
          sourceSessionId: sourceSession.id,
          sideSessionId: sideId,
          botId: SEED_BOT_IDS.devLead,
          title: 'Preserve Draft Side',
        }}
        fallbackBotId={SEED_BOT_IDS.devLead}
      />,
      { shell },
    );

    await screen.findByText('原始结论');
    await user.click(screen.getByTestId('side-question-merge-btn'));

    const editor = await screen.findByTestId('side-question-merge-editor');
    await waitFor(() => {
      expect(editor).toHaveValue('- 初始提炼草稿');
    });

    await user.clear(editor);
    await user.type(editor, '- 用户精修后的结论');

    // First submit fails with 500 -> modal MUST stay open and keep edited text intact
    await user.click(screen.getByTestId('side-question-merge-confirm-btn'));
    await waitFor(() => {
      expect(mergeCalls).toBe(1);
    });
    expect(screen.getByTestId('side-question-merge-modal')).toBeInTheDocument();
    expect(screen.getByTestId('side-question-merge-editor')).toHaveValue(
      '- 用户精修后的结论',
    );

    // Retry succeeds and closes modal cleanly
    await user.click(screen.getByTestId('side-question-merge-confirm-btn'));
    await waitFor(() => {
      expect(mergeCalls).toBe(2);
      expect(screen.queryByTestId('side-question-merge-modal')).toBeNull();
    });
    expect(getSideChatState().threads[tabId]?.status).toBe('merged');
  });

  it('strips <side_chat_conclusion> XML envelope cleanly in SideQuestionFoldRow and renders Markdown', () => {
    renderWithProviders(
      <SideQuestionFoldRow
        data={{
          id: 'sess_side_xml_fold',
          tabId: 'fork:main:sess_side_xml_fold',
          question: 'WAL 并发验证',
          status: 'merged',
          conclusionSummary:
            '<side_chat_conclusion session_id="sess_side_xml_fold">\n- **核心结论**：启用 `WAL` 模式\n</side_chat_conclusion>',
          turnCount: 4,
        }}
        onOpen={() => undefined}
      />,
    );

    const card = screen.getByTestId(
      'side-question-conclusion-sess_side_xml_fold',
    );
    expect(card.textContent).toContain('核心结论');
    expect(card.textContent).not.toContain('<side_chat_conclusion');
    expect(card.textContent).not.toContain('</side_chat_conclusion>');
    expect(card.querySelector('strong')?.textContent).toBe('核心结论');
    expect(card.querySelector('code')?.textContent).toBe('WAL');
  });
});
