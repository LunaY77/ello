'use client';

import {
  CircleCheckIcon,
  InfoIcon,
  Loader2Icon,
  OctagonXIcon,
  TriangleAlertIcon,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { Toaster as Sonner, type ToasterProps } from 'sonner';

import { useResolvedTheme } from '@/components/theme';
import { useNavCurrentPath } from '@/store/nav-history';
import { useSidebarPrefs } from '@/store/prefs';
import {
  useActiveSpaceKey,
  useSpacesByKey,
  type BotSpace,
  type SpaceKey,
} from '@/store/workbench';
import {
  computePaneRects,
  countPanes,
  findGroupByTab,
  type LayoutNode,
} from '@/store/workbench-layout';
import { protectedMainTabIdForSessionKey } from '@/store/workbench-space-sync';

const TOASTER_TOP_OFFSET_PX = 14;
const EXPANDED_SIDEBAR_WIDTH_PX = 260;
const COLLAPSED_SIDEBAR_WIDTH_PX = 56;
const SETTINGS_NAV_WIDTH_PX = 272;
const WORKSPACE_RIGHT_INSET_PX = 10;

export interface ToasterSplitColumn {
  /** 左半主列在主工作区画布内的归一化左边界 `[0, 1)`。 */
  x0: number;
  /** 左半主列在主工作区画布内的归一化右边界 `(0, 1]`。 */
  x1: number;
}

export interface ToasterPlacement {
  top: number;
  leftCss: string;
  widthCss: string;
  sidebarOffset: number;
  splitCentered: boolean;
}

/**
 * 返回主工作区顶部安全区基准偏移：
 * - `top`: 14px（悬浮于顶栏中央安全区，绝不遮挡页面左上 `<h1>` 主标题）；
 * - `left`: 72px（侧栏收起态）/ 272px（侧栏展开态）。
 */
export function resolveToasterSafeOffset(collapsed: boolean): {
  top: number;
  left: number;
} {
  return {
    top: TOASTER_TOP_OFFSET_PX,
    left: collapsed ? 72 : 272,
  };
}

function readWindowRoutePath(): string {
  if (typeof window === 'undefined') return '/';
  const rawHash = window.location.hash;
  if (rawHash.startsWith('#')) {
    const clean = rawHash.slice(1).split('?')[0] ?? '/';
    return clean.startsWith('/') ? clean : `/${clean}`;
  }
  return window.location.pathname || '/';
}

function normalizeRoutePath(raw: string | null): string {
  if (!raw) return readWindowRoutePath();
  const noHash = raw.startsWith('#') ? raw.slice(1) : raw;
  const clean = noHash.split('?')[0] ?? '/';
  return clean.startsWith('/') ? clean : `/${clean}`;
}

function extractSessionIdFromPath(path: string): string | null {
  const match = /^\/s\/([^/]+)/.exec(path);
  if (!match?.[1]) return null;
  try {
    return decodeURIComponent(match[1]);
  } catch {
    return match[1];
  }
}

/**
 * 根据当前路由与工作台分屏布局，解析会话分屏状态下左主列的归一化水平区间 `[x0, x1]`：
 * - 非会话路由或单屏无横向分栏时返回 `null`（居中于整个主工作区）；
 * - 存在横向分屏（如 2 格左右分屏或 2×2 四格分屏）时返回左主列区间，确保 Toast 居中于左列且永不触碰右侧 `WebContentsView`。
 */
export function resolveToasterSplitColumn(
  routePath: string,
  spacesByKey: Readonly<Record<SpaceKey, BotSpace>>,
  activeSpaceKey: SpaceKey | null,
): ToasterSplitColumn | null {
  const sessionId = extractSessionIdFromPath(routePath);
  if (!sessionId) return null;

  let layout: LayoutNode | undefined = activeSpaceKey
    ? spacesByKey[activeSpaceKey]?.layoutsBySessionId[sessionId]
    : undefined;
  if (!layout) {
    for (const space of Object.values(spacesByKey)) {
      const candidate = space.layoutsBySessionId[sessionId];
      if (candidate) {
        layout = candidate;
        break;
      }
    }
  }
  if (!layout || countPanes(layout) <= 1) return null;

  const rects = computePaneRects(layout, { width: 1, height: 1 }, 0);
  const protectedTabId = protectedMainTabIdForSessionKey(sessionId);
  const mainGroup = findGroupByTab(layout, protectedTabId);
  let targetRect =
    mainGroup && Object.hasOwn(rects, mainGroup.id)
      ? rects[mainGroup.id]
      : undefined;
  if (!targetRect) {
    for (const rect of Object.values(rects)) {
      if (
        !targetRect ||
        rect.x < targetRect.x ||
        (rect.x === targetRect.x && rect.y < targetRect.y)
      ) {
        targetRect = rect;
      }
    }
  }
  if (!targetRect || targetRect.width >= 0.99 || targetRect.width <= 0.05) {
    return null;
  }
  return {
    x0: Math.max(0, targetRect.x),
    x1: Math.min(1, targetRect.x + targetRect.width),
  };
}

/**
 * 计算全局 Toast 顶部水平居中定位参数：
 * - 无分屏时居中于主工作区 `[sidebarOffset, 100vw - rightInset]`，物理避开左上角 `<h1>` 标题与右上角操作钮；
 * - 分屏且右侧存在工具面板 / `BrowserTab` 时居中于左半主列 `[sidebarOffset, splitDividerX]` 并收窄上限宽，
 *   常态下与右侧原生 `WebContentsView` 保持严格 0px 交叠。
 */
export function resolveToasterPlacement(options: {
  collapsed: boolean;
  isSettingsRoute?: boolean;
  splitColumn?: ToasterSplitColumn | null;
}): ToasterPlacement {
  const isSettings = Boolean(options.isSettingsRoute);
  const sidebarOffset = isSettings
    ? SETTINGS_NAV_WIDTH_PX
    : options.collapsed
      ? COLLAPSED_SIDEBAR_WIDTH_PX
      : EXPANDED_SIDEBAR_WIDTH_PX;
  const rightInset = isSettings ? 0 : WORKSPACE_RIGHT_INSET_PX;
  const totalHorizontalInset = sidebarOffset + rightInset;
  const split = !isSettings ? (options.splitColumn ?? null) : null;

  if (split) {
    const centerFraction = (split.x0 + split.x1) / 2;
    const widthFraction = Math.max(0.2, split.x1 - split.x0);
    return {
      top: TOASTER_TOP_OFFSET_PX,
      leftCss: `calc(${String(sidebarOffset)}px + (100vw - ${String(totalHorizontalInset)}px) * ${centerFraction.toFixed(4)})`,
      widthCss: `min(320px, calc((100vw - ${String(totalHorizontalInset)}px) * ${widthFraction.toFixed(4)} - 24px))`,
      sidebarOffset,
      splitCentered: true,
    };
  }

  return {
    top: TOASTER_TOP_OFFSET_PX,
    leftCss: `calc(${String(sidebarOffset)}px + (100vw - ${String(totalHorizontalInset)}px) / 2)`,
    widthCss: `min(340px, calc(100vw - ${String(totalHorizontalInset)}px - 32px))`,
    sidebarOffset,
    splitCentered: false,
  };
}

/**
 * 全局反馈 Toast 容器：
 * - 锚定于主工作区顶部水平居中（`top: 14px`），分屏态自动收敛居中至左半主列，
 *   物理避让全站页面左上 `<h1>` 主标题、右上动作钮与右侧原生 `WebContentsView`；
 * - 层级锁定 `var(--z-toast)`，并与 `BrowserTab.tsx` 矩形交叠隐藏守卫构成双保险。
 */
const Toaster = ({
  offset,
  style,
  position,
  toastOptions,
  ...props
}: ToasterProps) => {
  const theme = useResolvedTheme();
  const sidebarPrefs = useSidebarPrefs();
  const navPath = useNavCurrentPath();
  const activeSpaceKey = useActiveSpaceKey();
  const spacesByKey = useSpacesByKey();
  const [windowPath, setWindowPath] = useState<string>(() =>
    readWindowRoutePath(),
  );

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const sync = () => {
      setWindowPath(readWindowRoutePath());
    };
    window.addEventListener('hashchange', sync);
    window.addEventListener('popstate', sync);
    return () => {
      window.removeEventListener('hashchange', sync);
      window.removeEventListener('popstate', sync);
    };
  }, []);

  const currentPath = normalizeRoutePath(navPath ?? windowPath);
  const isSettingsRoute =
    currentPath === '/settings' || currentPath.startsWith('/settings/');

  const splitColumn = useMemo(
    () =>
      isSettingsRoute
        ? null
        : resolveToasterSplitColumn(currentPath, spacesByKey, activeSpaceKey),
    [activeSpaceKey, currentPath, isSettingsRoute, spacesByKey],
  );

  const placement = useMemo(
    () =>
      resolveToasterPlacement({
        collapsed: sidebarPrefs.collapsed,
        isSettingsRoute,
        splitColumn,
      }),
    [isSettingsRoute, sidebarPrefs.collapsed, splitColumn],
  );

  const safeOffset = offset ?? { top: placement.top };

  return (
    <Sonner
      theme={theme}
      position={position ?? 'top-center'}
      offset={safeOffset}
      visibleToasts={3}
      duration={4000}
      className="toaster group"
      toastOptions={{
        ...toastOptions,
        className: toastOptions?.className
          ? `py-2.5 px-3.5 text-xs ${toastOptions.className}`
          : 'py-2.5 px-3.5 text-xs',
      }}
      icons={{
        success: <CircleCheckIcon className="size-4" />,
        info: <InfoIcon className="size-4" />,
        warning: <TriangleAlertIcon className="size-4" />,
        error: <OctagonXIcon className="size-4" />,
        loading: <Loader2Icon className="size-4 animate-spin" />,
      }}
      style={
        {
          zIndex: 'var(--z-toast)',
          left: placement.leftCss,
          '--width': placement.widthCss,
          '--normal-bg': 'var(--popover)',
          '--normal-text': 'var(--popover-foreground)',
          '--normal-border': 'var(--border)',
          '--border-radius': 'var(--radius)',
          ...style,
        } as React.CSSProperties
      }
      {...props}
    />
  );
};

export { Toaster };
