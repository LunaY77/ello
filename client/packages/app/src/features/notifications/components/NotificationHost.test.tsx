import { act, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { NotificationSinkContext } from '../model/context';
import { openNotifyTarget } from '../model/open-target';

import { NotificationHost } from './NotificationHost';

import { AppShell } from '@/components/layouts';
import { queryKeys } from '@/features/connection';
import type { ElloDesktopBridge } from '@/lib/desktop';
import type {
  NotificationPermission,
  NotificationSink,
  SystemNotification,
} from '@/lib/notify';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions, getWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

class FakeSink implements NotificationSink {
  shown: SystemNotification[] = [];
  clicks: (() => void)[] = [];
  permission = () => Promise.resolve<NotificationPermission>('granted');
  request = () => Promise.resolve<NotificationPermission>('granted');
  show(notification: SystemNotification, onClick: () => void) {
    this.shown.push(notification);
    this.clicks.push(onClick);
    return Promise.resolve();
  }
}

function setup(foreground = false) {
  const backend = new FakeBackend();
  const session = backend.addSession({ title: '整理发票' });
  const sink = new FakeSink();
  const view = renderWithProviders(
    <NotificationSinkContext.Provider value={sink}>
      <NotificationHost isForeground={() => foreground} />
      <p>ready</p>
    </NotificationSinkContext.Provider>,
    { shell: createTestShell(backend) },
  );
  return { backend, session, sink, unmount: view.unmount };
}

async function started(backend: FakeBackend) {
  await screen.findByText('ready');
  await waitFor(() => {
    expect(backend.globalSubscribers).toBeGreaterThanOrEqual(1);
  });
  await act(async () => {
    await Promise.resolve();
  });
}

describe('NotificationHost with Global Delta SSE', () => {
  beforeEach(() => {
    location.hash = '';
  });

  it('notifies when a run completes and navigates to that session on click', async () => {
    const { backend, session, sink } = setup();
    await started(backend);
    backend.startRun(session.id, 'run-done-1');
    backend.endRun(session.id, 'completed');
    await waitFor(() => {
      expect(sink.shown).toHaveLength(1);
    });
    expect(sink.shown[0]).toMatchObject({
      title: 'Dev Lead · 整理发票',
      body: '已完成「整理发票」',
    });
    sink.clicks[0]?.();
    expect(location.hash).toBe(`#/s/${session.id}`);
  });

  it('opens global Deck for work item and jumps directly to session when clicking a work-item notification', async () => {
    const { backend } = setup();
    await started(backend);
    getOverlaysActions().closeDeck();
    getWorkbenchActions().setPendingItemDetailId(null);
    const focusWindow = vi.fn(() =>
      Promise.resolve({ ok: true as const, focused: true }),
    );
    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      focusWindow,
    } as unknown as ElloDesktopBridge;

    try {
      act(() => {
        openNotifyTarget({
          kind: 'approvals',
          botId: backend.bots[0]?.id ?? 'bot_1',
          sessionId: 's-target-work',
          workItemId: 'wi-529',
        });
      });

      expect(focusWindow).toHaveBeenCalledTimes(1);
      expect(getOverlaysState().deck?.itemId).toBe('wi-529');
      expect(getWorkbenchState().pendingItemDetailId).toBeNull();
      expect(location.hash).toBe('#/s/s-target-work');
    } finally {
      getOverlaysActions().closeDeck();
      delete window.elloDesktop;
    }
  });

  it('closes an open overlay before jumping, so the session is not covered', async () => {
    const { backend, session, sink } = setup();
    await started(backend);
    getOverlaysActions().openDialog('shortcuts');
    expect(getOverlaysState().dialog).toBe('shortcuts');
    backend.startRun(session.id, 'run-done-2');
    backend.endRun(session.id, 'completed');
    await waitFor(() => {
      expect(sink.shown).toHaveLength(1);
    });
    sink.clicks[0]?.();
    expect(getOverlaysState().dialog).toBeNull();
    expect(location.hash).toBe(`#/s/${session.id}`);
  });

  describe('on a narrow screen with the session drawer open', () => {
    function narrow() {
      vi.stubGlobal('matchMedia', (query: string) => ({
        matches: true,
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      }));
      const backend = new FakeBackend();
      const session = backend.addSession({ title: '整理发票' });
      const sink = new FakeSink();
      renderWithProviders(
        <NotificationSinkContext.Provider value={sink}>
          <AppShell sidebar={() => <p>侧栏内容</p>}>
            <NotificationHost isForeground={() => false} />
            <p>ready</p>
          </AppShell>
        </NotificationSinkContext.Provider>,
        { shell: createTestShell(backend) },
      );
      return { backend, session, sink };
    }

    it('a run completion notification closes the drawer and stops on the session', async () => {
      const { backend, session, sink } = narrow();
      await started(backend);
      act(() => {
        getOverlaysActions().setDrawer(true);
      });
      expect(await screen.findByText('侧栏内容')).toBeInTheDocument();
      backend.startRun(session.id, 'run-drawer-1');
      backend.endRun(session.id, 'completed');
      await waitFor(() => {
        expect(sink.shown).toHaveLength(1);
      });
      act(() => {
        sink.clicks[0]?.();
      });
      await waitFor(() => {
        expect(screen.queryByText('侧栏内容')).toBeNull();
      });
      expect(getOverlaysState().drawer).toBe(false);
      expect(location.hash).toBe(`#/s/${session.id}`);
    });

    it.each([
      [{ kind: 'messages' }, '#/mission-control'],
      [{ kind: 'approvals' }, '#/mission-control'],
    ] as const)(
      'a %j notification closes the drawer and jumps to mission-control instead of blank root',
      async (target, hash) => {
        getPrefsActions().setLastActiveRoute(null);
        const { backend } = narrow();
        await started(backend);
        act(() => {
          getOverlaysActions().setDrawer(true);
        });
        expect(await screen.findByText('侧栏内容')).toBeInTheDocument();
        act(() => {
          openNotifyTarget(target);
        });
        await waitFor(() => {
          expect(screen.queryByText('侧栏内容')).toBeNull();
        });
        expect(getOverlaysState().drawer).toBe(false);
        expect(location.hash).toBe(hash);
      },
    );
  });

  it('does not notify in the foreground or when prefs disable answer notifications', async () => {
    const front = setup(true);
    await started(front.backend);
    vi.useFakeTimers();
    try {
      front.backend.startRun(front.session.id, 'run-fg');
      front.backend.endRun(front.session.id, 'completed');
      await vi.advanceTimersByTimeAsync(20);
      expect(front.sink.shown).toEqual([]);
    } finally {
      vi.useRealTimers();
    }
    front.unmount();

    const bg = setup(false);
    await started(bg.backend);
    vi.useFakeTimers();
    try {
      getPrefsActions().setNotification('answer', false);
      bg.backend.startRun(bg.session.id, 'run-muted');
      bg.backend.endRun(bg.session.id, 'completed');
      await vi.advanceTimersByTimeAsync(20);
      expect(bg.sink.shown).toEqual([]);
    } finally {
      vi.useRealTimers();
    }
  });

  it('requests tail records with after_seq on long sessions (Go ascending pagination) and respects fresh server-side session.muted', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '长会话分页验证' });
    const shell = createTestShell(backend);
    const innerFetch = shell.shellOptions.fetch;
    if (!innerFetch) throw new Error('missing fetch');

    // Simulate real Go ello-server ReadNodesPage ascending pagination:
    // - without after_seq, returns oldest seq 1..limit;
    // - with after_seq, returns seq > after_seq in ascending order (and supports has_more chasing).
    const allRecords = Array.from({ length: 85 }, (_, idx) => {
      const seq = idx + 1;
      return {
        seq,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              {
                type: 'output_text',
                text:
                  seq === 85
                    ? '第 85 条最新尾部真实回复'
                    : `历史旧回复 #${seq}`,
              },
            ],
          },
          meta: { run_id: 'run-long', at: '2026-12-20T01:00:00.000Z' },
        },
      };
    });

    const recordQueries: { after_seq: string | null; limit: string | null }[] =
      [];
    let serverMuted = false;

    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.href
            : input.url,
      );
      if (url.pathname === `/v1/sessions/${session.id}`) {
        const res = await innerFetch(input, init);
        const body = (await res.json()) as Record<string, unknown>;
        // Intentionally report latest_seq = 55 to verify both after_seq = 25 AND has_more_after chasing to 85
        return new Response(
          JSON.stringify({
            ...body,
            latest_seq: 55,
            muted: serverMuted,
          }),
          {
            status: 200,
            headers: { 'content-type': 'application/json; charset=utf-8' },
          },
        );
      }
      if (url.pathname === `/v1/sessions/${session.id}/records`) {
        const afterRaw = url.searchParams.get('after_seq');
        const limitRaw = url.searchParams.get('limit');
        recordQueries.push({ after_seq: afterRaw, limit: limitRaw });
        const limit = Number.parseInt(limitRaw ?? '50', 10) || 50;
        const afterSeq = afterRaw !== null ? Number.parseInt(afterRaw, 10) : -1;
        // Go ReadNodesPage strictly returns ASC starting from seq > afterSeq
        const filtered =
          afterRaw !== null
            ? allRecords.filter((r) => r.seq > afterSeq)
            : allRecords;
        const slice = filtered.slice(0, limit);
        const hasMore = filtered.length > limit;
        return new Response(
          JSON.stringify({
            session_id: session.id,
            items: slice,
            has_more: hasMore,
            next_cursor: hasMore ? String(slice.at(-1)?.seq ?? 0) : null,
            head_seq: 85,
          }),
          {
            status: 200,
            headers: { 'content-type': 'application/json; charset=utf-8' },
          },
        );
      }
      return innerFetch(input, init);
    };

    const sink = new FakeSink();
    renderWithProviders(
      <NotificationSinkContext.Provider value={sink}>
        <NotificationHost isForeground={() => false} />
        <p>ready</p>
      </NotificationSinkContext.Provider>,
      { shell },
    );

    await started(backend);
    getPrefsActions().setNotification('answer', true);

    backend.startRun(session.id, 'run-long-1');
    backend.endRun(session.id, 'completed');

    await waitFor(() => {
      expect(sink.shown).toHaveLength(1);
    });
    // First page must jump to after_seq = 55 - 30 = 25, then chase has_more_after -> after_seq = 75 to reach seq 85
    expect(recordQueries[0]).toEqual({ after_seq: '25', limit: '50' });
    expect(recordQueries[1]).toEqual({ after_seq: '75', limit: '50' });
    expect(sink.shown[0]?.body).toBe('第 85 条最新尾部真实回复');

    // Now mark session muted on server while cached session is stale (muted: false):
    // fresh getSession must suppress notification and avoid extra /records fetches
    const queriesBeforeMuted = recordQueries.length;
    serverMuted = true;
    // Ensure cache holds stale unmuted snapshot before event arrives
    expect(queryKeys.session(session.id)).toBeDefined();
    backend.startRun(session.id, 'run-long-muted');
    backend.endRun(session.id, 'completed');

    await waitFor(() => {
      expect(
        backend.requests.filter(
          (r) => r.method === 'GET' && r.path === `/v1/sessions/${session.id}`,
        ).length,
      ).toBeGreaterThanOrEqual(2);
    });
    expect(sink.shown).toHaveLength(1);
    expect(recordQueries.length).toBe(queriesBeforeMuted);
  });
});
