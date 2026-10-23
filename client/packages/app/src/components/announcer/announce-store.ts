import { create } from 'zustand';

export const useAnnounceStore = create<{ message: string; id: number }>()(
  () => ({ message: '', id: 0 }),
);

/** 全局状态区播报一次：运行完成、失败、中断、连接断开与恢复、删除、分叉与回退。流式内容不播报。 */
export function announce(message: string): void {
  useAnnounceStore.setState((state) => ({ message, id: state.id + 1 }));
}
