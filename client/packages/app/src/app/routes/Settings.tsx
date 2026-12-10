import { useEffect } from 'react';
import { useParams } from 'react-router';

import { SettingsPage } from '@/features/settings';
import {
  getOverlaysActions,
  SETTINGS_TABS,
  type SettingsTab,
} from '@/store/overlays';

function isSettingsTab(value: string | undefined): value is SettingsTab {
  return Boolean(value && (SETTINGS_TABS as readonly string[]).includes(value));
}

/** C29 · 全页设置路由（`/settings/:tab?`）：复用单层 36px Top Chrome 并保活底层工作区。 */
export default function SettingsRoute() {
  const { tab } = useParams();
  const activeTab: SettingsTab = isSettingsTab(tab) ? tab : 'general';

  useEffect(() => {
    getOverlaysActions().setSettingsTab(activeTab);
  }, [activeTab]);

  return <SettingsPage activeTab={activeTab} />;
}
