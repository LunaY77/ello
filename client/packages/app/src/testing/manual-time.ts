import type { Sleep, Visibility } from '@/lib/api';

interface Pending {
  ms: number;
  resolve: () => void;
}

/**
 * 手动推进的 sleep：长轮询的退避、后台节流和请求超时都经它等待，测试决定哪一个到期。
 * 被 signal 取消的等待立即结束并从列表里移除。
 */
export class ManualSleep {
  readonly #pending = new Set<Pending>();

  readonly sleep: Sleep = (ms, signal) =>
    new Promise<void>((resolve) => {
      if (signal.aborted) {
        resolve();
        return;
      }
      const entry: Pending = {
        ms,
        resolve: () => {
          this.#pending.delete(entry);
          signal.removeEventListener('abort', entry.resolve);
          resolve();
        },
      };
      this.#pending.add(entry);
      signal.addEventListener('abort', entry.resolve, { once: true });
    });

  /** 正在等的时长，按开始顺序。 */
  get pending(): number[] {
    return [...this.#pending].map((entry) => entry.ms);
  }

  /** 让时长满足条件的等待到期；返回到期的个数。 */
  fire(match: (ms: number) => boolean = () => true): number {
    const due = [...this.#pending].filter((entry) => match(entry.ms));
    for (const entry of due) entry.resolve();
    return due.length;
  }
}

/** 手动切换的窗口可见性。 */
export class ManualVisibility implements Visibility {
  #hidden = false;
  readonly #listeners = new Set<() => void>();

  hidden(): boolean {
    return this.#hidden;
  }

  subscribe(listener: () => void): () => void {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  }

  set(hidden: boolean): void {
    this.#hidden = hidden;
    for (const listener of [...this.#listeners]) listener();
  }
}
