import { afterEach, describe, expect, it, vi } from 'vitest';

import { ConnectionSession } from './connection-session';
import { ImageCache } from './image-cache';
import { queryKeys } from './query-keys';

import { ApiClient } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';
import { ManualSleep, ManualVisibility } from '@/testing/manual-time';
import { TEST_BASE_URL } from '@/testing/RenderWithProviders';

describe('ConnectionSession & ImageCache', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('isolates QueryClient per connection session', async () => {
    const backendA = new FakeBackend();
    const backendB = new FakeBackend();
    const sA = backendA.addSession({ title: 'Server A' });
    const sB = backendB.addSession({ title: 'Server B' });

    const sleepA = new ManualSleep();
    const sleepB = new ManualSleep();
    const sessionA = new ConnectionSession(
      { baseUrl: TEST_BASE_URL, token: backendA.token },
      {
        fetch: backendA.fetch,
        sleep: sleepA.sleep,
        visibility: new ManualVisibility(),
        healthInterval: 0,
      },
    );
    const sessionB = new ConnectionSession(
      { baseUrl: TEST_BASE_URL, token: backendB.token },
      {
        fetch: backendB.fetch,
        sleep: sleepB.sleep,
        visibility: new ManualVisibility(),
        healthInterval: 0,
      },
    );

    try {
      const a = await sessionA.queryClient.query({
        queryKey: queryKeys.session(sA.id),
        queryFn: ({ signal }) => sessionA.api.getSession(sA.id, signal),
      });
      expect(a.title).toBe('Server A');
      expect(
        sessionB.queryClient.getQueryData(queryKeys.session(sA.id)),
      ).toBeUndefined();

      const b = await sessionB.queryClient.query({
        queryKey: queryKeys.session(sB.id),
        queryFn: ({ signal }) => sessionB.api.getSession(sB.id, signal),
      });
      expect(b.title).toBe('Server B');
    } finally {
      sessionA.stop();
      sessionB.stop();
    }
  });

  it('evicts oldest images from ImageCache with revokeObjectURL', async () => {
    let counter = 0;
    vi.spyOn(URL, 'createObjectURL').mockImplementation(
      () => `blob:img-${++counter}`,
    );
    const revoke = vi
      .spyOn(URL, 'revokeObjectURL')
      .mockImplementation(() => {});

    const controller = new AbortController();
    const api = new ApiClient(
      { baseUrl: TEST_BASE_URL, token: 'test-token' },
      () =>
        Promise.resolve(
          new Response(new Uint8Array([1, 2, 3]), {
            status: 200,
            headers: { 'Content-Type': 'image/png' },
          }),
        ),
    );
    const cache = new ImageCache(api, controller.signal, 2);

    const u1 = await cache.load('s1', 1, 0);
    const u2 = await cache.load('s1', 1, 1);
    expect(u1).toBe('blob:img-1');
    expect(u2).toBe('blob:img-2');

    // Touch u1 so u2 becomes LRU
    await cache.load('s1', 1, 0);
    const u3 = await cache.load('s1', 1, 2);
    expect(u3).toBe('blob:img-3');
    expect(revoke).toHaveBeenCalledWith('blob:img-2');

    cache.clear();
    expect(revoke).toHaveBeenCalledWith('blob:img-1');
    expect(revoke).toHaveBeenCalledWith('blob:img-3');
  });

  it('serializes concurrent patchSession calls on the same session without 409 conflicts', async () => {
    const backend = new FakeBackend();
    const s = backend.addSession({ title: 'Concurrent patch' });
    backend.appendOwnerMessage(s.id, 'hello');

    const session = new ConnectionSession(
      { baseUrl: TEST_BASE_URL, token: backend.token },
      {
        fetch: backend.fetch,
        sleep: new ManualSleep().sleep,
        visibility: new ManualVisibility(),
        healthInterval: 0,
      },
    );

    try {
      await session.queryClient.query({
        queryKey: queryKeys.session(s.id),
        queryFn: ({ signal }) => session.api.getSession(s.id, signal),
      });

      const [first, second] = await Promise.all([
        session.patchSession(s.id, { mark_read_seq: 1 }),
        session.patchSession(s.id, { pinned: true }),
      ]);

      expect(first.last_read_seq).toBe(1);
      expect(second.pinned).toBe(true);
      expect(second.revision).toBe(first.revision + 1);
    } finally {
      session.stop();
    }
  });

  it('invalidates bots query via Global SSE when folder mark-read updates unread sessions', async () => {
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('missing seed bot');
    bot.runtime_summary.unread_session_count = 1;
    backend.addSession({
      id: 's-unread-folder',
      title: 'Unread folder chat',
      bot_id: bot.id,
      unread_count: 1,
      latest_seq: 3,
      last_read_seq: 2,
    });
    const folder = backend.seedBotFolder({
      id: 'bfld_sync',
      name: 'Sync Folder',
      bot_ids: [bot.id],
    });

    const session = new ConnectionSession(
      { baseUrl: TEST_BASE_URL, token: backend.token },
      {
        fetch: backend.fetch,
        sleep: new ManualSleep().sleep,
        visibility: new ManualVisibility(),
        healthInterval: 0,
      },
    );

    try {
      const initialBots = await session.queryClient.query({
        queryKey: queryKeys.bots(),
        queryFn: ({ signal }) =>
          session.api.listBots({ include_archived: true }, signal),
      });
      expect(
        initialBots.items.find((b) => b.id === bot.id)?.runtime_summary
          .unread_session_count,
      ).toBe(1);

      const invalidateSpy = vi.spyOn(session.queryClient, 'invalidateQueries');
      session.start();
      await vi.waitFor(() => {
        expect(backend.globalSubscribers).toBeGreaterThanOrEqual(1);
      });

      // Trigger POST /v1/bot-folders/{id}/mark-read externally (not via Sidebar UI)
      await session.api.markBotFolderRead(folder.id);

      await vi.waitFor(() => {
        expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['bots'] });
      });

      const refreshed = await session.queryClient.query({
        queryKey: queryKeys.bots(),
        queryFn: ({ signal }) =>
          session.api.listBots({ include_archived: true }, signal),
      });
      expect(
        refreshed.items.find((b) => b.id === bot.id)?.runtime_summary
          .unread_session_count,
      ).toBe(0);
    } finally {
      session.stop();
    }
  });

  it('immediately invalidates transcript/session/bots when Session SSE receives bot.create_offer notices', async () => {
    const backend = new FakeBackend();
    const s = backend.addSession({ id: 's-offer-sse', title: 'Offer SSE' });
    const session = new ConnectionSession(
      { baseUrl: TEST_BASE_URL, token: backend.token },
      {
        fetch: backend.fetch,
        sleep: new ManualSleep().sleep,
        visibility: new ManualVisibility(),
        healthInterval: 0,
      },
    );

    try {
      const invalidateSpy = vi.spyOn(session.queryClient, 'invalidateQueries');
      const closeStream = session.openStream(s.id);
      await vi.waitFor(() => {
        expect(backend.streamConnections(s.id)).toBe(1);
      });

      backend.emitSessionEvent(s.id, 'system.notice', {
        code: 'bot.create_offer',
        offer_id: 'offer_live_1',
        node_id: 'node_1',
        seq: 1,
      });

      await vi.waitFor(() => {
        expect(invalidateSpy).toHaveBeenCalledWith({
          queryKey: queryKeys.transcript(s.id),
        });
        expect(invalidateSpy).toHaveBeenCalledWith({
          queryKey: queryKeys.session(s.id),
        });
      });

      invalidateSpy.mockClear();
      backend.emitSessionEvent(s.id, 'system.notice', {
        code: 'bot.create_offer.resolved',
        offer_id: 'offer_live_1',
        status: 'created',
        created_bot_id: 'bot_new_1',
      });

      await vi.waitFor(() => {
        expect(invalidateSpy).toHaveBeenCalledWith({
          queryKey: queryKeys.transcript(s.id),
        });
        expect(invalidateSpy).toHaveBeenCalledWith({
          queryKey: queryKeys.bots(),
        });
        expect(invalidateSpy).toHaveBeenCalledWith({
          queryKey: queryKeys.bootstrap(),
        });
      });

      closeStream();
    } finally {
      session.stop();
    }
  });
});
