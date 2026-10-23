import { beforeEach, describe, expect, it, vi } from 'vitest';

import { PREFS_KEY } from './store';

/** 每个用例重新加载模块，模拟 App 重启后从 localStorage 恢复。 */
async function freshStore() {
  vi.resetModules();
  const module = await import('./store');
  await module.usePrefsStore.persist.rehydrate();
  return module.usePrefsStore;
}

beforeEach(() => localStorage.clear());

describe('prefs store', () => {
  it('persists theme and sidebar width across restarts', async () => {
    const first = await freshStore();
    first.getState().setTheme('dark');
    first.getState().setSidebarWidth(320);
    const second = await freshStore();
    expect(second.getState().theme).toBe('dark');
    expect(second.getState().sidebar.width).toBe(320);
  });

  it('clamps sidebar width and font size', async () => {
    const store = await freshStore();
    store.getState().setSidebarWidth(219);
    expect(store.getState().sidebar.width).toBe(220);
    store.getState().setSidebarWidth(401);
    expect(store.getState().sidebar.width).toBe(400);
    store.getState().setFontSize(11);
    expect(store.getState().fontSize).toBe(12);
    store.getState().setFontSize(19);
    expect(store.getState().fontSize).toBe(18);
  });

  it('keeps at most 20 recent sessions, newest first, without duplicates', async () => {
    const store = await freshStore();
    for (let index = 0; index < 25; index++)
      store.getState().visit('local', `s${index}`);
    store.getState().visit('local', 's10');
    const recent = store.getState().recentSessions;
    expect(recent).toHaveLength(20);
    expect(recent[0]!.sessionId).toBe('s10');
    expect(recent.filter((item) => item.sessionId === 's10')).toHaveLength(1);
  });

  it('falls back to defaults for another version or corrupt data', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({ version: 2, state: { theme: 'dark' } }),
    );
    expect((await freshStore()).getState().theme).toBe('system');
    localStorage.setItem(PREFS_KEY, '{not json');
    expect((await freshStore()).getState().theme).toBe('system');
  });

  it('sanitizes out-of-range persisted values', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 1,
        state: { theme: 'neon', fontSize: 40, sidebar: { width: 10 } },
      }),
    );
    const store = await freshStore();
    expect(store.getState().theme).toBe('system');
    expect(store.getState().fontSize).toBe(18);
    expect(store.getState().sidebar.width).toBe(220);
  });
});
