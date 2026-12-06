import { describe, expect, it } from 'vitest';

import {
  BODY_LENGTH,
  bodyOf,
  Notifier,
  type NotifierShell,
  type NotifyTarget,
} from './notifier';

import type { GlobalDeltaEvent, Health } from '@/lib/api';
import type {
  NotificationPermission,
  NotificationSink,
  SystemNotification,
} from '@/lib/notify';
import type { NotificationPrefs } from '@/store/prefs';

const ALL_ON: NotificationPrefs = {
  enabled: true,
  proactive: true,
  answer: true,
  degraded: true,
  approval: true,
  dnd: {
    enabled: false,
    untilIso: null,
    allowP0Bypass: true,
    schedule: { enabled: false, start: '22:00', end: '08:00' },
  },
  preset: 'all',
  tiers: { p0: true, p1: true, p2: true },
  mutedFolderIds: [],
};

function inboxDelta(
  seq: number,
  entityId: string,
  title = `审批请求 ${seq}`,
): GlobalDeltaEvent {
  return {
    seq,
    event: 'entity.changed',
    entity: 'inbox',
    entity_id: entityId,
    op: 'created',
    revision: 1,
    payload: { title },
    scope: {},
    at: '2026-12-01T00:00:00.000Z',
  };
}

function completedRunDelta(
  seq: number,
  runId: string,
  sessionId?: string,
): GlobalDeltaEvent {
  return {
    seq,
    event: 'entity.changed',
    entity: 'run',
    entity_id: runId,
    op: 'updated',
    revision: 1,
    payload: { status: 'completed' },
    scope: sessionId ? { session_id: sessionId } : {},
    at: '2026-12-01T00:00:00.000Z',
  };
}

function health(status: 'ok' | 'degraded', dbOk = true): Health {
  return {
    status,
    version: '2.0.0',
    api_schema_version: 2,
    db_ok: dbOk,
    draining: false,
    active_runs: 0,
    connectors_connected: 0,
    desktop_host_online: false,
    server_time: '2026-12-01T00:00:00.000Z',
    observability: {
      enabled: false,
      exporter: 'none',
      content_policy: 'metadata',
      exported_spans: 0,
      failed_exports: 0,
      langfuse_configured: false,
    },
  };
}

class Harness {
  titles: Record<string, string> = { s1: '整理发票' };
  foreground = false;
  prefs = { ...ALL_ON };
  permission: NotificationPermission = 'granted';
  answer: NotificationPermission = 'granted';
  asked = 0;
  shown: SystemNotification[] = [];
  clicks: (() => void)[] = [];
  opened: NotifyTarget[] = [];
  current: Health | null = null;
  #changes = new Set<(deltas: GlobalDeltaEvent[] | 'reset') => void>();
  #healths = new Set<(health: Health | null) => void>();
  readonly notifier: Notifier;

  constructor() {
    const shell: NotifierShell = {
      onChanges: (listener) => {
        this.#changes.add(listener);
        return () => this.#changes.delete(listener);
      },
      titleOf: (id) => Promise.resolve(this.titles[id] ?? null),
    };
    const sink: NotificationSink = {
      permission: () => Promise.resolve(this.permission),
      request: () => {
        this.asked += 1;
        this.permission = this.answer;
        return Promise.resolve(this.permission);
      },
      show: (notification, onClick) => {
        this.shown.push(notification);
        this.clicks.push(onClick);
        return Promise.resolve();
      },
    };
    this.notifier = new Notifier({
      shell,
      sink,
      isForeground: () => this.foreground,
      prefs: () => this.prefs,
      health: {
        current: () => this.current,
        subscribe: (listener) => {
          this.#healths.add(listener);
          return () => this.#healths.delete(listener);
        },
      },
      open: (target) => this.opened.push(target),
    });
  }

  async start() {
    this.notifier.start();
    await this.settle();
  }

  async emit(deltas: GlobalDeltaEvent[] | 'reset') {
    for (const listener of this.#changes) listener(deltas);
    await this.settle();
  }

  async healthIs(next: Health | null) {
    this.current = next;
    for (const listener of this.#healths) listener(next);
    await this.settle();
  }

  async settle() {
    for (let i = 0; i < 20; i += 1) await Promise.resolve();
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
}

describe('Notifier Global Delta events', () => {
  it('notifies once per created inbox item and opens approvals on click', async () => {
    const h = new Harness();
    await h.start();

    await h.emit([inboxDelta(1, 'inb-1', '请确认 git push')]);
    await h.emit([inboxDelta(2, 'inb-1', '请确认 git push')]);
    expect(h.shown).toEqual([
      { title: 'Ello', body: '请确认 git push', tag: 'inbox-inb-1' },
    ]);
    h.clicks[0]?.();
    expect(h.opened).toEqual([{ kind: 'approvals' }]);
  });

  it('truncates long notification bodies to BODY_LENGTH and collapses whitespace', async () => {
    expect(bodyOf('第一行\n\n  第二行')).toBe('第一行 第二行');
    const h = new Harness();
    await h.start();
    await h.emit([inboxDelta(1, 'inb-long', '字'.repeat(100))]);
    expect(h.shown[0]?.body).toBe(`${'字'.repeat(BODY_LENGTH)}…`);
  });

  it('notifies on completed runs and navigates to the session or messages', async () => {
    const h = new Harness();
    await h.start();

    await h.emit([completedRunDelta(1, 'run-1', 's1')]);
    expect(h.shown[0]).toEqual({
      title: '整理发票',
      body: '任务已完成',
      tag: 'run-run-1',
    });
    h.clicks[0]?.();
    expect(h.opened).toEqual([{ kind: 'session', id: 's1' }]);

    await h.emit([completedRunDelta(2, 'run-2')]);
    expect(h.shown[1]?.title).toBe('Ello');
    h.clicks[1]?.();
    expect(h.opened[1]).toEqual({ kind: 'messages' });
  });

  it('ignores reset frames, foreground state, and events after stop()', async () => {
    const h = new Harness();
    await h.start();
    await h.emit('reset');
    h.foreground = true;
    await h.emit([inboxDelta(1, 'inb-fg')]);
    expect(h.shown).toEqual([]);

    h.foreground = false;
    h.notifier.stop();
    await h.emit([inboxDelta(2, 'inb-stopped')]);
    expect(h.shown).toEqual([]);
  });
});

describe('Notifier switches & health', () => {
  it('respects master, approval, answer, and degraded switches', async () => {
    const h = new Harness();
    h.current = health('ok');
    h.prefs = { ...ALL_ON, enabled: false };
    await h.start();
    await h.emit([inboxDelta(1, 'inb-1'), completedRunDelta(2, 'run-1', 's1')]);
    await h.healthIs(health('degraded', false));
    expect(h.shown).toEqual([]);

    h.prefs = { ...ALL_ON, approval: false };
    await h.emit([inboxDelta(3, 'inb-2'), completedRunDelta(4, 'run-2', 's1')]);
    expect(h.shown.map((item) => item.tag)).toEqual(['run-run-2']);
  });

  it('notifies when health transitions from ok to degraded and opens status', async () => {
    const h = new Harness();
    h.current = health('ok');
    await h.start();
    await h.healthIs(health('degraded', false));
    expect(h.shown).toHaveLength(1);
    expect(h.shown[0]?.body).toContain('服务异常');
    h.clicks[0]?.();
    expect(h.opened).toEqual([{ kind: 'status' }]);

    await h.healthIs(health('degraded', false));
    expect(h.shown).toHaveLength(1);
  });

  it('requests permission lazily and stops notifying when denied or unsupported', async () => {
    const h = new Harness();
    h.permission = 'default';
    await h.start();
    await h.emit([inboxDelta(1, 'inb-1')]);
    expect(h.asked).toBe(1);
    expect(h.shown).toHaveLength(1);

    const denied = new Harness();
    denied.permission = 'denied';
    await denied.start();
    await denied.emit([inboxDelta(1, 'inb-1')]);
    expect(denied.asked).toBe(0);
    expect(denied.shown).toEqual([]);
  });
});
