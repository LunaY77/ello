import { create } from 'zustand';

export const useAnnounceStore = create<{ message: string; id: number }>()(
  () => ({ message: '', id: 0 }),
);

/** 全局状态区播报一次：运行完成、失败、取消、被打断。 */
export function announce(message: string): void {
  useAnnounceStore.setState((state) => ({ message, id: state.id + 1 }));
}
