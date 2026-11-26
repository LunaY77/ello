import type { UiStore } from '../../store';

import type { Dialog, SettingsTab } from './initial-state';

import type { SliceCreator } from '@/store/types';

export interface UiOverlaysAction {
  openDialog: (dialog: Dialog) => void;
  setDrawer: (drawer: boolean) => void;
  /** 收起所有会盖住主区的浮层（对话框、窄屏抽屉）：程序跳转前先调用，免得跳过去却看不见。 */
  closeOverlays: () => void;
  /** 打开设置，停在指定的一页。 */
  openSettings: (tab: SettingsTab) => void;
  setSettingsTab: (settingsTab: SettingsTab) => void;
}

export const createOverlaysSlice: SliceCreator<UiStore, UiOverlaysAction> = (
  set,
) => ({
  openDialog: (dialog) => {
    set({ dialog });
  },
  setDrawer: (drawer) => {
    set({ drawer });
  },
  closeOverlays: () => {
    set({ dialog: null, drawer: false });
  },
  openSettings: (tab) => {
    set({ dialog: 'settings', settingsTab: tab });
  },
  setSettingsTab: (settingsTab) => {
    set({ settingsTab });
  },
});
