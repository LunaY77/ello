import { RIGHT_PANEL_WIDTH, SIDEBAR_WIDTH } from '@/store/prefs';
import { clamp } from '@/utils/clamp';

export const APP_RAIL_WIDTH = 40;
export const RESIZE_HANDLES_TOTAL_WIDTH = 2;

export type ViewportTier = 'narrow' | 'compact' | 'medium' | 'wide';

export interface LayoutInput {
  viewportWidth: number;
  prefSidebarWidth: number;
  prefSidebarCollapsed: boolean;
  prefRightPanelWidth: number;
  prefRightPanelOpen: boolean;
  hasRightPanel: boolean;
  rpMax: boolean;
  /** 768–1023px 互斥档位下最近主动打开的一侧。 */
  lastActiveSide: 'left' | 'right';
}

export interface ComputedLayout {
  tier: ViewportTier;
  narrow: boolean;
  minMainWidth: number;
  maxSidebarWidth: number;
  maxRightPanelWidth: number;
  effectiveSidebarCollapsed: boolean;
  effectiveSidebarWidth: number;
  effectiveRightPanelOpen: boolean;
  effectiveRightPanelWidth: number;
  effectiveRpMax: boolean;
  halfSplitRightWidth: number;
}

export function getViewportTier(viewportWidth: number): ViewportTier {
  if (viewportWidth < 768) return 'narrow';
  if (viewportWidth < 1024) return 'compact';
  if (viewportWidth < 1280) return 'medium';
  return 'wide';
}

/**
 * 四档视口断点与实时无损钳制计算器（绝不覆写持久化 prefs.layout.*.width）：
 * - `< 768px`：左右均为互斥 Sheet 抽屉
 * - `768–1023px`：强制左右互斥，Main >= 360px
 * - `1024–1279px`：四栏共存，Sidebar 200..260，RightPanel 320..min(400, formula)，Main >= 360px
 * - `>= 1280px`：四栏宽松共存，Sidebar 200..360，RightPanel 320..min(760, formula)，Main >= 380px
 */
export function computeShellLayout(input: LayoutInput): ComputedLayout {
  const {
    viewportWidth,
    prefSidebarWidth,
    prefSidebarCollapsed,
    prefRightPanelWidth,
    prefRightPanelOpen,
    hasRightPanel,
    rpMax,
    lastActiveSide,
  } = input;

  const tier = getViewportTier(viewportWidth);
  const narrow = tier === 'narrow';

  if (narrow) {
    return {
      tier,
      narrow: true,
      minMainWidth: 360,
      maxSidebarWidth: SIDEBAR_WIDTH.min,
      maxRightPanelWidth: RIGHT_PANEL_WIDTH.min,
      effectiveSidebarCollapsed: true,
      effectiveSidebarWidth: 0,
      effectiveRightPanelOpen: false,
      effectiveRightPanelWidth: 0,
      effectiveRpMax: false,
      halfSplitRightWidth: RIGHT_PANEL_WIDTH.min,
    };
  }

  const tierSidebarMax =
    tier === 'compact' ? 240 : tier === 'medium' ? 260 : SIDEBAR_WIDTH.max;
  const tierRightMax =
    tier === 'compact' ? 380 : tier === 'medium' ? 400 : RIGHT_PANEL_WIDTH.max;
  const minMainWidth = tier === 'wide' ? 380 : 360;

  let sidebarCollapsed = prefSidebarCollapsed;
  let rightOpen = hasRightPanel && prefRightPanelOpen;

  // 768–1023px 强制左右互斥，永不三栏穿仓
  if (tier === 'compact' && !sidebarCollapsed && rightOpen) {
    if (lastActiveSide === 'right') {
      sidebarCollapsed = true;
    } else {
      rightOpen = false;
    }
  }

  const effectiveRpMax = rightOpen && rpMax;

  // 第一步：先按档位钳制左栏
  let effectiveSidebarWidth = sidebarCollapsed
    ? 0
    : clamp(prefSidebarWidth, SIDEBAR_WIDTH.min, tierSidebarMax);

  // 无损压缩优先级：① 先钳制右栏至 320 → ② 再钳制左栏至 200 → ③ 最后临时折叠右栏
  const computeMaxRight = (activeSidebarW: number) =>
    Math.min(
      tierRightMax,
      viewportWidth -
        APP_RAIL_WIDTH -
        RESIZE_HANDLES_TOTAL_WIDTH -
        activeSidebarW -
        minMainWidth,
    );

  let maxRightPanelWidth = computeMaxRight(effectiveSidebarWidth);

  if (
    rightOpen &&
    !effectiveRpMax &&
    maxRightPanelWidth < RIGHT_PANEL_WIDTH.min
  ) {
    if (!sidebarCollapsed) {
      // 尝试将左栏动态压缩至 200px 以护住 Main + RightPanel
      const neededReduction = RIGHT_PANEL_WIDTH.min - maxRightPanelWidth;
      const nextSidebarW = Math.max(
        SIDEBAR_WIDTH.min,
        effectiveSidebarWidth - neededReduction,
      );
      effectiveSidebarWidth = nextSidebarW;
      maxRightPanelWidth = computeMaxRight(effectiveSidebarWidth);
    }
    // 若仍不足 320px，临时折叠右栏护住 Composer >= 320px
    if (maxRightPanelWidth < RIGHT_PANEL_WIDTH.min) {
      rightOpen = false;
    }
  }

  const clampedMaxRight = Math.max(RIGHT_PANEL_WIDTH.min, maxRightPanelWidth);
  const effectiveRightPanelWidth =
    rightOpen && !effectiveRpMax
      ? clamp(prefRightPanelWidth, RIGHT_PANEL_WIDTH.min, clampedMaxRight)
      : 0;

  // 双击右拖条恢复 Main 与 RightPanel 50/50（受实时上限钳制）
  const availableForMainAndRight = Math.max(
    minMainWidth + RIGHT_PANEL_WIDTH.min,
    viewportWidth -
      APP_RAIL_WIDTH -
      RESIZE_HANDLES_TOTAL_WIDTH -
      effectiveSidebarWidth,
  );
  const halfSplitRightWidth = clamp(
    Math.round(availableForMainAndRight / 2),
    RIGHT_PANEL_WIDTH.min,
    clampedMaxRight,
  );

  return {
    tier,
    narrow: false,
    minMainWidth,
    maxSidebarWidth: tierSidebarMax,
    maxRightPanelWidth: clampedMaxRight,
    effectiveSidebarCollapsed: sidebarCollapsed,
    effectiveSidebarWidth,
    effectiveRightPanelOpen: rightOpen,
    effectiveRightPanelWidth,
    effectiveRpMax: rightOpen && effectiveRpMax,
    halfSplitRightWidth,
  };
}
