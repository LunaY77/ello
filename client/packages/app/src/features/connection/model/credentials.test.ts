import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { desktopCredentials, LocalAddressError } from './credentials';

import type { ElloDesktopBridge } from '@/lib/desktop';

describe('desktopCredentials', () => {
  const readLocalTokenMock = vi.fn(() => Promise.resolve('local-secret'));

  beforeEach(() => {
    readLocalTokenMock.mockReset();
    readLocalTokenMock.mockResolvedValue('local-secret');
    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      readLocalToken: readLocalTokenMock,
    } as unknown as ElloDesktopBridge;
  });

  afterEach(() => {
    delete window.elloDesktop;
  });

  it('reads the local token only for a loopback address', async () => {
    await expect(
      desktopCredentials.load({
        source: 'local',
        baseUrl: 'http://localhost:9000',
      }),
    ).resolves.toBe('local-secret');
    expect(readLocalTokenMock).toHaveBeenCalledTimes(1);
  });

  it.each([
    'https://remote.example',
    'http://192.168.1.5:8765',
    'http://127.0.0.1.evil.example',
    'http://localhost@evil.example',
  ])('does not read the local token for %s', async (baseUrl) => {
    await expect(
      desktopCredentials.load({ source: 'local', baseUrl }),
    ).rejects.toThrow(LocalAddressError);
    expect(readLocalTokenMock).not.toHaveBeenCalled();
  });
});
