export { AppRail, type AppRailProps } from './AppRail';
export { AppShell, type AppShellProps } from './AppShell';
export {
  APP_RAIL_WIDTH,
  computeShellLayout,
  getViewportTier,
  type ComputedLayout,
  type LayoutInput,
  type ViewportTier,
} from './layout-math';
export { PageHeader } from './PageHeader';
export { ResizeHandle, type ResizeHandleProps } from './ResizeHandle';
export {
  PaneActiveContext,
  usePaneActive,
  useShellChrome,
  useTopChromeSlots,
  type ShellChrome,
  type TopChromeSlots,
} from './shell-context';
export {
  WorkbenchTopBar,
  WorkbenchTopBar as SpaceTabBar,
  type BackgroundProcessItem,
  type NewSpaceTabAction,
  type PendingCloseTerminalTarget,
  type SpaceBotMeta,
  type SpaceTabBarProps,
  type SpaceTabDragPayload,
} from './WorkbenchTopBar';
export { useMacTrafficLightInset } from './use-mac-traffic-lights';
