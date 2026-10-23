import {
  initialSessionState,
  reduceSession,
  type SessionState,
} from '@ello/client';
import type { SessionEvent, SessionSnapshot } from '@ello/protocol';

// 协议 fixtures（api/fixtures/v1）：Server 侧测试生成，TS 侧只读。
const methods = import.meta.glob<{
  request: unknown;
  response: { result: unknown };
}>('../../../../../api/fixtures/v1/methods/*.json', {
  eager: true,
  import: 'default',
});
const streams = import.meta.glob<string>(
  '../../../../../api/fixtures/v1/streams/*.jsonl',
  {
    eager: true,
    query: '?raw',
    import: 'default',
  },
);

/** 一个方法的 fixture 响应结果。 */
export function methodResult<T = unknown>(method: string): T {
  const entry = Object.entries(methods).find(([path]) =>
    path.endsWith(`/${method}.json`),
  );
  if (!entry) throw new Error(`no fixture for ${method}`);
  return entry[1].response.result as T;
}

/** 录制的通知序列：第一帧是订阅快照，其余是 session.event。 */
export function streamFrames(name: string): unknown[] {
  const entry = Object.entries(streams).find(([path]) =>
    path.endsWith(`/${name}.jsonl`),
  );
  if (!entry) throw new Error(`no stream ${name}`);
  return entry[1]
    .trim()
    .split('\n')
    .map((line) => JSON.parse(line) as unknown);
}

/** 录制序列经 reducer 得到的会话状态；不 mock reducer。 */
export function streamState(
  name: string,
  upTo = Number.POSITIVE_INFINITY,
): SessionState {
  const [first, ...rest] = streamFrames(name) as [
    { result: SessionSnapshot },
    ...{ method?: string; params: SessionEvent }[],
  ];
  let state = initialSessionState(first.result, {
    epoch: 1,
    resync: null,
    at: 0,
  });
  rest.slice(0, upTo).forEach((frame, index) => {
    if (frame.method !== 'session.event') return;
    state = reduceSession(state, {
      type: 'event',
      event: frame.params,
      at: 1000 * (index + 1),
    });
  });
  return state;
}
