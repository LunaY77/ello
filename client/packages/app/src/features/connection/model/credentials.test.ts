import { invoke } from '@tauri-apps/api/core';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { desktopCredentials, LocalAddressError } from './credentials';

vi.mock('@tauri-apps/api/core', () => ({ invoke: vi.fn() }));

describe('desktopCredentials', () => {
  beforeEach(() => {
    vi.mocked(invoke).mockReset();
    vi.mocked(invoke).mockResolvedValue('local-secret');
  });

  it('reads the local token only for a loopback address', async () => {
    await expect(
      desktopCredentials.load({
        source: 'local',
        baseUrl: 'http://localhost:9000',
      }),
    ).resolves.toBe('local-secret');
    expect(invoke).toHaveBeenCalledWith('local_token', undefined);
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
    expect(invoke).not.toHaveBeenCalled();
  });
});
