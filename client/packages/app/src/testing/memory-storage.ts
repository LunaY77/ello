/**
 * Node 单测专用轻量内存 `Storage` 替身（零 jsdom / DOM 依赖）：
 * 同时挂载到 `globalThis.localStorage` 与 `globalThis.window.localStorage`，
 * 并在 `restore()` 时完整还原原始属性描述符，避免跨用例污染。
 */
export interface MemoryStorageHarness {
  storage: Storage;
  restore: () => void;
}

export function installMemoryStorage(): MemoryStorageHarness {
  const data = new Map<string, string>();
  const storage: Storage = {
    get length() {
      return data.size;
    },
    clear: () => {
      data.clear();
    },
    getItem: (key: string) => data.get(key) ?? null,
    key: (index: number) => Array.from(data.keys())[index] ?? null,
    removeItem: (key: string) => {
      data.delete(key);
    },
    setItem: (key: string, value: string) => {
      data.set(key, value);
    },
  };
  const origLocalStorage = Object.getOwnPropertyDescriptor(
    globalThis,
    'localStorage',
  );
  const origWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');
  Object.defineProperty(globalThis, 'localStorage', {
    value: storage,
    configurable: true,
    writable: true,
  });
  Object.defineProperty(globalThis, 'window', {
    value: { localStorage: storage },
    configurable: true,
    writable: true,
  });

  return {
    storage,
    restore: () => {
      data.clear();
      if (origLocalStorage) {
        Object.defineProperty(globalThis, 'localStorage', origLocalStorage);
      } else {
        delete (globalThis as Record<string, unknown>).localStorage;
      }
      if (origWindow) {
        Object.defineProperty(globalThis, 'window', origWindow);
      } else {
        delete (globalThis as Record<string, unknown>).window;
      }
    },
  };
}
