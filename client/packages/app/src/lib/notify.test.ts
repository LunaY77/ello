// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';

import { systemNotificationSink, windowInForeground } from './notify';

afterEach(() => vi.unstubAllGlobals());

class FakeNotification {
  static permission: NotificationPermission = 'default';
  static requestPermission = vi.fn(() => {
    FakeNotification.permission = 'granted';
    return Promise.resolve(FakeNotification.permission);
  });
  static created: FakeNotification[] = [];
  onclick: (() => void) | null = null;
  close = vi.fn();
  constructor(
    public title: string,
    public options: { body: string; tag: string },
  ) {
    FakeNotification.created.push(this);
  }
}

describe('browser notification sink', () => {
  it('reads and requests the permission, shows, and a click focuses the window and calls back', async () => {
    vi.stubGlobal('Notification', FakeNotification);
    const focus = vi.spyOn(window, 'focus').mockImplementation(() => {});
    const sink = systemNotificationSink();
    expect(await sink.permission()).toBe('default');
    expect(await sink.request()).toBe('granted');

    const clicked = vi.fn();
    await sink.show({ title: 'Ello', body: '内容', tag: 't' }, clicked);
    const created = FakeNotification.created.at(-1);
    if (!created) throw new Error('missing notification');
    expect(created.title).toBe('Ello');
    expect(created.options).toEqual({ body: '内容', tag: 't' });
    created.onclick?.();
    expect(focus).toHaveBeenCalled();
    expect(clicked).toHaveBeenCalledTimes(1);
  });

  it('reports unsupported without the Notification API', async () => {
    vi.stubGlobal('Notification', undefined);
    expect(await systemNotificationSink().permission()).toBe('unsupported');
  });
});

describe('desktop notification sink', () => {
  async function load() {
    vi.resetModules();
    const handlers: { click?: (id: number) => void } = {};
    const sent: number[] = [];
    vi.doMock('./platform', () => ({ isDesktop: () => true }));
    vi.doMock('./desktop', () => ({
      desktopNotificationRequest: () => Promise.resolve(true),
      desktopOnNotificationClick: (cb: (id: number) => void) => {
        handlers.click = cb;
        return Promise.resolve(() => undefined);
      },
      desktopNotify: (id: number) => {
        sent.push(id);
        return Promise.resolve();
      },
    }));
    const mod = await import('./notify');
    return { sink: mod.systemNotificationSink(), handlers, sent };
  }

  it('cannot confirm the system permission, so it never says granted', async () => {
    const { sink } = await load();
    expect(await sink.permission()).toBe('unknown');
    expect(await sink.request()).toBe('unknown');
  });

  it('calls back only the clicked notification, by its id, and ignores window focus', async () => {
    const { sink, handlers, sent } = await load();
    const first = vi.fn();
    const second = vi.fn();
    await sink.show({ title: 'a', body: '1', tag: 'a' }, first);
    await sink.show({ title: 'b', body: '2', tag: 'b' }, second);
    window.dispatchEvent(new Event('focus'));
    expect(first).not.toHaveBeenCalled();
    expect(second).not.toHaveBeenCalled();
    const secondId = sent[1];
    if (secondId === undefined) throw new Error('missing sent[1]');
    handlers.click?.(secondId);
    expect(second).toHaveBeenCalledTimes(1);
    expect(first).not.toHaveBeenCalled();
    handlers.click?.(secondId);
    expect(second).toHaveBeenCalledTimes(1);
    handlers.click?.(999);
    expect(first).not.toHaveBeenCalled();
  });
});

describe('windowInForeground', () => {
  it('needs the page visible and focused', () => {
    const focus = vi.spyOn(document, 'hasFocus');
    const visibility = vi.spyOn(document, 'visibilityState', 'get');
    visibility.mockReturnValue('visible');
    focus.mockReturnValue(true);
    expect(windowInForeground()).toBe(true);
    focus.mockReturnValue(false);
    expect(windowInForeground()).toBe(false);
    focus.mockReturnValue(true);
    visibility.mockReturnValue('hidden');
    expect(windowInForeground()).toBe(false);
    vi.restoreAllMocks();
  });
});
