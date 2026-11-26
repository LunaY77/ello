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
    const sA = backendA.createSession({ title: 'Server A' });
    const sB = backendB.createSession({ title: 'Server B' });

    const sleepA = new ManualSleep();
    const sleepB = new ManualSleep();
    const sessionA = new ConnectionSession(
      { baseUrl: TEST_BASE_URL, token: backendA.token },
      {
        fetch: backendA.fetch,
        sleep: sleepA.sleep,
        visibility: new ManualVisibility(),
        wait: 25,
        healthInterval: 0,
      },
    );
    const sessionB = new ConnectionSession(
      { baseUrl: TEST_BASE_URL, token: backendB.token },
      {
        fetch: backendB.fetch,
        sleep: sleepB.sleep,
        visibility: new ManualVisibility(),
        wait: 25,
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
});
