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
    const created = FakeNotification.created.at(-1)!;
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
