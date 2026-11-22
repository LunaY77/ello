import { invoke } from '@tauri-apps/api/core';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { describeError } from './errors';
import { exportSave } from './tauri';

vi.mock('@tauri-apps/api/core', () => ({ invoke: vi.fn() }));

describe('exportSave', () => {
  beforeEach(() => {
    vi.mocked(invoke).mockReset();
  });

  it('返回写入的路径', async () => {
    vi.mocked(invoke).mockResolvedValue('/tmp/a.md');
    await expect(exportSave('a.md', 'x')).resolves.toBe('/tmp/a.md');
    expect(invoke).toHaveBeenCalledWith('export_save', {
      name: 'a.md',
      content: 'x',
    });
  });

  it('命令以 { message } 失败时，界面拿到那条 message', async () => {
    vi.mocked(invoke).mockRejectedValue({ message: '无法写入 /x：权限不足' });
    const error = await exportSave('a.md', 'x').catch((e: unknown) => e);
    expect(error).toBeInstanceOf(Error);
    expect(describeError(error).text).toBe('无法写入 /x：权限不足');
  });

  it('字符串失败原因也原样保留', async () => {
    vi.mocked(invoke).mockRejectedValue('出错了');
    const error = await exportSave('a.md', 'x').catch((e: unknown) => e);
    expect(describeError(error).text).toBe('出错了');
  });
});
