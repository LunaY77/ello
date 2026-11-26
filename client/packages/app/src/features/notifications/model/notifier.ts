import type { Health, OutboxRow } from '@/lib/api';
import { healthReasons } from '@/lib/health';
import type { NotificationSink } from '@/lib/notify';
import type { NotificationKind, NotificationPrefs } from '@/store/prefs';

/** 点了通知回到哪里。 */
export type NotifyTarget =
  | { kind: 'session'; id: string }
  | { kind: 'messages' }
  | { kind: 'status' }
  | { kind: 'approvals' };

/** 通知正文取前这么多个字。 */
export const BODY_LENGTH = 40;
/** 已经通知过的 id 最多记这么多条，超出时丢最老的。 */
export const SEEN_LIMIT = 500;

/** Notifier 需要的外壳能力；真实的 `Shell` 满足它，测试里用 `FakeBackend` 驱动的 Shell。 */
export interface NotifierShell {
  onChanges(listener: () => void): () => void;
  latestOutboxId(): Promise<number>;
  outboxAfter(afterId: number): Promise<OutboxRow[]>;
  titleOf(id: string): Promise<string | null>;
}

export interface NotifierDeps {
  shell: NotifierShell;
  sink: NotificationSink;
  /** 窗口现在在前台吗；在前台时不发通知。 */
  isForeground(): boolean;
  prefs(): NotificationPrefs;
  /** 外壳健康信息的当前值，以及之后每次变化。 */
  health: {
    current(): Health | null;
    subscribe(listener: (health: Health | null) => void): () => void;
  };
  open(target: NotifyTarget): void;
}

/** 取正文：把空白折成一个空格，只留前几十个字。 */
export function bodyOf(text: string): string {
  const flat = text.replace(/\s+/g, ' ').trim();
  const chars = Array.from(flat);
  return chars.length > BODY_LENGTH
    ? `${chars.slice(0, BODY_LENGTH).join('')}…`
    : flat;
}

/**
 * 决定什么时候发系统通知。四类：
 * - `proactive`：发件箱里新出现的、发给 App 渠道的主动消息；
 * - `answer`：发件箱里新出现的、发给 App 渠道的回复（在 App 里问的事有了最终回答）；
 * - `degraded`：外壳状态从 `ok` 变成 `degraded`，变的那一刻一次；
 * - `approval`：待回答的审批数增加（外壳没有这项能力时为 null，不通知）。
 *
 * 发件箱按行号只往前走一次：第一次读到的最大行号是起点，之前的消息不通知，之后每一行只会被看到一次，
 * 所以重连、重读都不会重复。窗口在前台、总开关或这一类的开关关着、系统不允许时都不发，但前台时错过的也不补发。
 */
export class Notifier {
  readonly #deps: NotifierDeps;
  readonly #seen = new Set<string>();
  #cursor: number | null = null;
  #scanning: Promise<void> | null = null;
  #dirty = false;
  #stopped = false;
  #status: 'ok' | 'degraded' | null = null;
  #approvals: number | null = null;
  #offs: (() => void)[] = [];

  constructor(deps: NotifierDeps) {
    this.#deps = deps;
  }

  start(): void {
    const health = this.#deps.health.current();
    this.#status = health?.status ?? null;
    this.#approvals = health?.counts.approvals_pending ?? null;
    this.#offs = [
      this.#deps.shell.onChanges(() => void this.#scan()),
      this.#deps.health.subscribe((next) => {
        this.#onHealth(next);
      }),
    ];
    // 外壳可能早就连上了，不会再有“重读”的通知。
    void this.#scan();
  }

  stop(): void {
    this.#stopped = true;
    for (const off of this.#offs) off();
    this.#offs = [];
  }

  /** 一次只扫一个；扫的时候又来了变化，扫完再来一遍。 */
  #scan(): Promise<void> {
    if (this.#scanning) {
      this.#dirty = true;
      return this.#scanning;
    }
    const shouldContinue = () => this.#dirty && !this.#stopped;
    this.#scanning = (async () => {
      do {
        this.#dirty = false;
        try {
          await this.#scanOnce();
        } catch {
          // 读不到就等下一次变化；起点没定下来时下一次仍然只记起点。
        }
      } while (shouldContinue());
    })().finally(() => {
      this.#scanning = null;
    });
    return this.#scanning;
  }

  async #scanOnce(): Promise<void> {
    if (this.#cursor === null) {
      this.#cursor = await this.#deps.shell.latestOutboxId();
      return;
    }
    const rows = await this.#deps.shell.outboxAfter(this.#cursor);
    for (const row of rows) {
      this.#cursor = Math.max(this.#cursor, row.id);
      if (this.#stopped) return;
      await this.#onRow(row);
    }
  }

  async #onRow(row: OutboxRow): Promise<void> {
    if (row.channel !== 'app' || row.status === 'dead') return;
    const kind: NotificationKind | null =
      row.kind === 'proactive'
        ? 'proactive'
        : row.kind === 'reply'
          ? 'answer'
          : null;
    if (!kind || !this.#allowed(kind)) return;
    if (!this.#remember(`${kind}:${row.id}`)) return;
    if (this.#deps.isForeground()) return;
    const sessionId = row.session_id;
    const title =
      (sessionId && (await this.#deps.shell.titleOf(sessionId))) || 'Ello';
    if (this.#stopped) return;
    await this.#show(
      `outbox-${row.id}`,
      title,
      bodyOf(row.text),
      sessionId ? { kind: 'session', id: sessionId } : { kind: 'messages' },
    );
  }

  #onHealth(health: Health | null): void {
    if (this.#stopped) return;
    const status = health?.status ?? null;
    if (
      health &&
      this.#status === 'ok' &&
      status === 'degraded' &&
      this.#allowed('degraded') &&
      !this.#deps.isForeground()
    ) {
      const reasons = healthReasons(health)
        .map((reason) => reason.short)
        .join('；');
      void this.#show(
        `degraded-${Date.now()}`,
        'Ello',
        bodyOf(reasons ? `外壳需要注意：${reasons}` : '外壳需要注意'),
        { kind: 'status' },
      );
    }
    if (status) this.#status = status;

    const approvals = health?.counts.approvals_pending ?? null;
    if (
      approvals !== null &&
      this.#approvals !== null &&
      approvals > this.#approvals &&
      this.#allowed('approval') &&
      !this.#deps.isForeground()
    )
      void this.#show(
        `approval-${approvals}-${Date.now()}`,
        'Ello',
        `有 ${approvals} 个工具调用在等你回答`,
        { kind: 'approvals' },
      );
    // 外壳没有这项能力（null）时下一次有数字只算起点，不通知。
    if (health) this.#approvals = approvals;
  }

  #allowed(kind: NotificationKind): boolean {
    const prefs = this.#deps.prefs();
    return prefs.enabled && prefs[kind];
  }

  /** 第一次见到这个 key 返回 true；记录有上限。 */
  #remember(key: string): boolean {
    if (this.#seen.has(key)) return false;
    this.#seen.add(key);
    if (this.#seen.size > SEEN_LIMIT) {
      const oldest = this.#seen.values().next().value;
      if (oldest !== undefined) this.#seen.delete(oldest);
    }
    return true;
  }

  /** 第一次要发时请求权限；不允许就不发。 */
  async #show(
    tag: string,
    title: string,
    body: string,
    target: NotifyTarget,
  ): Promise<void> {
    const stopped = () => this.#stopped;
    if (stopped()) return;
    const { sink } = this.#deps;
    try {
      let permission = await sink.permission();
      if (stopped()) return;
      if (permission === 'default') {
        permission = await sink.request();
        if (stopped()) return;
      }
      if (permission !== 'granted' && permission !== 'unknown') return;
      // 等权限和标题的时候窗口可能回到了前台。
      if (this.#deps.isForeground()) return;
      await sink.show({ title, body, tag }, () => {
        this.#deps.open(target);
      });
    } catch {
      // 通知权限或系统弹窗失败时不让未捕获 rejection 逃逸。
    }
  }
}
