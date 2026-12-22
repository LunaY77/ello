import { create } from 'zustand';

import { paths } from '@/config/paths';
import type { BotCreateOfferProposal } from '@/lib/api';
import { navigateTo } from '@/lib/navigation';

export type Dialog =
  | 'settings'
  | 'shortcuts'
  | 'palette'
  | 'new-bot'
  | 'add-project'
  | 'new-workflow'
  | 'usage'
  | null;

/** 全页设置的分区标识。 */
export const SETTINGS_TABS = [
  'general',
  'appearance',
  'terminal',
  'workspaces',
  'shortcuts',
  'search',
  'engines',
  'models',
  'agents',
  'notifications',
  'connections',
  'status',
] as const;
export type SettingsTab = (typeof SETTINGS_TABS)[number];

/** 跨面板的浏览器跳转或批注编辑定位请求（由左侧批注 Popover 触发，由右侧 WorkspacePanel / BrowserTab 消费）。 */
export type BrowserNavRequest =
  | { kind: 'navigate'; url: string; nonce: number }
  | { kind: 'focus-comment'; url: string; commentId: string; nonce: number };

/** 从对话内 `BotCreateOfferCard` 点「编辑…」/「重命名并创建…」带入 `NewBotDialog v2.1` 的预填草稿。 */
export interface NewBotOfferDraft {
  sessionId: string;
  offerId: string;
  proposerBotId: string;
  proposerBotName: string;
  proposal: BotCreateOfferProposal;
  /** 重名冲突时自动聚焦名称输入框并展示冲突提示。 */
  focusNameOnConflict?: boolean;
}

export interface OverlaysState {
  dialog: Dialog;
  /** 从对话提议卡拉起 `NewBotDialog` 时携带的预填草稿，关闭弹窗时自动清空。 */
  newBotOfferDraft: NewBotOfferDraft | null;
  /** 窄屏下的会话抽屉（侧栏）是否打开。 */
  drawer: boolean;
  settingsTab: SettingsTab;
  /** 进入全页 `/settings/*` 前所在的工作区路径，供返回工作区无损恢复。 */
  previousWorkspaceRoute: string | null;
  /** 全窗遮罩引用计数；`> 0` 时通知 Electron 原生 `WebContentsView` 自动隐藏避让。 */
  nativeBrowserOccludedCount: number;
  /** 待右侧内嵌浏览器消费的站点跳转或批注编辑定位请求。 */
  browserNavRequest: BrowserNavRequest | null;
  /** 快捷键 `⌘W` 发出的「关闭当前焦点分屏激活非钉死标签」强类型请求序号（替代旧 `ello:space-close-active-tab`）。 */
  closeActiveTabRequestSeq: number;
  /** 「跳到输入框」发出的聚焦 Composer 强类型请求序号（替代旧 `ello:focus-composer`）。 */
  focusComposerRequestSeq: number;
  /** 代码面板空态「绑定工作目录」发出的打开目录选择器强类型请求序号（替代旧 `ello:open-worktree-picker`）。 */
  openWorktreePickerRequestSeq: number;
}

export interface OverlaysActions {
  openDialog: (dialog: Dialog) => void;
  /** 从对话内 `BotCreateOfferCard` 拉起预填 `NewBotDialog v2.1`。 */
  openNewBotDialogFromOffer: (draft: NewBotOfferDraft) => void;
  clearNewBotOfferDraft: () => void;
  setDrawer: (drawer: boolean) => void;
  /** 收起所有会盖住主区的浮层（对话框、窄屏抽屉）。 */
  closeOverlays: () => void;
  /** 打开全页设置（`/settings/:tab?`），未传 tab 时复用上次停留的分区。 */
  openSettings: (tab?: SettingsTab) => void;
  setSettingsTab: (settingsTab: SettingsTab) => void;
  setPreviousWorkspaceRoute: (route: string | null) => void;
  pushNativeBrowserOcclusion: () => void;
  popNativeBrowserOcclusion: () => void;
  requestBrowserNavigate: (url: string) => void;
  requestBrowserCommentEdit: (url: string, commentId: string) => void;
  clearBrowserNavRequest: (nonce: number) => void;
  /** 请求关闭当前焦点分屏激活的非钉死标签页（供 `RootRoute` 消费）。 */
  requestCloseActiveTab: () => void;
  /** 请求聚焦当前 Bots 路由下的主输入框 `#composer`（供 `AppShell` 消费）。 */
  requestFocusComposer: () => void;
  /** 请求打开当前工作区的 Worktree 选择器或添加项目弹窗（供 `RootRoute` 消费）。 */
  requestOpenWorktreePicker: () => void;
}

type OverlaysStore = OverlaysState & { actions: OverlaysActions };

let navRequestSeq = 0;

function readCurrentNonSettingsPath(): string | null {
  if (typeof window === 'undefined') return null;
  const hashPath = window.location.hash.replace(/^#/, '');
  if (!hashPath || hashPath.startsWith('/settings')) return null;
  return hashPath;
}

const initialOverlaysState: OverlaysState = {
  dialog: null,
  newBotOfferDraft: null,
  drawer: false,
  settingsTab: 'general',
  previousWorkspaceRoute: null,
  nativeBrowserOccludedCount: 0,
  browserNavRequest: null,
  closeActiveTabRequestSeq: 0,
  focusComposerRequestSeq: 0,
  openWorktreePickerRequestSeq: 0,
};

/** 浮层与原生浏览器避让 Store（私有不裸导出）。 */
const useOverlaysStore = create<OverlaysStore>()((set, get) => ({
  ...initialOverlaysState,
  actions: {
    openDialog: (dialog) => {
      if (dialog === 'settings') {
        get().actions.openSettings();
        return;
      }
      set({ dialog, newBotOfferDraft: null });
    },
    openNewBotDialogFromOffer: (draft) => {
      set({ dialog: 'new-bot', newBotOfferDraft: draft });
    },
    clearNewBotOfferDraft: () => {
      set({ newBotOfferDraft: null });
    },
    setDrawer: (drawer) => {
      set({ drawer });
    },
    closeOverlays: () => {
      set({ dialog: null, newBotOfferDraft: null, drawer: false });
    },
    openSettings: (tab) => {
      const targetTab = tab ?? get().settingsTab;
      const currentNonSettings = readCurrentNonSettingsPath();
      set((state) => ({
        dialog: null,
        drawer: false,
        settingsTab: targetTab,
        previousWorkspaceRoute:
          currentNonSettings ?? state.previousWorkspaceRoute,
      }));
      navigateTo(paths.settings.getHref(targetTab));
    },
    setSettingsTab: (settingsTab) => {
      set({ settingsTab });
    },
    setPreviousWorkspaceRoute: (previousWorkspaceRoute) => {
      set({ previousWorkspaceRoute });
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
    requestCloseActiveTab: () => {
      set((state) => ({
        closeActiveTabRequestSeq: state.closeActiveTabRequestSeq + 1,
      }));
    },
    requestFocusComposer: () => {
      set((state) => ({
        focusComposerRequestSeq: state.focusComposerRequestSeq + 1,
      }));
    },
    requestOpenWorktreePicker: () => {
      set((state) => ({
        openWorktreePickerRequestSeq: state.openWorktreePickerRequestSeq + 1,
      }));
    },
  },
}));

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useDialog = () => useOverlaysStore((s) => s.dialog);
export const useNewBotOfferDraft = () =>
  useOverlaysStore((s) => s.newBotOfferDraft);
export const useDrawerOpen = () => useOverlaysStore((s) => s.drawer);
export const useSettingsTab = () => useOverlaysStore((s) => s.settingsTab);
export const usePreviousWorkspaceRoute = () =>
  useOverlaysStore((s) => s.previousWorkspaceRoute);
export const useNativeBrowserOccludedCount = () =>
  useOverlaysStore((s) => s.nativeBrowserOccludedCount);
export const useBrowserNavRequest = () =>
  useOverlaysStore((s) => s.browserNavRequest);
export const useCloseActiveTabRequestSeq = () =>
  useOverlaysStore((s) => s.closeActiveTabRequestSeq);
export const useFocusComposerRequestSeq = () =>
  useOverlaysStore((s) => s.focusComposerRequestSeq);
export const useOpenWorktreePickerRequestSeq = () =>
  useOverlaysStore((s) => s.openWorktreePickerRequestSeq);
export const useOverlaysActions = () => useOverlaysStore((s) => s.actions);

export const getOverlaysState = (): OverlaysStore =>
  useOverlaysStore.getState();
export const getOverlaysActions = (): OverlaysActions =>
  useOverlaysStore.getState().actions;
export const patchOverlaysState = (patch: Partial<OverlaysState>) => {
  useOverlaysStore.setState(patch);
};
export const resetOverlaysState = () => {
  navRequestSeq = 0;
  useOverlaysStore.setState(initialOverlaysState);
};
