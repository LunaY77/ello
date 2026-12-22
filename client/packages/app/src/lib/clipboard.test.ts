import { afterEach, describe, expect, it, vi } from 'vitest';

const { toastMock, toastErrorMock } = vi.hoisted(() => ({
  toastMock: vi.fn(),
  toastErrorMock: vi.fn(),
}));

vi.mock('sonner', () => ({
  toast: Object.assign(toastMock, { error: toastErrorMock }),
}));

import { copyText } from './clipboard';

const CJK_RE = /[\u4e00-\u9fff]/;

describe('copyText', () => {
  const originalNavigator = globalThis.navigator;

  afterEach(() => {
    vi.clearAllMocks();
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: originalNavigator,
    });
  });

  it('shows localized copied toast on success in zh-CN and en', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: { clipboard: { writeText } },
    });

    await copyText('hello');
    expect(writeText).toHaveBeenCalledWith('hello');
    expect(toastMock).toHaveBeenLastCalledWith('已复制');

    await copyText('world', 'en');
    expect(writeText).toHaveBeenLastCalledWith('world');
    expect(toastMock).toHaveBeenLastCalledWith('Copied');
    expect(String(toastMock.mock.calls.at(-1)?.[0])).not.toMatch(CJK_RE);
  });

  it('shows localized error toast when clipboard access fails', async () => {
    const writeText = vi.fn().mockRejectedValue(new Error('denied'));
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: { clipboard: { writeText } },
    });

    await copyText('secret', 'zh-CN');
    expect(toastErrorMock).toHaveBeenLastCalledWith('无法访问剪贴板');

    await copyText('secret', 'en');
    expect(toastErrorMock).toHaveBeenLastCalledWith(
      'Unable to access clipboard',
    );
    expect(String(toastErrorMock.mock.calls.at(-1)?.[0])).not.toMatch(CJK_RE);
  });
});
