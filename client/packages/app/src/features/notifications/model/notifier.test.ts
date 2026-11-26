import { describe, expect, it } from 'vitest';

import {
  BODY_LENGTH,
  bodyOf,
  Notifier,
  type NotifierShell,
  type NotifyTarget,
} from './notifier';

import type { Health, OutboxRow } from '@/lib/api';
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
};

function row(id: number, patch: Partial<OutboxRow> = {}): OutboxRow {
  return {
    id,
    kind: 'proactive',
    channel: 'app',
    text: `消息 ${id}`,
    status: 'pending',
    not_before: '2026-11-23T00:00:00.000Z',
    attempts: 0,
    error: null,
    created_at: '2026-11-23T00:00:00.000Z',
    sent_at: null,
    run_id: null,
    session_id: 's1',
    parts: [],
    ...patch,
  };
}

function health(
  status: 'ok' | 'degraded',
  approvals: number | null = 0,
  modelOk = true,
): Health {
  return {
    status,
    version: 'x',
    started_at: '2026-11-23T00:00:00.000Z',
    timezone: 'Asia/Shanghai',
    quiet_hours: null,
    model_source: { source: 'file', path: '/m.json', ok: modelOk, error: null },
    channels: { feishu: null },
    counts: {
      running_runs: 0,
      pending_events: 0,
      outbox_pending: 0,
      outbox_dead: 0,
      outbox_uncertain: 0,
      approvals_pending: approvals,
    },
  } as unknown as Health;
}

class Harness {
  rows: OutboxRow[] = [];
  titles: Record<string, string> = { s1: '整理发票' };
  foreground = false;
  prefs = { ...ALL_ON };
  permission: NotificationPermission = 'granted';
  /** 系统弹窗里主人的选择。 */
  answer: NotificationPermission = 'granted';
  asked = 0;
  shown: SystemNotification[] = [];
  clicks: (() => void)[] = [];
  opened: NotifyTarget[] = [];
  current: Health | null = null;
  #changes = new Set<() => void>();
  #healths = new Set<(health: Health | null) => void>();
  readonly notifier: Notifier;

  constructor() {
    const shell: NotifierShell = {
      onChanges: (listener) => {
        this.#changes.add(listener);
        return () => this.#changes.delete(listener);
      },
      latestOutboxId: () =>
        Promise.resolve(Math.max(0, ...this.rows.map((item) => item.id))),
      outboxAfter: (after) =>
        Promise.resolve(this.rows.filter((item) => item.id > after)),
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

  async changed() {
    for (const listener of this.#changes) listener();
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

describe('Notifier outbox messages', () => {
  it('does not notify about rows that were there before it started, then notifies about new ones', async () => {
    const h = new Harness();
    h.rows = [row(1), row(2)];
    await h.start();
    expect(h.shown).toEqual([]);

    h.rows.push(row(3, { text: '发票已经整理好了' }));
    await h.changed();
    expect(h.shown).toEqual([
      { title: '整理发票', body: '发票已经整理好了', tag: 'outbox-3' },
    ]);
  });

  it('uses "Ello" as the title when the row has no session, and the first 40 characters as the body', async () => {
    const h = new Harness();
    await h.start();
    h.rows.push(row(1, { session_id: undefined, text: '字'.repeat(100) }));
    await h.changed();
    expect(h.shown[0]?.title).toBe('Ello');
    expect(h.shown[0]?.body).toBe(`${'字'.repeat(BODY_LENGTH)}…`);
    h.clicks[0]?.();
    expect(h.opened).toEqual([{ kind: 'messages' }]);
  });

  it('collapses whitespace in the body', () => {
    expect(bodyOf('第一行\n\n  第二行')).toBe('第一行 第二行');
  });

  it('notifies about the final answer to something asked in the App, and a click opens that session', async () => {
    const h = new Harness();
    await h.start();
    h.rows.push(row(1, { kind: 'reply', text: '查到了' }));
    await h.changed();
    expect(h.shown).toHaveLength(1);
    h.clicks[0]?.();
    expect(h.opened).toEqual([{ kind: 'session', id: 's1' }]);
  });

  it('ignores other channels, other kinds and rows that failed for good', async () => {
    const h = new Harness();
    await h.start();
    h.rows.push(
      row(1, { channel: 'feishu' }),
      row(2, { kind: 'notice' }),
      row(3, { kind: 'approval' }),
      row(4, { kind: 'message' }),
      row(5, { status: 'dead' }),
    );
    await h.changed();
    expect(h.shown).toEqual([]);
  });

  it('notifies once per row, across repeated changes and a reset', async () => {
    const h = new Harness();
    await h.start();
    h.rows.push(row(1));
    await h.changed();
    await h.changed();
    await h.changed();
    h.rows.push(row(2));
    await h.changed();
    expect(h.shown.map((item) => item.tag)).toEqual(['outbox-1', 'outbox-2']);
  });

  it('does not notify while the window is in the foreground, and does not catch up later', async () => {
    const h = new Harness();
    await h.start();
    h.foreground = true;
    h.rows.push(row(1));
    await h.changed();
    expect(h.shown).toEqual([]);
    h.foreground = false;
    await h.changed();
    expect(h.shown).toEqual([]);
  });

  it('stops after stop()', async () => {
    const h = new Harness();
    await h.start();
    h.notifier.stop();
    h.rows.push(row(1));
    await h.changed();
    expect(h.shown).toEqual([]);
  });
});

describe('Notifier switches', () => {
  it('sends nothing when the master switch is off', async () => {
    const h = new Harness();
    h.prefs = { ...ALL_ON, enabled: false };
    await h.start();
    h.rows.push(row(1), row(2, { kind: 'reply' }));
    await h.changed();
    await h.healthIs(health('ok'));
    await h.healthIs(health('degraded', 1));
    expect(h.shown).toEqual([]);
  });

  it.each([
    ['proactive', row(1)],
    ['answer', row(1, { kind: 'reply' })],
  ] as const)('the %s switch turns off only that kind', async (key, off) => {
    const h = new Harness();
    h.prefs = { ...ALL_ON, [key]: false };
    await h.start();
    h.rows.push(
      off,
      row(2, { kind: key === 'proactive' ? 'reply' : 'proactive' }),
    );
    await h.changed();
    expect(h.shown.map((item) => item.tag)).toEqual(['outbox-2']);
  });

  it('the degraded switch turns off the degraded notification only', async () => {
    const h = new Harness();
    h.current = health('ok', 0);
    h.prefs = { ...ALL_ON, degraded: false };
    await h.start();
    await h.healthIs(health('degraded', 1, false));
    expect(h.shown.map((item) => item.title)).toEqual(['Ello']);
    expect(h.shown[0]?.body).toContain('有 1 个');
  });

  it('the approval switch turns off the approval notification only', async () => {
    const h = new Harness();
    h.current = health('ok', 0);
    h.prefs = { ...ALL_ON, approval: false };
    await h.start();
    await h.healthIs(health('degraded', 1, false));
    expect(h.shown).toHaveLength(1);
    expect(h.shown[0]?.body).toContain('模型来源出错');
  });
});

describe('Notifier health', () => {
  it('notifies once when the shell goes from ok to degraded, with the reasons', async () => {
    const h = new Harness();
    h.current = health('ok');
    await h.start();
    await h.healthIs(health('degraded', 0, false));
    expect(h.shown).toHaveLength(1);
    expect(h.shown[0]?.body).toBe('外壳需要注意：模型来源出错');
    h.clicks[0]?.();
    expect(h.opened).toEqual([{ kind: 'status' }]);

    await h.healthIs(health('degraded', 0, false));
    await h.healthIs(health('degraded', 0, false));
    expect(h.shown).toHaveLength(1);

    await h.healthIs(health('ok'));
    await h.healthIs(health('degraded', 0, false));
    expect(h.shown).toHaveLength(2);
  });

  it('does not notify about a shell that was already degraded when it started, nor about the first health read', async () => {
    const h = new Harness();
    h.current = health('degraded', 0, false);
    await h.start();
    await h.healthIs(health('degraded', 0, false));
    expect(h.shown).toEqual([]);

    const fresh = new Harness();
    await fresh.start();
    await fresh.healthIs(health('degraded', 0, false));
    expect(fresh.shown).toEqual([]);
  });

  it('does not notify about a degraded shell while the window is in the foreground', async () => {
    const h = new Harness();
    h.current = health('ok');
    h.foreground = true;
    await h.start();
    await h.healthIs(health('degraded', 0, false));
    expect(h.shown).toEqual([]);
  });

  it('notifies when pending approvals increase, not when they stay or fall', async () => {
    const h = new Harness();
    h.current = health('ok', 0);
    await h.start();
    await h.healthIs(health('ok', 1));
    expect(h.shown).toHaveLength(1);
    expect(h.shown[0]?.body).toBe('有 1 个工具调用在等你回答');
    h.clicks[0]?.();
    expect(h.opened).toEqual([{ kind: 'approvals' }]);

    await h.healthIs(health('ok', 1));
    await h.healthIs(health('ok', 0));
    expect(h.shown).toHaveLength(1);
    await h.healthIs(health('ok', 2));
    expect(h.shown).toHaveLength(2);
  });

  it('ignores a shell without approvals (null), and counts from the first number after it', async () => {
    const h = new Harness();
    h.current = health('ok', null);
    await h.start();
    await h.healthIs(health('ok', null));
    expect(h.shown).toEqual([]);
    await h.healthIs(health('ok', 3));
    expect(h.shown).toEqual([]);
    await h.healthIs(health('ok', 4));
    expect(h.shown).toHaveLength(1);
  });
});

describe('Notifier permission', () => {
  it('asks the system the first time it needs to, then sends if allowed', async () => {
    const h = new Harness();
    h.permission = 'default';
    await h.start();
    h.rows.push(row(1));
    await h.changed();
    expect(h.asked).toBe(1);
    expect(h.shown).toHaveLength(1);
    h.rows.push(row(2));
    await h.changed();
    expect(h.asked).toBe(1);
    expect(h.shown).toHaveLength(2);
  });

  it('sends nothing when the owner says no in the system dialog', async () => {
    const h = new Harness();
    h.permission = 'default';
    h.answer = 'denied';
    await h.start();
    h.rows.push(row(1));
    await h.changed();
    expect(h.asked).toBe(1);
    expect(h.shown).toEqual([]);
  });

  it('sends nothing, and does not ask again, when the system said no', async () => {
    const h = new Harness();
    h.permission = 'denied';
    await h.start();
    h.rows.push(row(1), row(2));
    await h.changed();
    expect(h.shown).toEqual([]);
    expect(h.asked).toBe(0);
  });

  it('does not notify when the environment has no notifications', async () => {
    const h = new Harness();
    h.permission = 'unsupported';
    await h.start();
    h.rows.push(row(1));
    await h.changed();
    expect(h.shown).toEqual([]);
  });
});
