/** 视图记忆：展开状态与滚动位置，切回会话时恢复。 */
export interface UiViewState {
  /** key `${sessionId}/${blockKey}`：思考块、工具行、工具组的用户展开状态。 */
  expanded: Record<string, boolean>;
  /** key `${connectionId}/${sessionId}`。 */
  scroll: Record<string, number>;
}

export const initialViewState: UiViewState = { expanded: {}, scroll: {} };
