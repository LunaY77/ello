export const SIDEBAR_WIDTH = { min: 220, max: 400, default: 280 } as const;

/** 布局：侧栏的宽度与收起状态。 */
export interface PrefsLayoutState {
  /** width 以 14px 根字号为基准，220..400。 */
  sidebar: { collapsed: boolean; width: number };
}

export const initialLayoutState: PrefsLayoutState = {
  sidebar: { collapsed: false, width: SIDEBAR_WIDTH.default },
};
