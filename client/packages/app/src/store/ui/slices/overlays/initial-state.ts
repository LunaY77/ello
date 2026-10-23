export type Dialog = 'settings' | 'shortcuts' | null;

/** 浮层：命令面板、对话框与 esc 防误触。 */
export interface UiOverlaysState {
  palette: {
    open: boolean;
    returnFocus: HTMLElement | null;
    initialPage: 'sessions' | null;
  };
  dialog: Dialog;
  /** 最近一次关闭浮层的时刻：之后 300ms 内的 esc 不中断运行。 */
  dismissedAt: number;
}

export const initialOverlaysState: UiOverlaysState = {
  palette: { open: false, returnFocus: null, initialPage: null },
  dialog: null,
  dismissedAt: 0,
};
