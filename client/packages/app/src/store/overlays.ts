import { create } from 'zustand';

import { createNavHistoryTriggerGuard } from './nav-history';

import { paths } from '@/config/paths';
import type { BotCreateOfferProposal } from '@/lib/api';
import { navigateTo } from '@/lib/navigation';

export type Dialog =
  | 'settings'
  | 'shortcuts'
  | 'palette'
  | 'new-bot'
  | 'add-project'
  | 'new-automation'
  | null;

/** 全页设置的分区标识（工作台 7 项 + 服务与用量 6 项）。 */
export const SETTINGS_TABS = [
  'general',
  'appearance',
  'terminal',
  'workspaces',
  'shortcuts',
  'search',
  'engines',
  'usage',
  'models',
  'agents',
  'notifications',
  'connections',
  'status',
] as const;
export type SettingsTab = (typeof SETTINGS_TABS)[number];

/** 跨面板的浏览器跳转或批注编辑定位请求（由对话流批注 Popover 触发，由分屏 BrowserTab 消费）。 */
export type BrowserNavRequest =
  | { kind: 'navigate'; url: string; nonce: number }
  | { kind: 'focus-comment'; url: string; commentId: string; nonce: number };

/** 从对话内 `BotCreateOfferCard` 点「编辑…」/「重命名并创建…」带入 `NewBotDialog` 的预填草稿。 */
export interface NewBotOfferDraft {
  sessionId: string;
  offerId: string;
  inboxItemId?: string | null;
  expectedRevision?: number | null;
  expectedArgsHash?: string | null;
  proposerBotId: string;
  proposerBotName: string;
  proposal: BotCreateOfferProposal;
  /** 重名冲突时自动聚焦名称输入框并展示冲突提示。 */
  focusNameOnConflict?: boolean;
}

/** 触发一叠返回的来源渠道（用于跨 Electron IPC 与 DOM 快捷键去重）。 */
export type DeckBackSource = 'ipc' | 'keydown' | 'mouse' | 'popstate';

/** 全局唯一「一叠（Deck）」浮层状态（URL 保持不变，打开期间由 `DeckDialog` 避让原生浏览器）。 */
export interface DeckOverlayState {
  itemId: string;
  queueOrder: string[];
  /** 为 `true` 时锁定在调用方（如已筛选的 Mission Control）提供的可见队列内，不自动混入其他被筛掉的 Bot 待处理项。 */
  scopedQueue?: boolean;
  /** 单调递增的开叠会话序号：仅在全新 `openDeckItem` 时递增，用于彻底重置 `LiveDeckOverlaySession` 内部队列态。 */
  openSeq: number;
}

export interface OverlaysState {
  dialog: Dialog;
  /** 全局唯一「一叠（Deck）」浮层当前打开的工作项与锁定队列顺序；`null` 表示关闭。 */
  deck: DeckOverlayState | null;
  /** 单调递增的一叠打开序号，确保同步批处理 `closeOverlays() + openDeckItem()` 也强制重挂会话。 */
  deckOpenSeq: number;
  /** 最近一次关闭一叠时停留的工作项 ID，供 Mission Control 精确恢复行焦点。 */
  lastClosedDeckItemId: string | null;
  /** 一叠关闭递增序号，供列表视图感知关闭时机执行焦点恢复。 */
  deckCloseSeq: number;
  /** 已由 Mission Control 消费过的 `⌘⇧U` 急跳序号，避免跨路由首次挂载吞掉或再次访问时重复弹出。 */
  lastConsumedUrgentJumpSeq: number;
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
  /** 快捷键 `⌘W` 发出的「关闭当前焦点分屏激活非钉死标签」强类型请求序号。 */
  closeActiveTabRequestSeq: number;
  /** 「跳到输入框」发出的聚焦 Composer 强类型请求序号。 */
  focusComposerRequestSeq: number;
  /** 代码面板空态「绑定工作目录」发出的打开目录选择器强类型请求序号。 */
  openWorktreePickerRequestSeq: number;
}

export interface OverlaysActions {
  openDialog: (dialog: Dialog) => void;
  /** 打开或切换全局唯一「一叠（Deck）」到指定工作项（自动过滤 `inb_*` 非工作项 ID）。 */
  openDeckItem: (
    itemId: string,
    queueOrder?: readonly string[],
    options?: { scopedQueue?: boolean },
  ) => void;
  /** 在一叠开启期间更新当前停留工作项或队列（不重开遮罩）。 */
  setDeckItem: (itemId: string, queueOrder?: readonly string[]) => void;
  /** 关闭全局唯一「一叠（Deck）」并记录最后停留工作项 ID 供调用方恢复焦点。 */
  closeDeck: (lastViewedItemId?: string | null) => void;
  /**
   * 统一执行一叠返回：存在前景模态弹窗或未打开一叠时早退；复用跨源防重入窗口避免
   * Electron IPC `onNavHistory` 与 DOM `keydown` 同次双触发；优先弹出下钻导航栈，栈空才关闭一叠。
   */
  goBackOrCloseDeck: (source?: DeckBackSource) => boolean;
  /** 记录已消费的 `⌘⇧U` 急跳序号。 */
  markUrgentJumpConsumed: (seq: number) => void;
  /** 从对话内 `BotCreateOfferCard` 拉起预填 `NewBotDialog`。 */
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
  /** 请求聚焦当前 Bots 路由下的主输入框 `#composer`（供 `RootRoute` 消费）。 */
  requestFocusComposer: () => void;
  /** 请求打开当前工作区的 Worktree 选择器或添加项目弹窗（供 `RootRoute` 消费）。 */
  requestOpenWorktreePicker: () => void;
}

type OverlaysStore = OverlaysState & { actions: OverlaysActions };

let navRequestSeq = 0;
let activeDeckBackHandler: (() => boolean) | null = null;
const deckBackTriggerGuard = createNavHistoryTriggerGuard();

/**
 * 注册当前活跃一叠的内部导航栈返回处理器（由 `LiveDeckOverlay` 独占调用）：
 * 处理器返回 `true` 表示已退回上一项，返回 `false` 表示导航栈已空应关闭一叠。
 */
export function registerDeckBackHandler(
  handler: (() => boolean) | null,
): () => void {
  activeDeckBackHandler = handler;
  return () => {
    if (activeDeckBackHandler === handler) {
      activeDeckBackHandler = null;
    }
  };
}

function readCurrentNonSettingsPath(): string | null {
  if (typeof window === 'undefined') return null;
  const hashPath = window.location.hash.replace(/^#/, '');
  if (!hashPath || hashPath.startsWith('/settings')) return null;
  return hashPath;
}

const INBOX_ID_PREFIX_RE = /^inb[_-]/i;

function normalizeDeckWorkItemId(
  raw: string | null | undefined,
): string | null {
  const trimmed = raw?.trim() ?? '';
  if (!trimmed || INBOX_ID_PREFIX_RE.test(trimmed)) return null;
  return trimmed;
}

function buildNormalizedDeckQueueOrder(
  itemId: string,
  queueOrder?: readonly string[],
): string[] {
  const seen = new Set<string>();
  const normalized: string[] = [];
  if (queueOrder) {
    for (const rawId of queueOrder) {
      const id = normalizeDeckWorkItemId(rawId);
      if (!id || seen.has(id)) continue;
      seen.add(id);
      normalized.push(id);
    }
  }
  if (!seen.has(itemId)) {
    return [itemId, ...normalized];
  }
  return normalized;
}

const initialOverlaysState: OverlaysState = {
  dialog: null,
  deck: null,
  deckOpenSeq: 0,
  lastClosedDeckItemId: null,
  deckCloseSeq: 0,
  lastConsumedUrgentJumpSeq: 0,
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
    openDeckItem: (rawItemId, queueOrder, options) => {
      const itemId = normalizeDeckWorkItemId(rawItemId);
      if (!itemId) return;
      const nextQueueOrder = buildNormalizedDeckQueueOrder(itemId, queueOrder);
      set((state) => {
        const nextOpenSeq = state.deckOpenSeq + 1;
        return {
          deckOpenSeq: nextOpenSeq,
          deck: {
            itemId,
            queueOrder: nextQueueOrder,
            scopedQueue: options?.scopedQueue ?? false,
            openSeq: nextOpenSeq,
          },
          dialog: null,
          newBotOfferDraft: null,
          drawer: false,
        };
      });
    },
    setDeckItem: (rawItemId, queueOrder) => {
      const itemId = normalizeDeckWorkItemId(rawItemId);
      if (!itemId) return;
      set((state) => {
        const baseOrder = queueOrder ?? state.deck?.queueOrder ?? [];
        return {
          deck: {
            itemId,
            queueOrder: buildNormalizedDeckQueueOrder(itemId, baseOrder),
            scopedQueue: state.deck?.scopedQueue ?? false,
            openSeq: state.deck?.openSeq ?? state.deckOpenSeq,
          },
        };
      });
    },
    closeDeck: (lastViewedItemId) => {
      set((state) => {
        if (!state.deck) return state;
        const rememberedId =
          normalizeDeckWorkItemId(lastViewedItemId) ?? state.deck.itemId;
        return {
          deck: null,
          lastClosedDeckItemId: rememberedId,
          deckCloseSeq: state.deckCloseSeq + 1,
        };
      });
    },
    goBackOrCloseDeck: (source) => {
      const state = get();
      if (state.dialog !== null || state.deck === null) {
        return false;
      }
      if (
        source &&
        source !== 'popstate' &&
        !deckBackTriggerGuard.shouldAllow('back', source)
      ) {
        return false;
      }
      if (activeDeckBackHandler?.()) {
        return true;
      }
      get().actions.closeDeck();
      return true;
    },
    markUrgentJumpConsumed: (seq) => {
      set((state) =>
        seq > state.lastConsumedUrgentJumpSeq
          ? { lastConsumedUrgentJumpSeq: seq }
          : state,
      );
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
      set((state) => ({
        dialog: null,
        deck: null,
        lastClosedDeckItemId: state.deck
          ? state.deck.itemId
          : state.lastClosedDeckItemId,
        deckCloseSeq: state.deck ? state.deckCloseSeq + 1 : state.deckCloseSeq,
        newBotOfferDraft: null,
        drawer: false,
      }));
    },
    openSettings: (tab) => {
      const targetTab = tab ?? get().settingsTab;
      const currentNonSettings = readCurrentNonSettingsPath();
      set((state) => ({
        dialog: null,
        deck: null,
        lastClosedDeckItemId: state.deck
          ? state.deck.itemId
          : state.lastClosedDeckItemId,
        deckCloseSeq: state.deck ? state.deckCloseSeq + 1 : state.deckCloseSeq,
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
export const useDeckOverlay = () => useOverlaysStore((s) => s.deck);
export const useLastClosedDeckItemId = () =>
  useOverlaysStore((s) => s.lastClosedDeckItemId);
export const useDeckCloseSeq = () => useOverlaysStore((s) => s.deckCloseSeq);
export const useLastConsumedUrgentJumpSeq = () =>
  useOverlaysStore((s) => s.lastConsumedUrgentJumpSeq);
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
  activeDeckBackHandler = null;
  deckBackTriggerGuard.reset();
  useOverlaysStore.setState(initialOverlaysState);
};
