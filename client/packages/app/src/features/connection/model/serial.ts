/**
 * 同一个 key 的读取串行执行：上一次还在进行时再请求，只记下“还要再读一次”，结束后补读一次。
 * 这样同一资源的响应不会乱序覆盖，连续的变化也只多读一次。
 */
export class Serial {
  readonly #running = new Map<
    string,
    { again: boolean; done: Promise<void> }
  >();

  run(key: string, read: () => Promise<void>): Promise<void> {
    const current = this.#running.get(key);
    if (current) {
      current.again = true;
      return current.done;
    }
    const entry = { again: false, done: Promise.resolve() };
    const isAgain = () => entry.again;
    entry.done = (async () => {
      try {
        do {
          entry.again = false;
          await read();
        } while (isAgain());
      } finally {
        this.#running.delete(key);
      }
    })();
    this.#running.set(key, entry);
    return entry.done;
  }

  /** 正在进行的读取（测试用来等它们全部结束）。 */
  idle(): Promise<void> {
    return Promise.all(
      [...this.#running.values()].map((entry) => entry.done),
    ).then(() => (this.#running.size ? this.idle() : undefined));
  }
}
