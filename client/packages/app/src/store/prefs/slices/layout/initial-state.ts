export const SIDEBAR_WIDTH = { min: 220, max: 400, default: 280 } as const;

/** 布局：侧栏与执行目录组的折叠状态。 */
export interface PrefsLayoutState {
  /** width 以 14px 根字号为基准，220..400。 */
  sidebar: { collapsed: boolean; width: number };
  /** key `${connectionId}\n${cwd}`。 */
  collapsedGroups: Record<string, true>;
}

export const initialLayoutState: PrefsLayoutState = {
  sidebar: { collapsed: false, width: SIDEBAR_WIDTH.default },
  collapsedGroups: {},
};

export function groupKey(connectionId: string, cwd: string): string {
  return `${connectionId}\n${cwd}`;
}
