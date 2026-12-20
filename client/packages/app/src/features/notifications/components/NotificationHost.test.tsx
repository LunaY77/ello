import { act, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { NotificationSinkContext } from '../model/context';
import { openNotifyTarget } from '../model/open-target';

import { NotificationHost } from './NotificationHost';

import { AppShell } from '@/components/layouts';
import type {
  NotificationPermission,
  NotificationSink,
  SystemNotification,
} from '@/lib/notify';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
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

  it('opens right panel work item detail and jumps directly to session when clicking a work-item notification', async () => {
    const { backend } = setup();
    await started(backend);
    getPrefsActions().setRightPanelOpen(false);
    getWorkbenchActions().setPendingItemDetailId(null);

    act(() => {
      openNotifyTarget({
        kind: 'approvals',
        botId: backend.bots[0]?.id ?? 'bot_1',
        sessionId: 's-target-work',
        workItemId: 'wi-529',
      });
    });

    expect(getPrefsState().rightPanel.open).toBe(true);
    expect(getWorkbenchState().pendingItemDetailId).toBe('wi-529');
    expect(location.hash).toBe('#/s/s-target-work');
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
});
