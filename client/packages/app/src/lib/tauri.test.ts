import { invoke } from '@tauri-apps/api/core';
import { listen } from '@tauri-apps/api/event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { describeError } from './errors';
import { isDesktop } from './platform';
import {
  createProxyFetch,
  hasDesktopToken,
  loadRemoteToken,
  readLocalToken,
  saveRemoteToken,
  tauriLog,
} from './tauri';

vi.mock('@tauri-apps/api/core', () => ({ invoke: vi.fn() }));
vi.mock('@tauri-apps/api/event', () => ({ listen: vi.fn() }));
vi.mock('./platform', () => ({ isDesktop: vi.fn(() => false) }));

describe('Tauri 命令', () => {
  beforeEach(() => {
    vi.mocked(invoke).mockReset();
    vi.mocked(listen).mockReset();
    vi.mocked(isDesktop).mockReturnValue(false);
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

  it('Web 模式下 tauriLog 安全空操作，桌面模式下桥接到 plugin:log|log', async () => {
    await tauriLog('info', 'web-ignored', { count: 1 });
    expect(invoke).not.toHaveBeenCalled();

    vi.mocked(isDesktop).mockReturnValue(true);
    vi.mocked(invoke).mockResolvedValue(undefined);
    await tauriLog('warn', 'sse decode failed', { line: 42 });
    expect(invoke).toHaveBeenCalledWith('plugin:log|log', {
      level: 4,
      message: 'sse decode failed',
      keyValues: { line: '42' },
    });
  });

  it('hasDesktopToken 查询桌面端是否持有 token 而不暴露明文', async () => {
    vi.mocked(invoke).mockResolvedValue(true);
    await expect(hasDesktopToken('local')).resolves.toBe(true);
    expect(invoke).toHaveBeenCalledWith('proxy_has_token', {
      source: 'local',
    });
  });

  it('createProxyFetch 通过 proxy_http 转发 HTTP 请求并剥离 Authorization 头', async () => {
    vi.mocked(invoke).mockResolvedValue({
      status: 200,
      headers: [['content-type', 'application/json']],
      bodyBase64: btoa('{"ok":true}'),
    });

    const proxyFetch = createProxyFetch({
      source: 'local',
      baseUrl: 'http://127.0.0.1:8765',
    });
    const res = await proxyFetch('http://127.0.0.1:8765/v1/health', {
      headers: { Authorization: 'Bearer leaked', Accept: 'application/json' },
    });

    expect(res.status).toBe(200);
    await expect(res.json()).resolves.toEqual({ ok: true });
    expect(invoke).toHaveBeenCalledWith('proxy_http', {
      request: {
        source: 'local',
        baseUrl: 'http://127.0.0.1:8765',
        method: 'GET',
        path: '/v1/health',
        headers: { accept: 'application/json' },
        body: undefined,
        timeoutMs: undefined,
        ephemeralToken: undefined,
      },
    });
  });

  it('createProxyFetch 通过 proxy_sse_start 与事件推送流式读取 SSE', async () => {
    let listener:
      | ((event: { payload: { type: string; chunkBase64?: string } }) => void)
      | undefined;
    const unlisten = vi.fn();
    vi.mocked(listen).mockImplementation((_event, cb) => {
      listener = cb as typeof listener;
      return Promise.resolve(unlisten);
    });
    vi.mocked(invoke).mockImplementation((cmd) => {
      if (cmd === 'proxy_sse_start') {
        return Promise.resolve({
          streamId: 'stream-1',
          status: 200,
          headers: [['content-type', 'text/event-stream']],
          bodyBase64: null,
        });
      }
      return Promise.resolve(undefined);
    });

    const proxyFetch = createProxyFetch({
      source: 'manual',
      baseUrl: 'https://ello.example.com/api',
    });
    const res = await proxyFetch(
      'https://ello.example.com/api/v1/sessions/s1/stream',
      { headers: { Accept: 'text/event-stream' } },
    );

    expect(res.status).toBe(200);
    if (!res.body) throw new Error('expected response body');
    const reader = res.body.getReader();
    await Promise.resolve();
    listener?.({
      payload: { type: 'data', chunkBase64: btoa('event: end\ndata: {}\n\n') },
    });
    listener?.({ payload: { type: 'end' } });

    const first = await reader.read();
    expect(new TextDecoder().decode(first.value)).toBe(
      'event: end\ndata: {}\n\n',
    );
    const done = await reader.read();
    expect(done.done).toBe(true);
    expect(unlisten).toHaveBeenCalled();
  });
});
