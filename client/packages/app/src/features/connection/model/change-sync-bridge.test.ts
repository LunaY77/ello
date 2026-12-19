import { QueryClient } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import { ChangeSyncBridge } from './change-sync-bridge';
import { queryKeys } from './query-keys';
import { workItemQueryKeys } from './work-item-queries';

import type {
  ApiClient,
  Bot,
  Connector,
  GlobalDeltaEvent,
  GlobalStreamHandlers,
  Health,
  Session,
  Workflow,
} from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';

function createStubApi(
  onStream: (handlers: GlobalStreamHandlers) => void,
): ApiClient {
  return {
    streamGlobalEvents: (
      _after: number | undefined,
      handlers: GlobalStreamHandlers,
      signal: AbortSignal,
    ) => {
      handlers.onOpen?.();
      onStream(handlers);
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
    listChanges: () =>
      Promise.resolve({ items: [], latest_seq: 0, resync_required: false }),
    health: () =>
      Promise.resolve({
        status: 'ok',
      } as unknown as Health),
  } as unknown as ApiClient;
}

describe('ChangeSyncBridge state_changed delta handling', () => {
  it('patches cached records and invalidates affected queries when receiving op: state_changed', () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '初始标题' });
    const bot = backend.bots[0];
    const workflow = backend.workflows[0];
    const connector = backend.connectors[0];
    if (!bot || !workflow || !connector) {
      throw new Error('expected seed bot, workflow, and connector');
    }

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData<Session>(queryKeys.session(session.id), session);
    queryClient.setQueryData<{ items: Session[] }>(['sessions'], {
      items: [session],
    });
    queryClient.setQueryData<{ items: Bot[] }>(['bots'], { items: [bot] });
    queryClient.setQueryData<{ items: Workflow[] }>(['workflows'], {
      items: [workflow],
    });
    queryClient.setQueryData<{ items: Connector[] }>(['connectors'], {
      items: [connector],
    });

    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');
    let activeHandlers: GlobalStreamHandlers | null = null;
    const controller = new AbortController();
    const bridge = new ChangeSyncBridge({
      api: createStubApi((handlers) => {
        activeHandlers = handlers;
      }),
      queryClient,
      signal: controller.signal,
      visibility: {
        hidden: () => false,
        subscribe: () => () => undefined,
      },
      healthInterval: 0,
      onUnauthorized: vi.fn(),
    });

    const received: GlobalDeltaEvent[] = [];
    bridge.onChanges((deltas) => {
      if (deltas !== 'reset') received.push(...deltas);
    });

    bridge.start();
    const handlers = activeHandlers as GlobalStreamHandlers | null;
    if (!handlers) throw new Error('expected active stream handlers');

    const emit = (delta: GlobalDeltaEvent) => {
      handlers.onFrame({ kind: 'delta', data: delta });
    };

    emit({
      seq: 1,
      event: 'entity.changed',
      entity: 'session',
      entity_id: session.id,
      op: 'state_changed',
      revision: 5,
      payload: {
        project_id: 'proj_1',
        worktree_id: 'wt_1',
        archived_at: '2026-12-19T00:00:00Z',
      },
      scope: { session_id: session.id },
      at: '2026-12-19T00:00:00Z',
    });

    emit({
      seq: 2,
      event: 'entity.changed',
      entity: 'bot',
      entity_id: bot.id,
      op: 'state_changed',
      revision: 9,
      payload: { paused: true },
      scope: { bot_id: bot.id },
      at: '2026-12-19T00:00:01Z',
    });

    emit({
      seq: 3,
      event: 'entity.changed',
      entity: 'workflow',
      entity_id: workflow.id,
      op: 'state_changed',
      revision: 4,
      payload: { last_status: 'completed' },
      scope: { workflow_id: workflow.id },
      at: '2026-12-19T00:00:02Z',
    });

    emit({
      seq: 4,
      event: 'entity.changed',
      entity: 'connector',
      entity_id: connector.id,
      op: 'state_changed',
      revision: 7,
      payload: { connection_state: 'connected' },
      scope: {},
      at: '2026-12-19T00:00:03Z',
    });

    emit({
      seq: 5,
      event: 'entity.changed',
      entity: 'inbox',
      entity_id: 'inb_01',
      op: 'state_changed',
      revision: 2,
      payload: { state: 'resolved' },
      scope: { bot_id: bot.id, session_id: session.id },
      at: '2026-12-19T00:00:04Z',
    });

    emit({
      seq: 6,
      event: 'entity.changed',
      entity: 'work_item',
      entity_id: 'wi_01',
      op: 'state_changed',
      revision: 3,
      payload: { status: 'in_progress' },
      scope: { bot_id: bot.id },
      at: '2026-12-19T00:00:05Z',
    });

    expect(received).toHaveLength(6);

    const patchedSession = queryClient.getQueryData<Session>(
      queryKeys.session(session.id),
    );
    expect(patchedSession?.project_id).toBe('proj_1');
    expect(patchedSession?.worktree_id).toBe('wt_1');
    expect(patchedSession?.archived_at).toBe('2026-12-19T00:00:00Z');
    expect(patchedSession?.revision).toBe(5);

    const patchedBots = queryClient.getQueryData<{ items: Bot[] }>(['bots']);
    expect(patchedBots?.items[0]?.paused).toBe(true);
    expect(patchedBots?.items[0]?.revision).toBe(9);

    const patchedWorkflows = queryClient.getQueryData<{ items: Workflow[] }>([
      'workflows',
    ]);
    expect(patchedWorkflows?.items[0]?.last_status).toBe('completed');

    const patchedConnectors = queryClient.getQueryData<{ items: Connector[] }>([
      'connectors',
    ]);
    expect(patchedConnectors?.items[0]?.connection_state).toBe('connected');

    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['inbox'] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: workItemQueryKeys.all(),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.session(session.id),
    });

    // 独立验证仅收到 inbox state_changed 时也会失效 ['bots']，确保侧栏 pending_inbox_count 实时清零
    invalidateSpy.mockClear();
    emit({
      seq: 7,
      event: 'entity.changed',
      entity: 'inbox',
      entity_id: 'inb_02',
      op: 'state_changed',
      revision: 3,
      payload: { state: 'resolved' },
      scope: { bot_id: bot.id, session_id: session.id },
      at: '2026-12-19T00:00:06Z',
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['inbox'] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });

    bridge.stop();
    controller.abort();
  });

  it('invalidates bot and session prompt-preview queries on bot, memory, and settings deltas', () => {
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected seed bot');
    const session = backend.addSession({
      title: '同步预览',
      bot_id: bot.id,
    });

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData(queryKeys.botPromptPreview(bot.id), {
      total_prompt_tokens: 100,
    });
    queryClient.setQueryData(queryKeys.sessionPromptPreview(session.id), {
      total_prompt_tokens: 100,
    });

    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');
    let activeHandlers: GlobalStreamHandlers | null = null;
    const controller = new AbortController();
    const bridge = new ChangeSyncBridge({
      api: createStubApi((handlers) => {
        activeHandlers = handlers;
      }),
      queryClient,
      signal: controller.signal,
      visibility: {
        hidden: () => false,
        subscribe: () => () => undefined,
      },
      healthInterval: 0,
      onUnauthorized: vi.fn(),
    });

    bridge.start();
    const handlers = activeHandlers as GlobalStreamHandlers | null;
    if (!handlers) throw new Error('expected active stream handlers');

    const emit = (delta: GlobalDeltaEvent) => {
      handlers.onFrame({ kind: 'delta', data: delta });
    };

    // 1. bot delta invalidates botPromptPreview + session prompt-preview
    emit({
      seq: 1,
      event: 'entity.changed',
      entity: 'bot',
      entity_id: bot.id,
      op: 'updated',
      revision: 2,
      payload: {},
      scope: { bot_id: bot.id },
      at: '2026-12-19T00:00:00Z',
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.botPromptPreview(bot.id),
    });
    expect(
      queryClient.getQueryState(queryKeys.sessionPromptPreview(session.id))
        ?.isInvalidated,
    ).toBe(true);

    // 2. memory delta invalidates botMemoryIndex + botPromptPreview + session prompt-preview
    invalidateSpy.mockClear();
    queryClient.setQueryData(queryKeys.sessionPromptPreview(session.id), {
      total_prompt_tokens: 200,
    });
    emit({
      seq: 2,
      event: 'entity.changed',
      entity: 'memory',
      entity_id: bot.id,
      op: 'updated',
      revision: 3,
      payload: {},
      scope: { bot_id: bot.id },
      at: '2026-12-19T00:00:01Z',
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.botMemoryIndex(bot.id),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.botPromptPreview(bot.id),
    });
    expect(
      queryClient.getQueryState(queryKeys.sessionPromptPreview(session.id))
        ?.isInvalidated,
    ).toBe(true);

    // 3. settings delta invalidates globalRules + bot & session prompt-preview
    invalidateSpy.mockClear();
    queryClient.setQueryData(queryKeys.botPromptPreview(bot.id), {
      total_prompt_tokens: 300,
    });
    queryClient.setQueryData(queryKeys.sessionPromptPreview(session.id), {
      total_prompt_tokens: 300,
    });
    emit({
      seq: 3,
      event: 'entity.changed',
      entity: 'settings',
      entity_id: 'app',
      op: 'updated',
      revision: 4,
      payload: {},
      scope: {},
      at: '2026-12-19T00:00:02Z',
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.globalRules(),
    });
    expect(
      queryClient.getQueryState(queryKeys.botPromptPreview(bot.id))
        ?.isInvalidated,
    ).toBe(true);
    expect(
      queryClient.getQueryState(queryKeys.sessionPromptPreview(session.id))
        ?.isInvalidated,
    ).toBe(true);

    bridge.stop();
    controller.abort();
  });
});
