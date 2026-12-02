export type Dialog =
  | 'settings'
  | 'shortcuts'
  | 'palette'
  | 'new-bot'
  | 'add-project'
  | 'new-workflow'
  | 'usage'
  | null;

/** 设置对话框的页签。 */
export const SETTINGS_TABS = [
  'general',
  'appearance',
  'search',
  'engines',
  'connections',
  'status',
  'agents',
  'models',
  'notifications',
] as const;
export type SettingsTab = (typeof SETTINGS_TABS)[number];

/** 跨面板的浏览器跳转或批注编辑定位请求（由左侧批注 Popover 触发，由右侧 WorkspacePanel / BrowserTab 消费）。 */
export type BrowserNavRequest =
  | { kind: 'navigate'; url: string; nonce: number }
  | { kind: 'focus-comment'; url: string; commentId: string; nonce: number };

/** 浮层：当前打开的对话框、窄屏的会话抽屉、设置页签，以及原生 Electron 浏览器遮罩计数与跨面板跳转请求。 */
export interface UiOverlaysState {
  dialog: Dialog;
  /** 窄屏下的会话抽屉（侧栏）开着。 */
  drawer: boolean;
  settingsTab: SettingsTab;
  /** 全窗遮罩（如图片 Lightbox）引用计数；`> 0` 时原生 `WebContentsView` 自动隐藏避让。 */
  nativeBrowserOccludedCount: number;
  /** 待右侧内嵌浏览器消费的站点跳转或批注编辑定位请求。 */
  browserNavRequest: BrowserNavRequest | null;
}

export const initialOverlaysState: UiOverlaysState = {
  dialog: null,
  drawer: false,
  settingsTab: 'general',
  nativeBrowserOccludedCount: 0,
  browserNavRequest: null,
};
