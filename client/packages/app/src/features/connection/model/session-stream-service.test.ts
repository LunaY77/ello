import { QueryClient } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import { queryKeys } from './query-keys';
import { SessionStreamService } from './session-stream-service';
import { getTranscriptResyncEpoch } from './transcript-resync';

import type { ApiClient, Session, SessionStreamHandlers } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';

describe('SessionStreamService terminal sidebar synchronization', () => {
  it('clears active_run in session/list caches and invalidates bots & sessions on terminal run.state and run.activity frames', () => {
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected seed bot');
    const session: Session = {
      ...backend.addSession({
        id: 'sess_stream_cancel',
        title: 'Stream Cancel',
        bot_id: bot.id,
      }),
      active_run: {
        id: 'run_stream_1',
        status: 'running',
        started_at: '2026-12-25T00:00:00Z',
        current_activity: 'Streaming',
      },
    };

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData<Session>(queryKeys.session(session.id), session);
    queryClient.setQueryData<{ items: Session[] }>(['sessions'], {
      items: [session],
    });

    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');
    let streamHandlers: SessionStreamHandlers | null = null;
    const stubApi = {
      streamSession: (
        _sid: string,
        handlers: SessionStreamHandlers,
        signal: AbortSignal,
      ) => {
        streamHandlers = handlers;
        return new Promise<void>((resolve) => {
          signal.addEventListener(
            'abort',
            () => {
              resolve();
            },
            { once: true },
          );
        });
      },
    } as unknown as ApiClient;

    const controller = new AbortController();
    const svc = new SessionStreamService({
      api: stubApi,
      queryClient,
      signal: controller.signal,
      onUnauthorized: vi.fn(),
    });
    svc.open(session.id);
    const handlers = streamHandlers as SessionStreamHandlers | null;
    if (!handlers) throw new Error('expected active session stream handlers');

    // 1. Terminal run.state (cancelled) refreshes ['bots'], ['sessions'], and botDetail
    handlers.onFrame({
      kind: 'event',
      data: {
        seq: 1,
        event: 'run.state',
        session_id: session.id,
        run_id: 'run_stream_1',
        harness: 'native',
        payload: { status: 'cancelled' },
        at: '2026-12-25T00:00:05Z',
      },
    });

    expect(
      queryClient.getQueryData<Session>(queryKeys.session(session.id))
        ?.active_run,
    ).toBeNull();
    expect(
      queryClient.getQueryData<{ items: Session[] }>(['sessions'])?.items[0]
        ?.active_run,
    ).toBeNull();
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['sessions'] });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.botDetail(bot.id),
    });

    // 2. Terminal run.state (completed / failed) also refreshes ['bots'] and ['sessions']
    invalidateSpy.mockClear();
    queryClient.setQueryData<Session>(queryKeys.session(session.id), session);
    handlers.onFrame({
      kind: 'event',
      data: {
        seq: 2,
        event: 'run.state',
        session_id: session.id,
        run_id: 'run_stream_1',
        harness: 'native',
        payload: { status: 'completed' },
        at: '2026-12-25T00:00:10Z',
      },
    });
    expect(
      queryClient.getQueryData<Session>(queryKeys.session(session.id))
        ?.active_run,
    ).toBeNull();
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['sessions'] });

    // 3. Error frame clears active_run and refreshes ['bots'] & ['sessions']
    invalidateSpy.mockClear();
    queryClient.setQueryData<Session>(queryKeys.session(session.id), session);
    handlers.onFrame({
      kind: 'event',
      data: {
        seq: 3,
        event: 'error',
        session_id: session.id,
        run_id: 'run_stream_1',
        harness: 'native',
        payload: { message: 'stream failed' },
        at: '2026-12-25T00:00:15Z',
      },
    });
    expect(
      queryClient.getQueryData<Session>(queryKeys.session(session.id))
        ?.active_run,
    ).toBeNull();
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['sessions'] });

    svc.stop();
    controller.abort();
  });

  it('does not trigger transcript refetch storm on consecutive tool.finished frames and marks full resync on resync frame', () => {
    const sessionId = 'sess_multi_tool';
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');
    let streamHandlers: SessionStreamHandlers | null = null;
    const stubApi = {
      streamSession: (
        _sid: string,
        handlers: SessionStreamHandlers,
        signal: AbortSignal,
      ) => {
        streamHandlers = handlers;
        return new Promise<void>((resolve) => {
          signal.addEventListener(
            'abort',
            () => {
              resolve();
            },
            { once: true },
          );
        });
      },
    } as unknown as ApiClient;

    const controller = new AbortController();
    const svc = new SessionStreamService({
      api: stubApi,
      queryClient,
      signal: controller.signal,
      onUnauthorized: vi.fn(),
    });
    svc.open(sessionId);
    const handlers = streamHandlers as SessionStreamHandlers | null;
    if (!handlers) throw new Error('expected active session stream handlers');

    // Consecutive tool.finished events must NOT invalidate transcript query N times
    for (let i = 1; i <= 10; i += 1) {
      handlers.onFrame({
        kind: 'event',
        data: {
          seq: i,
          event: 'tool.finished',
          session_id: sessionId,
          run_id: 'run_tools_1',
          harness: 'native',
          payload: {
            call_id: `call_${i}`,
            name: 'read',
            outcome: 'ok',
            output: `file_${i}`,
          },
          at: '2026-12-26T00:00:00Z',
        },
      });
    }
    expect(invalidateSpy).not.toHaveBeenCalledWith({
      queryKey: queryKeys.transcript(sessionId),
    });

    // Terminal run.state invalidates transcript once to align persisted records
    handlers.onFrame({
      kind: 'event',
      data: {
        seq: 11,
        event: 'run.state',
        session_id: sessionId,
        run_id: 'run_tools_1',
        harness: 'native',
        payload: { status: 'completed' },
        at: '2026-12-26T00:00:01Z',
      },
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.transcript(sessionId),
    });

    // Resync frame marks transcript for full baseline replacement rather than incremental after_seq
    invalidateSpy.mockClear();
    expect(getTranscriptResyncEpoch(queryClient, sessionId)).toBe(0);
    handlers.onFrame({
      kind: 'resync',
      data: {
        event: 'resync_required',
        session_id: sessionId,
        reason: 'buffer_overflow',
        latest_seq: 999,
        at: '2026-12-26T00:00:02Z',
      },
    });
    expect(getTranscriptResyncEpoch(queryClient, sessionId)).toBe(1);
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.transcript(sessionId),
    });

    svc.stop();
    controller.abort();
  });
});
