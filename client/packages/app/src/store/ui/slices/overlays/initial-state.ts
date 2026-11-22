export type Dialog = 'settings' | 'shortcuts' | null;

/** 浮层：当前打开的对话框。 */
export interface UiOverlaysState {
  dialog: Dialog;
}

export const initialOverlaysState: UiOverlaysState = {
  dialog: null,
};
