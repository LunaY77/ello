import type { UiStore } from '../../store';

import type { Dialog, SettingsTab } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class UiOverlaysActionImpl {
  readonly #set: StoreSetter<UiStore>;

  constructor(set: StoreSetter<UiStore>) {
    this.#set = set;
  }

  openDialog = (dialog: Dialog): void => {
    this.#set({ dialog });
  };

  setDrawer = (drawer: boolean): void => {
    this.#set({ drawer });
  };

  /** 收起所有会盖住主区的浮层（对话框、窄屏抽屉）：程序跳转前先调用，免得跳过去却看不见。 */
  closeOverlays = (): void => {
    this.#set({ dialog: null, drawer: false });
  };

  /** 打开设置，停在指定的一页。 */
  openSettings = (tab: SettingsTab): void => {
    this.#set({ dialog: 'settings', settingsTab: tab });
  };

  setSettingsTab = (settingsTab: SettingsTab): void => {
    this.#set({ settingsTab });
  };
}

export type UiOverlaysAction = Pick<
  UiOverlaysActionImpl,
  keyof UiOverlaysActionImpl
>;

export const createOverlaysSlice = (set: StoreSetter<UiStore>) =>
  new UiOverlaysActionImpl(set);
