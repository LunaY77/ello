import { describe, expect, it } from 'vitest';

import {
  BODY_LENGTH,
  bodyOf,
  cleanNotifyBotName,
  Notifier,
  type NotifierSessionSnapshot,
  type NotifierShell,
  type NotifyTarget,
} from './notifier';

import type {
  Bot,
  BotMessage,
  GlobalDeltaEvent,
  Health,
  InboxItem,
  Session,
  WorkItemView,
} from '@/lib/api';
import type {
  NotificationPermission,
  NotificationSink,
  SystemNotification,
} from '@/lib/notify';
import type { NotificationPrefs } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';

const SEED = new FakeBackend();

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
    schedule: { enabled: false, start: '23:00', end: '08:00' },
  },
  preset: 'all',
  tiers: { p0: true, p1: true, p2: true },
};

function makeBot(id: string, name: string, muted = false): Bot {
  const base = SEED.bots[0];
  if (!base) throw new Error('missing seeded bot');
  return {
    ...structuredClone(base),
    id,
    name,
    muted,
  };
}

function makeSession(
  id: string,
  botId: string,
  title: string,
  muted = false,
): Session {
  const base = SEED.addSession({ id, bot_id: botId, title });
  return {
    ...base,
    id,
    bot_id: botId,
    bot_name: botId,
    title,
    muted,
  };
}

function inboxDelta(
  seq: number,
  entityId: string,
  payload: Record<string, unknown> = { title: `审批请求 ${seq}` },
  scope: Record<string, string> = {},
): GlobalDeltaEvent {
  return {
    seq,
    event: 'entity.changed',
    entity: 'inbox',
    entity_id: entityId,
    op: 'created',
    revision: 1,
    payload,
    scope,
    at: '2026-12-01T00:00:00.000Z',
  };
}

function runDelta(
  seq: number,
  runId: string,
  status: 'completed' | 'failed',
  sessionId?: string,
  payload: Record<string, unknown> = {},
  botId?: string,
): GlobalDeltaEvent {
  const scope: Record<string, string> = {};
  if (sessionId) scope.session_id = sessionId;
  if (botId) scope.bot_id = botId;
  return {
    seq,
    event: 'entity.changed',
    entity: 'run',
    entity_id: runId,
    op: 'updated',
    revision: 1,
    payload: { status, ...payload },
    scope,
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
    desktop_online: false,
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
  bots: Record<string, Bot> = {
    b1: makeBot('b1', '@Dev Lead'),
    b2: makeBot('b2', 'Researcher'),
  };
  sessions: Record<string, NotifierSessionSnapshot> = {
    s1: {
      session: makeSession('s1', 'b1', '整理发票'),
      bot: makeBot('b1', '@Dev Lead'),
      records: [
        {
          seq: 1,
          kind: 'item',
          data: {
            item: {
              type: 'message',
              role: 'assistant',
              content: [
                {
                  type: 'output_text',
                  text: '已完成 12 张发票核对并导出汇总表。',
                },
              ],
            },
            meta: { run_id: 'run-1', at: '2026-12-01T00:00:00.000Z' },
          },
        },
      ],
    },
  };
  inboxes: Record<string, InboxItem> = {};
  workItems: Record<string, WorkItemView> = {};
  swarmMessages: Record<string, BotMessage> = {};
  foreground = false;
  suppressWhenFocused = true;
  nowDate = new Date('2026-12-20T15:00:00');
  prefs: NotificationPrefs = structuredClone(ALL_ON);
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
      getBot: (botId) => Promise.resolve(this.bots[botId] ?? null),
      inspectSession: (sid) =>
        Promise.resolve(
          this.sessions[sid] ?? { session: null, bot: null, records: [] },
        ),
      getInboxItem: (inboxId) => Promise.resolve(this.inboxes[inboxId] ?? null),
      getWorkItem: (itemId) => Promise.resolve(this.workItems[itemId] ?? null),
      getSwarmMessage: (_swarmId, msgId) =>
        Promise.resolve(this.swarmMessages[msgId] ?? null),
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
      suppressWhenFocused: () => this.suppressWhenFocused,
      now: () => this.nowDate,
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

describe('Notifier Global Delta events & Bot-named rich previews', () => {
  it('strips @ from Bot names, formats concrete inbox question/command details, and carries jump context on click', async () => {
    expect(cleanNotifyBotName('@@Dev Lead ')).toBe('Dev Lead');
    const h = new Harness();
    h.inboxes['inb-1'] = {
      id: 'inb-1',
      bot_id: 'b1',
      session_id: 's1',
      run_id: 'run-1',
      kind: 'cmd',
      state: 'pending',
      title: '推送分支并创建 PR',
      summary: 'git push origin fix/329',
      payload: {
        command: 'git push origin fix/329',
        item_id: 'wi-529',
      },
      revision: 1,
      created_at: '2026-12-01T00:00:00.000Z',
    };
    await h.start();

    await h.emit([
      inboxDelta(
        1,
        'inb-1',
        { title: '推送分支并创建 PR' },
        { bot_id: 'b1', session_id: 's1' },
      ),
    ]);
    await h.emit([inboxDelta(2, 'inb-1')]);

    expect(h.shown).toEqual([
      {
        title: 'Dev Lead · 待审批',
        body: '推送分支并创建 PR：git push origin fix/329',
        tag: 'inbox-inb-1',
      },
    ]);
    h.clicks[0]?.();
    expect(h.opened).toEqual([
      {
        kind: 'workspace',
        botId: 'b1',
        sessionId: 's1',
        workItemId: 'wi-529',
        inboxId: 'inb-1',
      },
    ]);
  });

  it('truncates long notification bodies to BODY_LENGTH (120) and collapses whitespace', async () => {
    expect(bodyOf('第一行\n\n  第二行')).toBe('第一行 第二行');
    const h = new Harness();
    await h.start();
    await h.emit([inboxDelta(1, 'inb-long', { title: '字'.repeat(160) })]);
    expect(h.shown[0]?.body).toBe(`${'字'.repeat(BODY_LENGTH)}…`);
  });

  it('extracts real assistant reply on completed runs, error details on failed runs, standalone work_item needs_you, and cross-bot messages', async () => {
    const h = new Harness();
    const baseWi = SEED.workItems[0];
    if (!baseWi) throw new Error('missing seeded workItem');
    h.workItems['wi-99'] = {
      ...structuredClone(baseWi),
      id: 'wi-99',
      owner_bot_id: 'b1',
      owner_bot_name: '@Dev Lead',
      session_id: null,
      title: '数据库迁移方案拍板',
      description: '是否立即执行 goose up 升级本地库？',
      status: 'needs_you',
      revision: 2,
    };
    h.swarmMessages['msg-1'] = {
      id: 'msg-1',
      swarm_id: 'sw-1',
      from_bot_id: 'b1',
      to_bot_id: 'b2',
      kind: 'handoff',
      status: 'delivered',
      payload: {
        subject: '前端门禁全绿请评审',
        body: 'PR #331 已推送，Storybook axe 0 违规。',
      },
      created_at: '2026-12-01T00:00:00.000Z',
    };
    await h.start();

    // 1. Completed run -> pure Bot name · sessionTitle + real assistant output_text
    await h.emit([runDelta(1, 'run-1', 'completed', 's1')]);
    expect(h.shown[0]).toEqual({
      title: 'Dev Lead · 整理发票',
      body: '已完成 12 张发票核对并导出汇总表。',
      tag: 'run-run-1',
    });
    h.clicks[0]?.();
    expect(h.opened[0]).toEqual({
      kind: 'workspace',
      botId: 'b1',
      sessionId: 's1',
    });

    // 2. Failed run -> Bot name · 运行失败 + concrete error reason
    await h.emit([
      runDelta(2, 'run-fail-1', 'failed', 's1', {
        error_message: 'pnpm typecheck exited with code 2',
      }),
    ]);
    expect(h.shown[1]).toEqual({
      title: 'Dev Lead · 运行失败',
      body: 'pnpm typecheck exited with code 2',
      tag: 'run-run-fail-1',
    });

    // 3. Standalone work_item(needs_you) without inbox item
    await h.emit([
      {
        seq: 3,
        event: 'entity.changed',
        entity: 'work_item',
        entity_id: 'wi-99',
        op: 'updated',
        revision: 2,
        payload: { status: 'needs_you' },
        scope: { bot_id: 'b1' },
        at: '2026-12-01T00:00:00.000Z',
      },
    ]);
    expect(h.shown[2]).toEqual({
      title: 'Dev Lead · 待你处理',
      body: '数据库迁移方案拍板：是否立即执行 goose up 升级本地库？',
      tag: 'work-item-wi-99',
    });
    h.clicks[2]?.();
    expect(h.opened[1]).toEqual({
      kind: 'workspace',
      botId: 'b1',
      sessionId: null,
      workItemId: 'wi-99',
    });

    // 4. Cross-bot message -> Sender → Recipient + real subject & body
    await h.emit([
      {
        seq: 4,
        event: 'entity.changed',
        entity: 'bot_message',
        entity_id: 'msg-1',
        op: 'created',
        revision: 1,
        payload: {},
        scope: { swarm_id: 'sw-1', bot_id: 'b2' },
        at: '2026-12-01T00:00:00.000Z',
      },
    ]);
    expect(h.shown[3]).toEqual({
      title: 'Dev Lead → Researcher',
      body: '前端门禁全绿请评审：PR #331 已推送，Storybook axe 0 违规。',
      tag: 'bot-msg-msg-1',
    });
  });

  it('strictly enforces DND (manual, untilIso expiry, overnight schedule, allowP0Bypass), bot.muted, session.muted, and suppressWhenFocused', async () => {
    const h = new Harness();
    await h.start();

    // 1. Overnight DND schedule active at 23:30: blocks P1 completed run, allows P0 inbox when allowP0Bypass=true
    h.prefs.dnd.schedule = { enabled: true, start: '23:00', end: '08:00' };
    h.nowDate = new Date('2026-12-20T23:30:00');
    await h.emit([
      runDelta(1, 'run-dnd-p1', 'completed', 's1'),
      inboxDelta(
        2,
        'inb-dnd-p0-allowed',
        { title: '紧急审批' },
        { bot_id: 'b1', session_id: 's1' },
      ),
    ]);
    expect(h.shown.map((n) => n.tag)).toEqual(['inbox-inb-dnd-p0-allowed']);

    // 2. allowP0Bypass=false blocks P0 inbox & failed runs too
    h.prefs.dnd.allowP0Bypass = false;
    await h.emit([
      inboxDelta(3, 'inb-dnd-p0-blocked', { title: '被拦截的 P0' }),
      runDelta(4, 'run-dnd-fail-blocked', 'failed', 's1'),
    ]);
    expect(h.shown).toHaveLength(1);

    // 3. Expired untilIso no longer blocks notifications
    h.prefs.dnd.schedule.enabled = false;
    h.prefs.dnd.enabled = true;
    h.prefs.dnd.untilIso = new Date('2026-12-20T08:00:00').toISOString();
    h.nowDate = new Date('2026-12-20T09:00:00');
    await h.emit([runDelta(5, 'run-after-until', 'completed', 's1')]);
    expect(h.shown.map((n) => n.tag)).toContain('run-run-after-until');

    // 4. bot.muted=true blocks all notifications from that Bot (including P0)
    h.prefs.dnd.enabled = false;
    h.prefs.dnd.untilIso = null;
    h.prefs.dnd.allowP0Bypass = true;
    h.bots.b1 = makeBot('b1', 'Dev Lead', true);
    const prevS1 = h.sessions.s1;
    if (!prevS1) throw new Error('missing s1');
    h.sessions.s1 = {
      ...prevS1,
      bot: h.bots.b1,
    };
    const countBeforeBotMute = h.shown.length;
    await h.emit([
      inboxDelta(
        6,
        'inb-bot-muted',
        { title: '已静音 Bot' },
        { bot_id: 'b1', session_id: 's1' },
      ),
      runDelta(7, 'run-bot-muted', 'completed', 's1'),
    ]);
    expect(h.shown).toHaveLength(countBeforeBotMute);

    // 5. session.muted=true blocks notifications for that session even when Bot is unmuted
    h.bots.b1 = makeBot('b1', 'Dev Lead', false);
    h.sessions.s1 = {
      session: makeSession('s1', 'b1', '整理发票', true),
      bot: h.bots.b1,
      records: [],
    };
    await h.emit([runDelta(8, 'run-session-muted', 'completed', 's1')]);
    expect(h.shown).toHaveLength(countBeforeBotMute);

    // 6. Foreground suppression obeys suppressWhenFocused setting
    h.sessions.s1 = {
      session: makeSession('s1', 'b1', '整理发票', false),
      bot: h.bots.b1,
      records: [],
    };
    h.foreground = true;
    h.suppressWhenFocused = true;
    await h.emit([runDelta(9, 'run-fg-suppressed', 'completed', 's1')]);
    expect(h.shown).toHaveLength(countBeforeBotMute);

    h.suppressWhenFocused = false;
    await h.emit([runDelta(10, 'run-fg-allowed', 'completed', 's1')]);
    expect(h.shown.map((n) => n.tag)).toContain('run-run-fg-allowed');
  });
});

describe('Notifier switches & health', () => {
  it('respects master, approval, answer, degraded switches, and lazy permission prompts', async () => {
    const h = new Harness();
    h.current = health('ok');
    h.prefs = { ...structuredClone(ALL_ON), enabled: false };
    await h.start();
    await h.emit([
      inboxDelta(1, 'inb-1'),
      runDelta(2, 'run-1', 'completed', 's1'),
    ]);
    await h.healthIs(health('degraded', false));
    expect(h.shown).toEqual([]);

    h.prefs = { ...structuredClone(ALL_ON), approval: false };
    await h.emit([
      inboxDelta(3, 'inb-2'),
      runDelta(4, 'run-2', 'completed', 's1'),
    ]);
    expect(h.shown.map((item) => item.tag)).toEqual(['run-run-2']);

    await h.healthIs(health('ok'));
    await h.healthIs(health('degraded', false));
    expect(h.shown.at(-1)?.body).toContain('服务异常');
    h.clicks.at(-1)?.();
    expect(h.opened.at(-1)).toEqual({ kind: 'status' });

    const lazy = new Harness();
    lazy.permission = 'default';
    await lazy.start();
    await lazy.emit([inboxDelta(1, 'inb-lazy')]);
    expect(lazy.asked).toBe(1);
    expect(lazy.shown).toHaveLength(1);

    const denied = new Harness();
    denied.permission = 'denied';
    await denied.start();
    await denied.emit([inboxDelta(1, 'inb-denied')]);
    expect(denied.asked).toBe(0);
    expect(denied.shown).toEqual([]);
  });
});
