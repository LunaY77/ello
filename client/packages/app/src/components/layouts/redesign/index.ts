import { createElement } from 'react';

import {
  AppSidebar,
  SettingsNav,
  ToggleSidebarButton as ChromeToggleSidebarButton,
  TopBar,
  type AppSidebarProps,
  type SettingsNavProps,
  type ToggleSidebarButtonProps,
  type TopBarProps,
} from '../chrome';

export {
  AppSidebar,
  CHROME_TOP_HEIGHT as REDESIGN_CHROME_TOP_HEIGHT,
  ChromeLocaleContext as RedesignLocaleContext,
  countGroupPending,
  deriveSidebarVisualState,
  filterSettingsGroups,
  formatBotDisplayName,
  NEEDS_YOU_MAX_VISIBLE as REDESIGN_NEEDS_YOU_MAX_VISIBLE,
  SETTINGS_NAV_GROUPS as REDESIGN_SETTINGS_GROUPS,
  SettingsNav,
  SIDEBAR_COLLAPSED_WIDTH as REDESIGN_SIDEBAR_COLLAPSED_WIDTH,
  SIDEBAR_EXPANDED_WIDTH as REDESIGN_SIDEBAR_EXPANDED_WIDTH,
  SIDEBAR_HOVER_CLOSE_DELAY_MS as REDESIGN_SIDEBAR_HOVER_CLOSE_DELAY_MS,
  SIDEBAR_HOVER_OPEN_DELAY_MS as REDESIGN_SIDEBAR_HOVER_OPEN_DELAY_MS,
  SIDEBAR_TRANSITION_MS as REDESIGN_SIDEBAR_TRANSITION_MS,
  sortNeedsYouItems,
  TopBar,
  useChromeI18n as useRedesignI18n,
  type AppSidebarProps as RedesignSidebarProps,
  type BotGroup as RedesignBotGroup,
  type HostInfo as RedesignHostInfo,
  type HostStatus as RedesignHostStatus,
  type NeedsYouItem as RedesignNeedsYouItem,
  type QuotaSlotContext as RedesignQuotaSlotContext,
  type SettingsGroup as RedesignSettingsGroup,
  type SettingsGroupId as RedesignSettingsGroupId,
  type SettingsNavProps as RedesignSettingsNavProps,
  type SettingsSectionItem as RedesignSettingsSectionItem,
  type SettingsTabId as RedesignSettingsTabId,
  type SidebarBot as RedesignSidebarBot,
  type SidebarBotStatus as RedesignBotStatus,
  type SidebarMode as RedesignSidebarMode,
  type SidebarNavItemId as RedesignSidebarNavItemId,
  type SidebarVisualState as RedesignSidebarVisualState,
  type ThemeMode as RedesignThemeMode,
  type ToggleSidebarButtonProps,
  type TopBarBot as RedesignTopBarBot,
  type TopBarProps as RedesignTopBarProps,
  type TopBarSession as RedesignTopBarSession,
  type ZoomLevel as RedesignZoomLevel,
} from '../chrome';

export function RedesignSidebar(props: AppSidebarProps) {
  return createElement(AppSidebar, { testIdPrefix: 'redesign', ...props });
}

export function RedesignTopBar(props: TopBarProps) {
  return createElement(TopBar, { testIdPrefix: 'redesign', ...props });
}

export function RedesignSettingsNav(props: SettingsNavProps) {
  return createElement(SettingsNav, { testIdPrefix: 'redesign', ...props });
}

export function ToggleSidebarButton(props: ToggleSidebarButtonProps) {
  return createElement(ChromeToggleSidebarButton, {
    testIdPrefix: 'redesign',
    ...props,
  });
}
