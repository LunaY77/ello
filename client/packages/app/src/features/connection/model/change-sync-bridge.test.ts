import { QueryClient } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ChangeSyncBridge } from './change-sync-bridge';
import { queryKeys } from './query-keys';
import { workItemQueryKeys } from './work-item-queries';
import { resetProcessedWorkbenchCommands } from './workbench-command-dispatcher';

import type {
  ApiClient,
  Automation,
  Bootstrap,
  Bot,
  Connector,
  GlobalDeltaEvent,
  GlobalStreamHandlers,
  Health,
  Session,
} from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectActiveSessionLayout,
  selectSpaceTabsByKind,
} from '@/store/workbench';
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
  beforeEach(() => {
    resetWorkbenchState();
    resetOverlaysState();
    resetProcessedWorkbenchCommands();
  });
  it('patches cached records and invalidates affected queries when receiving op: state_changed', () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '初始标题' });
    const bot = backend.bots[0];
    const automation = backend.automations[0];
    const connector = backend.connectors[0];
    if (!bot || !automation || !connector) {
      throw new Error('expected seed bot, automation, and connector');
    }

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData<Session>(queryKeys.session(session.id), session);
    queryClient.setQueryData<{ items: Session[] }>(['sessions'], {
      items: [session],
    });
    queryClient.setQueryData<{ items: Bot[] }>(['bots'], { items: [bot] });
    queryClient.setQueryData<{ items: Automation[] }>(['automations'], {
      items: [automation],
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
      entity: 'automation',
      entity_id: automation.id,
      op: 'state_changed',
      revision: 4,
      payload: { last_status: 'completed' },
      scope: { automation_id: automation.id },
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

    const patchedAutomations = queryClient.getQueryData<{
      items: Automation[];
    }>(['automations']);
    expect(patchedAutomations?.items[0]?.last_status).toBe('completed');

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

  it('forwards bootstrap.latest_change_seq to streamGlobalEvents, executes global workbench.command + cleanup_lease, and invalidates bots/bootstrap on run and markRead deltas', async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData<Partial<Bootstrap>>(queryKeys.bootstrap(), {
      latest_change_seq: 42,
    });

    const streamAfterArgs: Array<number | undefined> = [];
    const ackSpy = vi.fn(() => Promise.resolve());
    let activeHandlers: GlobalStreamHandlers | null = null;
    const stubApi = {
      streamGlobalEvents: (
        after: number | undefined,
        handlers: GlobalStreamHandlers,
        signal: AbortSignal,
      ) => {
        streamAfterArgs.push(after);
        handlers.onOpen?.();
        activeHandlers = handlers;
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
        Promise.resolve({ items: [], latest_seq: 42, resync_required: false }),
      ackWorkbenchCommand: ackSpy,
      health: () => Promise.resolve({ status: 'ok' } as unknown as Health),
    } as unknown as ApiClient;

    getWorkbenchActions().activateBotSpace('bot_lead', 'Lead');
    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');
    const controller = new AbortController();
    const bridge = new ChangeSyncBridge({
      api: stubApi,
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
    expect(streamAfterArgs[0]).toBe(42);
    const handlers = activeHandlers as GlobalStreamHandlers | null;
    if (!handlers) throw new Error('expected active stream handlers');

    // 1. Global SSE workbench.command stages tab in background & calls ackWorkbenchCommand
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 43,
        event: 'workbench.command',
        entity: 'workbench',
        entity_id: 'wcmd_global_1',
        op: 'created',
        revision: 1,
        payload: {
          command_id: 'wcmd_global_1',
          action: 'open_tab',
          bot_id: 'bot_worker',
          bot_name: 'worker',
          session_id: 'sess_worker_1',
          tab_kind: 'terminal',
          terminal_id: 'term_01JWORK',
          lease_id: 'lease_work_1',
        },
        scope: { bot_id: 'bot_worker', session_id: 'sess_worker_1' },
        at: '2026-12-20T00:00:00Z',
      },
    });

    expect(
      selectSpaceTabsByKind(
        getWorkbenchState().spacesByKey[botSpaceKey('bot_worker')],
        'terminal',
      )[0]?.terminalId,
    ).toBe('term_01JWORK');
    expect(getWorkbenchState().stageReadyNotice?.botId).toBe('bot_worker');
    expect(ackSpy).toHaveBeenCalledWith({
      command_id: 'wcmd_global_1',
      status: 'layout_applied',
    });

    // 2. Run delta invalidates ['bots'] & bootstrap so active_run_count / unread_count refresh
    invalidateSpy.mockClear();
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 44,
        event: 'entity.changed',
        entity: 'run',
        entity_id: 'run_1',
        op: 'state_changed',
        revision: 2,
        payload: { status: 'completed' },
        scope: { bot_id: 'bot_worker', session_id: 'sess_worker_1' },
        at: '2026-12-20T00:00:01Z',
      },
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.bootstrap(),
    });

    // 3. Session mark_read_seq / last_read_seq delta patches unread_count in-place and invalidates ['bots'] & botDetail so unread badge clears
    invalidateSpy.mockClear();
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 45,
        event: 'entity.changed',
        entity: 'session',
        entity_id: 'sess_worker_1',
        op: 'updated',
        revision: 3,
        payload: { last_read_seq: 10, unread_count: 0 },
        scope: { bot_id: 'bot_worker', session_id: 'sess_worker_1' },
        at: '2026-12-20T00:00:02Z',
      },
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.botDetail('bot_worker'),
    });

    // 4. Global lease revoke closes matching lease tabs automatically
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 46,
        event: 'entity.changed',
        entity: 'lease',
        entity_id: 'lease_work_1',
        op: 'deleted',
        revision: 1,
        payload: { lease_id: 'lease_work_1' },
        scope: { bot_id: 'bot_worker' },
        at: '2026-12-20T00:00:03Z',
      },
    });
    await Promise.resolve();
    const workerSpace =
      getWorkbenchState().spacesByKey[botSpaceKey('bot_worker')];
    expect(selectSpaceTabsByKind(workerSpace, 'terminal')).toHaveLength(0);
    expect(selectActiveSessionLayout(workerSpace)?.type).toBe('group');

    // 5. Global browser entity created/updated/deleted keeps same-screen BrowserTab synced
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 47,
        event: 'entity.changed',
        entity: 'browser',
        entity_id: 'btab_sync_343',
        op: 'created',
        revision: 1,
        payload: {
          browser_tab_id: 'btab_sync_343',
          url: 'https://example.com/start',
          title: 'Start Page',
        },
        scope: { bot_id: 'bot_lead' },
        at: '2026-12-20T00:00:04Z',
      },
    });
    const openedBrowserTab = selectSpaceTabsByKind(
      getWorkbenchState().spacesByKey[botSpaceKey('bot_lead')],
      'browser',
    ).find((t) => t.browserTabId === 'btab_sync_343');
    expect(openedBrowserTab).toMatchObject({
      kind: 'browser',
      browserTabId: 'btab_sync_343',
      url: 'https://example.com/start',
      title: 'Start Page',
    });

    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 48,
        event: 'entity.changed',
        entity: 'browser',
        entity_id: 'btab_sync_343',
        op: 'updated',
        revision: 2,
        payload: {
          browser_tab_id: 'btab_sync_343',
          url: 'https://example.com/after',
          title: 'After Nav',
        },
        scope: { bot_id: 'bot_lead' },
        at: '2026-12-20T00:00:05Z',
      },
    });
    const updatedBrowserTab = selectSpaceTabsByKind(
      getWorkbenchState().spacesByKey[botSpaceKey('bot_lead')],
      'browser',
    ).find((t) => t.browserTabId === 'btab_sync_343');
    expect(updatedBrowserTab).toMatchObject({
      url: 'https://example.com/after',
      title: 'After Nav',
    });

    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 49,
        event: 'entity.changed',
        entity: 'browser',
        entity_id: 'btab_sync_343',
        op: 'deleted',
        revision: 3,
        payload: {},
        scope: { bot_id: 'bot_lead' },
        at: '2026-12-20T00:00:06Z',
      },
    });
    expect(
      selectSpaceTabsByKind(
        getWorkbenchState().spacesByKey[botSpaceKey('bot_lead')],
        'browser',
      ).some((t) => t.browserTabId === 'btab_sync_343'),
    ).toBeFalsy();

    bridge.stop();
    controller.abort();
  });

  it('applies run.activity Global SSE deltas in-place to sessionDelegations and session active_run without opening extra streams', () => {
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected seed bot');
    const parentSession = backend.addSession({
      id: 'sess_parent_act',
      title: 'Parent',
      bot_id: bot.id,
    });
    const childSession = backend.addSession({
      id: 'sess_child_act',
      title: 'Child worker',
      bot_id: bot.id,
      parent_session_id: parentSession.id,
    });

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData(queryKeys.session(childSession.id), childSession);
    queryClient.setQueryData(queryKeys.sessionDelegations(parentSession.id), {
      items: [
        {
          id: 'del_1',
          session_id: childSession.id,
          bot_id: bot.id,
          bot_name: bot.name,
          title: 'Child worker',
          status: 'running',
          current_activity: 'Reading config',
          elapsed_seconds: 3,
          sub_worker_count: 0,
          pending_decision: null,
        },
      ],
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

    // 1. Live activity update patches delegation row in-place with zero unnecessary refetch
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 90,
        event: 'run.activity',
        entity: 'run',
        entity_id: 'run_child_1',
        op: 'activity',
        revision: 0,
        payload: {
          run_id: 'run_child_1',
          session_id: childSession.id,
          parent_session_id: parentSession.id,
          status: 'running',
          current_activity: 'Running go test ./...',
        },
        scope: { bot_id: bot.id, session_id: childSession.id },
        at: '2026-12-23T08:00:00Z',
      },
    });

    const updatedDelegations = queryClient.getQueryData<{
      items: Array<{
        session_id: string;
        status: string;
        current_activity?: string;
      }>;
    }>(queryKeys.sessionDelegations(parentSession.id));
    expect(updatedDelegations?.items[0]).toMatchObject({
      session_id: childSession.id,
      status: 'running',
      current_activity: 'Running go test ./...',
    });

    // 2. Waiting-for-user status switches delegation to needs_you and triggers delegation refetch for pending_decision details
    invalidateSpy.mockClear();
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 91,
        event: 'run.activity',
        entity: 'run',
        entity_id: 'run_child_1',
        op: 'activity',
        revision: 0,
        payload: {
          run_id: 'run_child_1',
          session_id: childSession.id,
          parent_session_id: parentSession.id,
          status: 'waiting_for_user',
          current_activity: 'Awaiting decision',
        },
        scope: { bot_id: bot.id, session_id: childSession.id },
        at: '2026-12-23T08:00:05Z',
      },
    });

    const needsYouDelegations = queryClient.getQueryData<{
      items: Array<{ session_id: string; status: string }>;
    }>(queryKeys.sessionDelegations(parentSession.id));
    expect(needsYouDelegations?.items[0]?.status).toBe('needs_you');
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.sessionDelegations(parentSession.id),
    });

    // 3. New run_2 MUST replace stale active_run.id='run_1' so run_2 terminal clears active_run cleanly
    queryClient.setQueryData(queryKeys.session(childSession.id), {
      ...childSession,
      active_run: {
        id: 'run_child_1',
        status: 'running',
        started_at: '2026-12-23T07:59:00Z',
        current_activity: 'Stale run 1',
      },
    });
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 92,
        event: 'run.activity',
        entity: 'run',
        entity_id: 'run_child_2',
        op: 'activity',
        revision: 0,
        payload: {
          run_id: 'run_child_2',
          session_id: childSession.id,
          status: 'running',
          current_activity: 'Second run in progress',
        },
        scope: { bot_id: bot.id, session_id: childSession.id },
        at: '2026-12-23T08:01:00Z',
      },
    });

    const afterRun2Start = queryClient.getQueryData<{
      active_run?: { id: string; current_activity?: string } | null;
    }>(queryKeys.session(childSession.id));
    expect(afterRun2Start?.active_run?.id).toBe('run_child_2');
    expect(afterRun2Start?.active_run?.current_activity).toBe(
      'Second run in progress',
    );

    // 4. Missing parent_session_id on terminal/needs_you still invalidates active session delegations & clears active_run
    invalidateSpy.mockClear();
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 93,
        event: 'run.activity',
        entity: 'run',
        entity_id: 'run_child_2',
        op: 'activity',
        revision: 0,
        payload: {
          run_id: 'run_child_2',
          session_id: childSession.id,
          status: 'completed',
        },
        scope: { bot_id: bot.id, session_id: childSession.id },
        at: '2026-12-23T08:01:10Z',
      },
    });

    const afterRun2Done = queryClient.getQueryData<{
      active_run?: unknown;
    }>(queryKeys.session(childSession.id));
    expect(afterRun2Done?.active_run).toBeNull();
    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        refetchType: 'active',
        predicate: expect.any(Function) as unknown,
      }),
    );

    bridge.stop();
    controller.abort();
  });

  it('handles bot.deleted delta without triggering active per-bot 404 refetches while filtering paged lists and refreshing global queries', () => {
    const backend = new FakeBackend();
    const targetBot = backend.bots[0];
    const survivorBot = backend.bots[1];
    if (!targetBot || !survivorBot) {
      throw new Error('expected at least 2 seeded bots');
    }

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    // Seed global list and per-bot queries (active botDetail observer + inactive sub-queries)
    queryClient.setQueryData(queryKeys.bots({ include_paused: true }), {
      items: [targetBot, survivorBot],
      has_more: false,
      next_cursor: null,
    });
    queryClient.setQueryData(queryKeys.botDetail(targetBot.id), targetBot);
    queryClient.setQueryData(queryKeys.botSoul(targetBot.id), {
      content: '# Soul',
      etag: 'etag-1',
    });
    queryClient.setQueryData(queryKeys.botMemoryIndex(targetBot.id), {
      content: '# Memory',
      etag: 'etag-2',
    });

    // Simulate an active observer on botDetail during the short window before route unmount
    const activeBotDetailFetch = vi.fn(() => Promise.resolve(targetBot));
    const unsubscribeObserver = queryClient
      .getQueryCache()
      .subscribe(() => undefined);
    const activeQuery = queryClient.getQueryCache().build(queryClient, {
      queryKey: queryKeys.botDetail(targetBot.id),
      queryFn: activeBotDetailFetch,
    });
    const fakeObserver = {
      onQueryUpdate: () => undefined,
      options: { enabled: true },
    } as never;
    activeQuery.addObserver(fakeObserver);

    const cancelSpy = vi.spyOn(queryClient, 'cancelQueries');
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
    if (!handlers) throw new Error('expected global stream handlers');

    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 101,
        event: 'entity.changed',
        entity: 'bot',
        entity_id: targetBot.id,
        op: 'deleted',
        revision: 2,
        payload: {},
        scope: { bot_id: targetBot.id },
        at: '2026-12-23T10:00:00Z',
      },
    });

    // 1. Per-bot queries are cancelled and NEVER invalidated (zero active 404 refetches)
    expect(cancelSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.botDetail(targetBot.id),
    });
    expect(activeBotDetailFetch).not.toHaveBeenCalled();
    const invalidatedPrefixes = invalidateSpy.mock.calls.map(
      (call) => call[0]?.queryKey,
    );
    expect(invalidatedPrefixes).not.toContainEqual(
      queryKeys.botDetail(targetBot.id),
    );
    expect(invalidatedPrefixes).not.toContainEqual(
      queryKeys.botSoul(targetBot.id),
    );
    expect(invalidatedPrefixes).not.toContainEqual(
      queryKeys.botMemoryIndex(targetBot.id),
    );
    expect(invalidatedPrefixes).not.toContainEqual(
      queryKeys.botPromptPreview(targetBot.id),
    );

    // 2. Inactive per-bot sub-queries are removed while global lists drop the deleted bot & refresh
    expect(
      queryClient.getQueryData(queryKeys.botSoul(targetBot.id)),
    ).toBeUndefined();
    expect(
      queryClient.getQueryData(queryKeys.botMemoryIndex(targetBot.id)),
    ).toBeUndefined();
    const filteredList = queryClient.getQueryData<{ items: { id: string }[] }>(
      queryKeys.bots({ include_paused: true }),
    );
    expect(filteredList?.items.map((b) => b.id)).toEqual([survivorBot.id]);
    expect(invalidatedPrefixes).toContainEqual(['bots']);
    expect(invalidatedPrefixes).toContainEqual(queryKeys.botFolders());
    expect(invalidatedPrefixes).toContainEqual(['sessions']);
    expect(invalidatedPrefixes).toContainEqual(queryKeys.bootstrap());

    activeQuery.removeObserver(fakeObserver);
    unsubscribeObserver();
    bridge.stop();
    controller.abort();
  });

  it('refreshes bots and sessions sidebar caches on terminal run.activity, run.state, and swarm cancellation deltas', () => {
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected seed bot');
    const session: Session = {
      ...backend.addSession({
        id: 'sess_cancel_sync',
        title: 'Cancel Sync',
        bot_id: bot.id,
      }),
      active_run: {
        id: 'run_cancel_1',
        status: 'running',
        started_at: '2026-12-25T00:00:00Z',
        current_activity: 'Working',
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
    if (!handlers) throw new Error('expected global stream handlers');

    // 1. Terminal run.activity (cancelled) clears active_run in session + paged ['sessions'] and invalidates ['bots'] & ['sessions'].
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 201,
        event: 'run.activity',
        entity: 'run',
        entity_id: 'run_cancel_1',
        op: 'activity',
        revision: 0,
        payload: {
          run_id: 'run_cancel_1',
          session_id: session.id,
          bot_id: bot.id,
          status: 'cancelled',
        },
        scope: { bot_id: bot.id, session_id: session.id },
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

    // 2. swarm_task / swarm_dispatch cancellation also clears active_run and invalidates ['bots'] & ['sessions'].
    invalidateSpy.mockClear();
    queryClient.setQueryData<Session>(queryKeys.session(session.id), session);
    queryClient.setQueryData<{ items: Session[] }>(['sessions'], {
      items: [session],
    });
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 202,
        event: 'entity.changed',
        entity: 'swarm_task',
        entity_id: 'task_cancel_1',
        op: 'state_changed',
        revision: 3,
        payload: {
          status: 'cancelled',
          assigned_session_id: session.id,
          assigned_bot_id: bot.id,
        },
        scope: { swarm_id: 'swarm_1', bot_id: bot.id, session_id: session.id },
        at: '2026-12-25T00:00:10Z',
      },
    });

    expect(
      queryClient.getQueryData<Session>(queryKeys.session(session.id))
        ?.active_run,
    ).toBeNull();
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['sessions'] });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.session(session.id),
    });

    // 3. swarm_dispatch cancelled payload invalidates ['bots'] & ['sessions'] as well.
    invalidateSpy.mockClear();
    handlers.onFrame({
      kind: 'delta',
      data: {
        seq: 203,
        event: 'entity.changed',
        entity: 'swarm_dispatch',
        entity_id: 'disp_cancel_1',
        op: 'state_changed',
        revision: 2,
        payload: { status: 'cancelled' },
        scope: { bot_id: bot.id, session_id: session.id },
        at: '2026-12-25T00:00:12Z',
      },
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['sessions'] });

    bridge.stop();
    controller.abort();
  });

  it('enforces monotonic revision guard, syncs all entity caches (event_wait, terminal, project memory, github_snapshot, browser handoff), and dispatches ui.navigate with ack', () => {
    const backend = new FakeBackend();
    const session = {
      ...backend.addSession({ id: 'sess_rev_1', title: 'Latest Title' }),
      revision: 10,
    };
    const bot = backend.bots[0];
    const automation = backend.automations[0];
    const connector = backend.connectors[0];
    if (!bot || !automation || !connector) {
      throw new Error('expected seed entities');
    }

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData<Session>(queryKeys.session(session.id), session);
    queryClient.setQueryData<{ items: Bot[] }>(['bots'], {
      items: [{ ...bot, name: 'Current Bot', revision: 8 }],
    });
    queryClient.setQueryData<{ items: Automation[] }>(['automations'], {
      items: [{ ...automation, name: 'Current Auto', revision: 6 }],
    });
    queryClient.setQueryData<{ items: Connector[] }>(['connectors'], {
      items: [{ ...connector, name: 'Current Conn', revision: 5 }],
    });

    const ackSpy = vi.fn(() => Promise.resolve({ ok: true }));
    let activeHandlers: GlobalStreamHandlers | null = null;
    const stubApi = {
      streamGlobalEvents: (
        _after: number | undefined,
        handlers: GlobalStreamHandlers,
        signal: AbortSignal,
      ) => {
        handlers.onOpen?.();
        activeHandlers = handlers;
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
      ackWorkbenchCommand: ackSpy,
      health: () => Promise.resolve({ status: 'ok' } as unknown as Health),
    } as unknown as ApiClient;

    const invalidateSpy = vi.spyOn(queryClient, 'invalidateQueries');
    const controller = new AbortController();
    const bridge = new ChangeSyncBridge({
      api: stubApi,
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

    const nowISO = new Date().toISOString();
    const emit = (delta: GlobalDeltaEvent) => {
      handlers.onFrame({ kind: 'delta', data: delta });
    };

    // 1. Stale lower revisions MUST NOT overwrite newer cached records
    emit({
      seq: 301,
      event: 'entity.changed',
      entity: 'session',
      entity_id: session.id,
      op: 'updated',
      revision: 4,
      payload: { title: 'Stale Title' },
      scope: { session_id: session.id },
      at: nowISO,
    });
    emit({
      seq: 302,
      event: 'entity.changed',
      entity: 'bot',
      entity_id: bot.id,
      op: 'updated',
      revision: 3,
      payload: { name: 'Stale Bot' },
      scope: { bot_id: bot.id },
      at: nowISO,
    });
    emit({
      seq: 303,
      event: 'entity.changed',
      entity: 'automation',
      entity_id: automation.id,
      op: 'updated',
      revision: 2,
      payload: { name: 'Stale Auto' },
      scope: { automation_id: automation.id },
      at: nowISO,
    });
    emit({
      seq: 304,
      event: 'entity.changed',
      entity: 'connector',
      entity_id: connector.id,
      op: 'updated',
      revision: 1,
      payload: { name: 'Stale Conn' },
      scope: {},
      at: nowISO,
    });
    expect(
      queryClient.getQueryData<Session>(queryKeys.session(session.id))?.title,
    ).toBe('Latest Title');
    expect(
      queryClient.getQueryData<{ items: Bot[] }>(['bots'])?.items[0]?.name,
    ).toBe('Current Bot');
    expect(
      queryClient.getQueryData<{ items: Automation[] }>(['automations'])
        ?.items[0]?.name,
    ).toBe('Current Auto');
    expect(
      queryClient.getQueryData<{ items: Connector[] }>(['connectors'])?.items[0]
        ?.name,
    ).toBe('Current Conn');

    // 2. Full entity sync: event_wait, terminal, project memory, github_snapshot, browser handoff, soul_edit inbox
    invalidateSpy.mockClear();
    emit({
      seq: 305,
      event: 'entity.changed',
      entity: 'event_wait',
      entity_id: 'ew_1',
      op: 'created',
      revision: 1,
      payload: {},
      scope: { bot_id: bot.id },
      at: nowISO,
    });
    emit({
      seq: 306,
      event: 'entity.changed',
      entity: 'terminal',
      entity_id: 'term_1',
      op: 'created',
      revision: 1,
      payload: {},
      scope: { worktree_id: 'wt_9' },
      at: nowISO,
    });
    emit({
      seq: 307,
      event: 'entity.changed',
      entity: 'memory',
      entity_id: 'proj_9/architecture',
      op: 'updated',
      revision: 1,
      payload: {},
      scope: { project_id: 'proj_9' },
      at: nowISO,
    });
    emit({
      seq: 308,
      event: 'entity.changed',
      entity: 'github_snapshot',
      entity_id: 'gh_snap_1',
      op: 'updated',
      revision: 1,
      payload: {},
      scope: { worktree_id: 'wt_9' },
      at: nowISO,
    });
    emit({
      seq: 309,
      event: 'entity.changed',
      entity: 'browser',
      entity_id: 'btab_handoff_1',
      op: 'updated',
      revision: 1,
      payload: { browser_tab_id: 'btab_handoff_1', url: 'https://example.com' },
      scope: { bot_id: bot.id, session_id: session.id },
      at: nowISO,
    });
    emit({
      seq: 310,
      event: 'entity.changed',
      entity: 'inbox',
      entity_id: 'inb_soul_1',
      op: 'state_changed',
      revision: 2,
      payload: { kind: 'soul_edit', state: 'resolved' },
      scope: { bot_id: bot.id },
      at: nowISO,
    });

    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['automations'] });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.worktreeTerminals('wt_9'),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ['project', 'proj_9', 'memory'],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.worktreePrs('wt_9'),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ['browser-handoff-by-tab', 'btab_handoff_1'],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ['session', session.id, 'browser-handoffs'],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: queryKeys.botSoul(bot.id),
    });

    // 3. Global SSE ui.navigate dispatches gently and acknowledges with status='navigated'
    emit({
      seq: 311,
      event: 'ui.navigate',
      entity: 'workbench',
      entity_id: 'nav_bridge_1',
      op: 'navigate',
      revision: null,
      payload: {
        request_id: 'nav_bridge_1',
        target_type: 'work_item',
        target_id: 'wi_open_7',
        bot_id: bot.id,
        focus: true,
        at: nowISO,
      },
      scope: { bot_id: bot.id },
      at: nowISO,
    });
    expect(getOverlaysState().deck?.itemId).toBe('wi_open_7');
    expect(ackSpy).toHaveBeenCalledWith({
      command_id: 'nav_bridge_1',
      status: 'navigated',
    });

    bridge.stop();
    controller.abort();
  });
});
