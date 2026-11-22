import { invoke } from '@tauri-apps/api/core';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { describeError } from './errors';
import { loadRemoteToken, readLocalToken, saveRemoteToken } from './tauri';

vi.mock('@tauri-apps/api/core', () => ({ invoke: vi.fn() }));

describe('Tauri 命令', () => {
  beforeEach(() => {
    vi.mocked(invoke).mockReset();
  });

  it('本机 token 的命令不带任何参数', async () => {
    vi.mocked(invoke).mockResolvedValue('tok');
    await expect(readLocalToken()).resolves.toBe('tok');
    expect(invoke).toHaveBeenCalledWith('local_token', undefined);
  });

  it('保存远端 token 只传 token', async () => {
    vi.mocked(invoke).mockResolvedValue(undefined);
    await saveRemoteToken('abc');
    expect(invoke).toHaveBeenCalledWith('remote_token_save', { token: 'abc' });
  });

  it('命令以 { message } 失败时，界面拿到那条 message', async () => {
    vi.mocked(invoke).mockRejectedValue({ message: '读不到 /x/run/api.token' });
    const error = await readLocalToken().catch((e: unknown) => e);
    expect(error).toBeInstanceOf(Error);
    expect(describeError(error).text).toBe('读不到 /x/run/api.token');
  });

  it('字符串失败原因也原样保留', async () => {
    vi.mocked(invoke).mockRejectedValue('出错了');
    const error = await loadRemoteToken().catch((e: unknown) => e);
    expect(describeError(error).text).toBe('出错了');
  });
});
