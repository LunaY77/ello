import type { SettingsTab } from '@/store/overlays';

/** 设置目录 8 个活跃分区标识。 */
export type ActiveSettingsTab =
  | 'general'
  | 'appearance'
  | 'terminal'
  | 'workspaces'
  | 'engines'
  | 'notifications'
  | 'usage'
  | 'connections';

export const ACTIVE_SETTINGS_TABS: readonly ActiveSettingsTab[] = [
  'general',
  'appearance',
  'terminal',
  'workspaces',
  'engines',
  'notifications',
  'usage',
  'connections',
];

/** 将设置子路径别名统一映射到对应的 8 个标准分区，避免外链失效。 */
export function resolveCanonicalSettingsTab(
  tab: SettingsTab,
): ActiveSettingsTab {
  switch (tab) {
    case 'shortcuts':
    case 'search':
      return 'general';
    case 'models':
    case 'agents':
      return 'engines';
    case 'status':
      return 'connections';
    default:
      return tab;
  }
}
