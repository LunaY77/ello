import type { ClientState, ElloClient } from '@ello/client';
import { useStore } from 'zustand';
import { useShallow } from 'zustand/react/shallow';
import { createStore } from 'zustand/vanilla';

interface ConnectionsState {
  /** key 为连接 ID（"local"、"remote:<name>"、"origin"）。 */
  views: Readonly<Record<string, ClientState>>;
}

// 不导出：数据只经 bindClient 从 client.getSnapshot() 流入。
const store = createStore<ConnectionsState>()(() => ({ views: {} }));

// 调用时才取 requestAnimationFrame（测试中可被 fake timer 替换）；没有时退回 16ms 定时器。
function frame(callback: () => void): number {
  return typeof requestAnimationFrame === 'function'
    ? requestAnimationFrame(callback)
    : (setTimeout(callback, 16) as unknown as number);
}

function cancelFrame(handle: number): void {
  if (typeof cancelAnimationFrame === 'function') cancelAnimationFrame(handle);
  else clearTimeout(handle);
}

/** 把一个 Client 的快照同步进 store：一帧内的多次通知只写一次最新快照；返回解绑函数（删除该连接的条目）。 */
export function bindClient(id: string, client: ElloClient): () => void {
  let pending: number | null = null;
  const write = () => {
    pending = null;
    const snapshot = client.getSnapshot();
    if (store.getState().views[id] !== snapshot)
      store.setState({ views: { ...store.getState().views, [id]: snapshot } });
  };
  write();
  const unsubscribe = client.subscribe(() => {
    if (pending === null) pending = frame(write);
  });
  return () => {
    unsubscribe();
    if (pending !== null) cancelFrame(pending);
    const { [id]: _, ...rest } = store.getState().views;
    store.setState({ views: rest });
  };
}

const EMPTY: ClientState | undefined = undefined;

/** 组件读取一个连接投影的唯一入口；selector 返回 ClientState 中的引用，不复制。 */
export function useConnectionView<T>(
  id: string,
  selector: (state: ClientState | undefined) => T,
): T {
  return useStore(
    store,
    useShallow((state) => selector(state.views[id] ?? EMPTY)),
  );
}

/** 跨连接的读取（侧栏连接行、命令面板的会话搜索）。 */
export function useConnections<T>(
  selector: (views: ConnectionsState['views']) => T,
): T {
  return useStore(
    store,
    useShallow((state) => selector(state.views)),
  );
}

/** 非 React 代码（命令宿主、测试）读取当前投影。 */
export function connectionView(id: string): ClientState | undefined {
  return store.getState().views[id];
}
