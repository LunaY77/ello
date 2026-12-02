import type { UiStore } from '../../store';

import type { Dialog, SettingsTab } from './initial-state';

import type { SliceCreator } from '@/store/types';

let navRequestSeq = 0;

export interface UiOverlaysAction {
  openDialog: (dialog: Dialog) => void;
  setDrawer: (drawer: boolean) => void;
  /** 收起所有会盖住主区的浮层（对话框、窄屏抽屉）：程序跳转前先调用，免得跳过去却看不见。 */
  closeOverlays: () => void;
  /** 打开设置，停在指定的一页。 */
  openSettings: (tab: SettingsTab) => void;
  setSettingsTab: (settingsTab: SettingsTab) => void;
  /** 引用计数 +1：声明有全窗浮层需要隐藏原生 Electron `WebContentsView`。 */
  pushNativeBrowserOcclusion: () => void;
  /** 引用计数 -1：全窗浮层关闭或卸载后恢复原生 `WebContentsView`。 */
  popNativeBrowserOcclusion: () => void;
  /** 请求右侧内嵌浏览器跳转到指定站点 URL。 */
  requestBrowserNavigate: (url: string) => void;
  /** 请求右侧内嵌浏览器打开/跳转到目标 URL 并聚焦编辑对应元素批注 Pin。 */
  requestBrowserCommentEdit: (url: string, commentId: string) => void;
  /** 消费并清理已处理的浏览器跳转/编辑请求。 */
  clearBrowserNavRequest: (nonce: number) => void;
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
  pushNativeBrowserOcclusion: () => {
    set((state) => ({
      nativeBrowserOccludedCount: state.nativeBrowserOccludedCount + 1,
    }));
  },
  popNativeBrowserOcclusion: () => {
    set((state) => ({
      nativeBrowserOccludedCount: Math.max(
        0,
        state.nativeBrowserOccludedCount - 1,
      ),
    }));
  },
  requestBrowserNavigate: (url) => {
    navRequestSeq += 1;
    set({
      browserNavRequest: { kind: 'navigate', url, nonce: navRequestSeq },
    });
  },
  requestBrowserCommentEdit: (url, commentId) => {
    navRequestSeq += 1;
    set({
      browserNavRequest: {
        kind: 'focus-comment',
        url,
        commentId,
        nonce: navRequestSeq,
      },
    });
  },
  clearBrowserNavRequest: (nonce) => {
    set((state) =>
      state.browserNavRequest?.nonce === nonce
        ? { browserNavRequest: null }
        : state,
    );
  },
});
