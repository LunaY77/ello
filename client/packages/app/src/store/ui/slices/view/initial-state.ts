/** 视图记忆：展开状态与滚动位置，切回会话时恢复。 */
export interface UiViewState {
  /** key `${sessionId}/${stepKey}`：思考、工具行、工具组、事件输入的用户展开状态。 */
  expanded: Record<string, boolean>;
  /** key 是会话 ID。 */
  scroll: Record<string, number>;
}

export const initialViewState: UiViewState = { expanded: {}, scroll: {} };
