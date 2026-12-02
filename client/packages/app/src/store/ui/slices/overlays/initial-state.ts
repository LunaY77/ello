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

/** 浮层：当前打开的对话框、窄屏的会话抽屉，以及设置对话框停在哪一页。 */
export interface UiOverlaysState {
  dialog: Dialog;
  /** 窄屏下的会话抽屉（侧栏）开着。 */
  drawer: boolean;
  settingsTab: SettingsTab;
}

export const initialOverlaysState: UiOverlaysState = {
  dialog: null,
  drawer: false,
  settingsTab: 'general',
};
