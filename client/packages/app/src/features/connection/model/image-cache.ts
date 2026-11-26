import type { ApiClient } from '@/lib/api';

const MAX_IMAGES = 100;

/**
 * 有界 LRU 图片缓存：去重并发加载，并在淘汰或释放时自动 `revokeObjectURL`。
 */
export class ImageCache {
  readonly #api: ApiClient;
  readonly #signal: AbortSignal;
  readonly #maxSize: number;
  readonly #urls = new Map<string, string>();
  readonly #inflight = new Map<string, Promise<string>>();

  constructor(api: ApiClient, signal: AbortSignal, maxSize = MAX_IMAGES) {
    this.#api = api;
    this.#signal = signal;
    this.#maxSize = maxSize;
  }

  load(sessionId: string, seq: number, index: number): Promise<string> {
    const key = `${sessionId}:${seq}:${index}`;
    const cached = this.#urls.get(key);
    if (cached !== undefined) {
      // 刷新 LRU 位置。
      this.#urls.delete(key);
      this.#urls.set(key, cached);
      return Promise.resolve(cached);
    }
    const existing = this.#inflight.get(key);
    if (existing) return existing;

    const task = this.#api
      .image(sessionId, seq, index, this.#signal)
      .then((blob) => {
        const objectUrl = URL.createObjectURL(blob);
        if (this.#signal.aborted) {
          URL.revokeObjectURL(objectUrl);
          throw new DOMException('Aborted', 'AbortError');
        }
        this.#set(key, objectUrl);
        return objectUrl;
      })
      .finally(() => {
        this.#inflight.delete(key);
      });

    this.#inflight.set(key, task);
    return task;
  }

  clear(): void {
    if (typeof URL.revokeObjectURL === 'function') {
      for (const url of this.#urls.values()) {
        URL.revokeObjectURL(url);
      }
    }
    this.#urls.clear();
    this.#inflight.clear();
  }

  #set(key: string, url: string): void {
    if (this.#urls.has(key)) {
      this.#urls.delete(key);
    } else if (this.#urls.size >= this.#maxSize) {
      const oldest = this.#urls.keys().next().value;
      if (oldest !== undefined) {
        const evicted = this.#urls.get(oldest);
        this.#urls.delete(oldest);
        if (evicted && typeof URL.revokeObjectURL === 'function') {
          URL.revokeObjectURL(evicted);
        }
      }
    }
    this.#urls.set(key, url);
  }
}
