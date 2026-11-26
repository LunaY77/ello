import { act, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { NotificationSinkContext } from '../model/context';
import { openNotifyTarget } from '../model/open-target';

import { NotificationHost } from './NotificationHost';

import { AppShell } from '@/components/layouts';
import type {
  NotificationPermission,
  NotificationSink,
  SystemNotification,
} from '@/lib/notify';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { brokenModels, FakeBackend } from '@/testing/fake-backend';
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
  const session = backend.createSession({ title: '整理发票' });
  const sink = new FakeSink();
  renderWithProviders(
    <NotificationSinkContext.Provider value={sink}>
      <NotificationHost isForeground={() => foreground} />
      <p>ready</p>
    </NotificationSinkContext.Provider>,
    { shell: createTestShell(backend) },
  );
  return { backend, session, sink };
}

/** 连上并读到起点之后再加数据：起点之前的行不通知。 */
async function started(backend: FakeBackend) {
  await screen.findByText('ready');
  await waitFor(() => {
    expect(backend.requests.some((r) => r.path === '/v1/outbox')).toBe(true);
  });
}

describe('NotificationHost with the real shell connection', () => {
  it('notifies about a new App message with the session title, and a click opens the session', async () => {
    const { backend, session, sink } = setup();
    backend.addOutbox({ session_id: session.id, text: 'old' });
    await started(backend);
    backend.addOutbox({ session_id: session.id, text: '发票已经整理好了' });
    await waitFor(() => {
      expect(sink.shown).toHaveLength(1);
    });
    expect(sink.shown[0]).toMatchObject({
      title: '整理发票',
      body: '发票已经整理好了',
    });
    sink.clicks[0]?.();
    expect(location.hash).toBe(`#/s/${session.id}`);
  });

  it('closes an open overlay before jumping, so the session is not covered', async () => {
    const { backend, session, sink } = setup();
    await started(backend);
    getUiState().openSettings('status');
    expect(getUiState().dialog).toBe('settings');
    backend.addOutbox({ session_id: session.id, text: '好了' });
    await waitFor(() => {
      expect(sink.shown).toHaveLength(1);
    });
    sink.clicks[0]?.();
    expect(getUiState().dialog).toBeNull();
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
      const session = backend.createSession({ title: '整理发票' });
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

    it('an answer notification closes the drawer and stops on the session', async () => {
      const { backend, session, sink } = narrow();
      await started(backend);
      act(() => {
        getUiState().setDrawer(true);
      });
      expect(await screen.findByText('侧栏内容')).toBeInTheDocument();
      backend.addOutbox({ session_id: session.id, text: '好了' });
      await waitFor(() => {
        expect(sink.shown).toHaveLength(1);
      });
      act(() => {
        sink.clicks[0]?.();
      });
      await waitFor(() => {
        expect(screen.queryByText('侧栏内容')).toBeNull();
      });
      expect(getUiState().drawer).toBe(false);
      expect(location.hash).toBe(`#/s/${session.id}`);
    });

    it.each([
      [{ kind: 'messages' }, '#/activity/messages'],
      [{ kind: 'approvals' }, '#/approvals'],
    ] as const)(
      'a %j notification closes the drawer too',
      async (target, hash) => {
        const { backend } = narrow();
        await started(backend);
        act(() => {
          getUiState().setDrawer(true);
        });
        expect(await screen.findByText('侧栏内容')).toBeInTheDocument();
        act(() => {
          openNotifyTarget(target);
        });
        await waitFor(() => {
          expect(screen.queryByText('侧栏内容')).toBeNull();
        });
        expect(getUiState().drawer).toBe(false);
        expect(location.hash).toBe(hash);
      },
    );
  });

  it('does not notify in the foreground', async () => {
    const front = setup(true);
    await started(front.backend);
    front.backend.addOutbox({ session_id: front.session.id });
    await waitFor(() => {
      expect(
        front.backend.requests.filter((r) => r.path === '/v1/outbox').length,
      ).toBeGreaterThan(1);
    });
    expect(front.sink.shown).toEqual([]);
  });

  it('notifies once when the model source breaks, and once per message across a re-read of everything', async () => {
    const { backend, session, sink } = setup();
    await started(backend);
    backend.modelSource = brokenModels();
    backend.addOutbox({ session_id: session.id, text: '第一条' });
    await waitFor(() => {
      expect(sink.shown).toHaveLength(2);
    });
    expect(sink.shown.map((item) => item.body)).toEqual(
      expect.arrayContaining(['第一条', '外壳需要注意：模型来源出错']),
    );

    backend.pruneChanges();
    backend.addOutbox({ session_id: session.id, text: '第二条' });
    await waitFor(() => {
      expect(sink.shown).toHaveLength(3);
    });
    expect(sink.shown.at(-1)?.body).toBe('第二条');
    expect(sink.shown.filter((item) => item.body === '第一条')).toHaveLength(1);
  });

  it('honors the switches in the prefs', async () => {
    const { backend, session, sink } = setup();
    await started(backend);
    getPrefsState().setNotification('proactive', false);
    backend.addOutbox({ session_id: session.id, text: '不通知' });
    await waitFor(() => {
      expect(
        backend.requests.filter((r) => r.path === '/v1/outbox').length,
      ).toBeGreaterThan(1);
    });
    expect(sink.shown).toEqual([]);
  });
});
