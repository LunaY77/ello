import type { Connector } from '@ello/client';

import { daemonClose, daemonConnect, daemonSend } from '@/lib/tauri';

/**
 * 经 Tauri 主进程转发的本机 daemon 连接。首次连接与用户重试（reason 不是 "auto"）时，socket 不可用则
 * 先启动 daemon；自动重连只尝试连接。
 */
export const tauriConnector: Connector = async (reason, handlers, signal) => {
  let id: string | null = null;
  let closed = false;
  // 帧可能在 daemon_connect 返回连接 ID 之前到达：先缓冲，交出 transport 后再投递。
  let ready = false;
  const early: (() => void)[] = [];
  const deliver = (run: () => void) => (ready ? run() : early.push(run));
  const connectionId = await daemonConnect(reason !== 'auto', (event) => {
    if (closed) return;
    if (event.type === 'frame') deliver(() => handlers.onFrame(event.data));
    else {
      closed = true;
      deliver(() => handlers.onClose(event.code, event.reason));
    }
  });
  id = connectionId;
  if (signal.aborted) {
    closed = true;
    await daemonClose(connectionId).catch(() => undefined);
    throw signal.reason;
  }
  // 下一个宏任务再投递：调用方（ElloClient）的 await 先恢复并接过 transport。
  setTimeout(() => {
    ready = true;
    for (const run of early.splice(0)) run();
  }, 0);
  // 各次 invoke 在主进程中可能并发执行：串成一条链，保证帧按 send 的顺序写出。
  let writes: Promise<void> = Promise.resolve();
  return {
    send: (frame) => {
      if (closed || id === null) return;
      const target = id;
      // 写失败等同连接结束：读任务会随之发出 closed 事件。
      writes = writes
        .then(() => daemonSend(target, frame))
        .catch(() => undefined);
    },
    close: () => {
      if (closed || id === null) return;
      closed = true;
      void daemonClose(id).catch(() => undefined);
    },
  };
};
