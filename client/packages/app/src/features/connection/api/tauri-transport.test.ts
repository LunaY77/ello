import { clearMocks, mockIPC } from '@tauri-apps/api/mocks';
import { afterEach, describe, expect, it } from 'vitest';

import { tauriConnector } from './tauri-transport';

interface ChannelArg {
  id: number;
}

/** 按 Tauri 的 Channel 协议向 webview 推一条消息（`index` 保证顺序）。 */
function pusher(channel: ChannelArg) {
  let index = 0;
  return (message: unknown) => {
    const run = (
      window as unknown as {
        __TAURI_INTERNALS__: { runCallback(id: number, data: unknown): void };
      }
    ).__TAURI_INTERNALS__.runCallback;
    run(channel.id, { message, index: index++ });
  };
}

const handlers = () => ({
  frames: [] as string[],
  closed: [] as [number | null, string][],
});

afterEach(() => clearMocks());

describe('tauriConnector', () => {
  it('starts the daemon except on automatic reconnects and keeps the bridge error code', async () => {
    const starts: boolean[] = [];
    mockIPC((cmd, args) => {
      if (cmd !== 'daemon_connect') return undefined;
      const { start } = args as { start: boolean };
      starts.push(start);
      if (!start) throw { kind: 'daemon_not_running' };
      return 'c1';
    });
    const seen = handlers();
    const on = {
      onFrame: (f: string) => seen.frames.push(f),
      onClose: () => undefined,
    };
    await tauriConnector('initial', on, new AbortController().signal);
    await tauriConnector('user', on, new AbortController().signal);
    const error = await tauriConnector(
      'auto',
      on,
      new AbortController().signal,
    ).catch((e: unknown) => e);
    expect(starts).toEqual([true, true, false]);
    expect(error).toMatchObject({ code: 'daemon_not_running' });
  });

  it('delivers frames that arrive before connect returns, then in order', async () => {
    let push: ((message: unknown) => void) | null = null;
    mockIPC((cmd, args) => {
      if (cmd !== 'daemon_connect') return undefined;
      push = pusher((args as { events: ChannelArg }).events);
      push({ type: 'frame', data: 'early' });
      return 'c1';
    });
    const seen = handlers();
    await tauriConnector(
      'initial',
      {
        onFrame: (frame) => seen.frames.push(frame),
        onClose: (code, reason) => seen.closed.push([code, reason]),
      },
      new AbortController().signal,
    );
    expect(seen.frames).toEqual([]);
    await new Promise((done) => setTimeout(done, 0));
    expect(seen.frames).toEqual(['early']);
    push!({ type: 'frame', data: 'second' });
    push!({ type: 'closed', code: 1001, reason: 'bye' });
    push!({ type: 'frame', data: 'after close' });
    expect(seen.frames).toEqual(['early', 'second']);
    expect(seen.closed).toEqual([[1001, 'bye']]);
  });

  it('writes frames in send order through one chain', async () => {
    const sent: string[] = [];
    mockIPC(async (cmd, args) => {
      if (cmd === 'daemon_connect') return 'c1';
      if (cmd === 'daemon_send') {
        const { frame } = args as { connectionId: string; frame: string };
        // 后发的帧先完成也不会乱序：send 串成一条链。
        await new Promise((done) => setTimeout(done, frame === 'a' ? 20 : 0));
        sent.push(frame);
      }
      return undefined;
    });
    const transport = await tauriConnector(
      'initial',
      { onFrame: () => undefined, onClose: () => undefined },
      new AbortController().signal,
    );
    transport.send('a');
    transport.send('b');
    transport.send('c');
    await new Promise((done) => setTimeout(done, 60));
    expect(sent).toEqual(['a', 'b', 'c']);
  });
});
