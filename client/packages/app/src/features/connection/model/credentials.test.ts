// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  desktopCredentials,
  LocalAddressError,
  resolveCredential,
} from './credentials';

import type { ElloDesktopBridge } from '@/lib/desktop';

describe('desktopCredentials (zero plaintext token in renderer)', () => {
  const proxyHasTokenMock = vi.fn<ElloDesktopBridge['proxyHasToken']>(() =>
    Promise.resolve(true),
  );
  const saveRemoteTokenMock = vi.fn<ElloDesktopBridge['saveRemoteToken']>(() =>
    Promise.resolve({ ok: true as const }),
  );

  beforeEach(() => {
    proxyHasTokenMock.mockReset();
    proxyHasTokenMock.mockResolvedValue(true);
    saveRemoteTokenMock.mockReset();
    saveRemoteTokenMock.mockResolvedValue({ ok: true as const });
    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      proxyHasToken: proxyHasTokenMock,
      saveRemoteToken: saveRemoteTokenMock,
    } as unknown as ElloDesktopBridge;
  });

  afterEach(() => {
    delete window.elloDesktop;
  });

  it('uses host proxy boolean check for loopback local connections and never exposes plaintext token', async () => {
    expect(desktopCredentials.managedByHostProxy).toBe(true);
    await expect(
      resolveCredential(desktopCredentials, {
        source: 'local',
        baseUrl: 'http://localhost:9000',
      }),
    ).resolves.toEqual({ kind: 'proxy' });
    expect(proxyHasTokenMock).toHaveBeenCalledWith('local');

    // load() 恒不向渲染器返回明文 Token
    await expect(
      desktopCredentials.load({
        source: 'local',
        baseUrl: 'http://localhost:9000',
      }),
    ).resolves.toBeNull();
    await expect(
      desktopCredentials.load({
        source: 'manual',
        baseUrl: 'https://remote.example',
      }),
    ).resolves.toBeNull();
  });

  it('returns missing when main process reports no token stored', async () => {
    proxyHasTokenMock.mockResolvedValueOnce(false);
    await expect(
      resolveCredential(desktopCredentials, {
        source: 'manual',
        baseUrl: 'https://remote.example',
      }),
    ).resolves.toEqual({ kind: 'missing' });
    expect(proxyHasTokenMock).toHaveBeenCalledWith('manual');
  });

  it.each([
    'https://remote.example',
    'http://192.168.1.5:8765',
    'http://127.0.0.1.evil.example',
    'http://localhost@evil.example',
  ])('refuses local proxy check for non-loopback %s', async (baseUrl) => {
    await expect(
      resolveCredential(desktopCredentials, { source: 'local', baseUrl }),
    ).rejects.toThrow(LocalAddressError);
    await expect(
      desktopCredentials.load({ source: 'local', baseUrl }),
    ).rejects.toThrow(LocalAddressError);
    expect(proxyHasTokenMock).not.toHaveBeenCalled();
  });
});
