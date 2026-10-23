import { create } from 'zustand';

export interface ConfirmOptions {
  title: string;
  body: string;
  confirmLabel: string;
  /** 确认按钮用 destructive 样式（删除）。 */
  destructive?: boolean;
}

interface ConfirmState {
  request: (ConfirmOptions & { resolve(value: boolean): void }) | null;
}

export const useConfirmStore = create<ConfirmState>()(() => ({
  request: null,
}));

/** 打开确认对话框；确认为 true，取消或关闭为 false。同一时刻只有一个，新的请求以 false 结束旧的。 */
export function confirm(options: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    useConfirmStore.getState().request?.resolve(false);
    useConfirmStore.setState({ request: { ...options, resolve } });
  });
}
