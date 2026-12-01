export const SIDEBAR_WIDTH = { min: 200, max: 420, default: 252 } as const;
export const RIGHT_PANEL_WIDTH = { min: 320, max: 820, default: 440 } as const;

/** 布局：左侧栏与右侧辅助栏的宽度、收起与最大化状态。 */
export interface PrefsLayoutState {
  /** width 以 14px 根字号为基准，200..420。 */
  sidebar: { collapsed: boolean; width: number };
  /** 右侧辅助栏：width 320..820。 */
  rightPanel: { open: boolean; maximized: boolean; width: number };
}

export const initialLayoutState: PrefsLayoutState = {
  sidebar: { collapsed: false, width: SIDEBAR_WIDTH.default },
  rightPanel: {
    open: true,
    maximized: false,
    width: RIGHT_PANEL_WIDTH.default,
  },
};
