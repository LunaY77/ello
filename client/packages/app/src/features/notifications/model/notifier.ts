import type { GlobalDeltaEvent, Health } from '@/lib/api';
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

export interface NotifierShell {
  onChanges(
    listener: (deltas: GlobalDeltaEvent[] | 'reset') => void,
  ): () => void;
  titleOf(id: string): Promise<string | null>;
}

export interface NotifierDeps {
  shell: NotifierShell;
  sink: NotificationSink;
  isForeground(): boolean;
  prefs(): NotificationPrefs;
  health: {
    current(): Health | null;
    subscribe(listener: (health: Health | null) => void): () => void;
  };
  open(target: NotifyTarget): void;
}

export function bodyOf(text: string): string {
  const flat = text.replace(/\s+/g, ' ').trim();
  const chars = Array.from(flat);
  return chars.length > BODY_LENGTH
    ? `${chars.slice(0, BODY_LENGTH).join('')}…`
    : flat;
}

/**
 * 监听 Global Delta SSE 与健康状态变化，窗口在后台时按用户偏好发系统通知。
 */
export class Notifier {
  readonly #deps: NotifierDeps;
  readonly #seen = new Set<string>();
  #stopped = false;
  #status: Health['status'] | null = null;
  #offs: (() => void)[] = [];

  constructor(deps: NotifierDeps) {
    this.#deps = deps;
  }

  start(): void {
    const health = this.#deps.health.current();
    this.#status = health?.status ?? null;
    this.#offs = [
      this.#deps.shell.onChanges((deltas) => {
        if (deltas === 'reset' || this.#stopped) return;
        for (const delta of deltas) {
          void this.#onDelta(delta);
        }
      }),
      this.#deps.health.subscribe((next) => {
        this.#onHealth(next);
      }),
    ];
  }

  stop(): void {
    this.#stopped = true;
    for (const off of this.#offs) off();
    this.#offs = [];
  }

  async #onDelta(delta: GlobalDeltaEvent): Promise<void> {
    if (this.#deps.isForeground()) return;

    if (delta.entity === 'inbox' && delta.op === 'created') {
      if (!this.#allowed('approval')) return;
      if (!this.#remember(`inbox:${delta.entity_id}`)) return;
      const title =
        typeof delta.payload.title === 'string' && delta.payload.title
          ? delta.payload.title
          : '有新的待审批请求';
      await this.#show(`inbox-${delta.entity_id}`, 'Ello', bodyOf(title), {
        kind: 'approvals',
      });
      return;
    }

    if (
      delta.entity === 'run' &&
      (delta.op === 'updated' || delta.op === 'state_changed') &&
      delta.payload.status === 'completed'
    ) {
      if (!this.#allowed('answer')) return;
      if (!this.#remember(`run:${delta.entity_id}`)) return;
      const sessionId = delta.scope.session_id;
      const title =
        (sessionId && (await this.#deps.shell.titleOf(sessionId))) || 'Ello';
      if (this.#stopped || this.#deps.isForeground()) return;
      await this.#show(
        `run-${delta.entity_id}`,
        title,
        '任务已完成',
        sessionId ? { kind: 'session', id: sessionId } : { kind: 'messages' },
      );
    }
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
        bodyOf(reasons ? `服务异常：${reasons}` : '服务异常'),
        { kind: 'status' },
      );
    }
    if (status) this.#status = status;
  }

  #allowed(kind: NotificationKind): boolean {
    const prefs = this.#deps.prefs();
    return prefs.enabled && prefs[kind];
  }

  #remember(key: string): boolean {
    if (this.#seen.has(key)) return false;
    this.#seen.add(key);
    if (this.#seen.size > SEEN_LIMIT) {
      const oldest = this.#seen.values().next().value;
      if (oldest !== undefined) this.#seen.delete(oldest);
    }
    return true;
  }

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
      if (this.#deps.isForeground()) return;
      await sink.show({ title, body, tag }, () => {
        this.#deps.open(target);
      });
    } catch {
      // 忽略通知权限异常
    }
  }
}
