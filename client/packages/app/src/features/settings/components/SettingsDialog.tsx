import {
  Activity,
  Bell,
  Bot,
  Cpu,
  Globe,
  Layers,
  Plug,
  SlidersHorizontal,
  Sun,
} from 'lucide-react';
import type { ComponentType } from 'react';

import { AgentsSection } from './AgentsSection';
import { AppearanceSection } from './AppearanceSection';
import { ConnectionSection } from './ConnectionSection';
import { EnginesSection } from './EnginesSection';
import { GeneralSection } from './GeneralSection';
import { ModelsSection } from './ModelsSection';
import { NotificationsSection } from './NotificationsSection';
import { SearchSection } from './SearchSection';
import { StatusSection } from './StatusSection';

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { env } from '@/config/env';
import { useI18n } from '@/hooks/use-i18n';
import { shellSelectors, useShellStore } from '@/store/shell';
import { SETTINGS_TABS, useUiStore, type SettingsTab } from '@/store/ui';

const TAB_ICONS: Record<SettingsTab, ComponentType<{ className?: string }>> = {
  general: SlidersHorizontal,
  appearance: Sun,
  search: Globe,
  engines: Cpu,
  connections: Plug,
  status: Activity,
  agents: Bot,
  models: Layers,
  notifications: Bell,
};

const WORKSPACE_TABS: readonly SettingsTab[] = [
  'general',
  'appearance',
  'search',
  'engines',
];

const SERVICE_TABS: readonly SettingsTab[] = [
  'connections',
  'status',
  'agents',
  'models',
  'notifications',
];

/** 设置：通用、外观与语言、联网搜索、引擎管理，以及连接、服务状态、Agent、模型配置与通知。 */
export function SettingsDialog() {
  const { t, pick } = useI18n();
  const open = useUiStore((state) => state.dialog === 'settings');
  const openDialog = useUiStore((state) => state.openDialog);
  const tab = useUiStore((state) => state.settingsTab);
  const setTab = useUiStore((state) => state.setSettingsTab);
  const version = useShellStore(shellSelectors.health)?.version ?? null;

  const tabLabels: Record<SettingsTab, string> = {
    general: t('settings.general'),
    appearance: t('settings.appearance'),
    search: t('settings.search'),
    engines: t('settings.engines'),
    connections: pick({ zh: '连接', en: 'Connection' }),
    status: pick({ zh: '服务状态', en: 'Service status' }),
    agents: 'Agent',
    models: pick({ zh: '模型配置', en: 'Models' }),
    notifications: pick({ zh: '通知', en: 'Notifications' }),
  };

  const renderTrigger = (value: SettingsTab) => {
    const Icon = TAB_ICONS[value];
    return (
      <TabsTrigger
        key={value}
        value={value}
        className="h-8 flex-none justify-start gap-2 px-2.5 text-xs data-[state=active]:bg-accent data-[state=active]:shadow-none"
      >
        <Icon className="size-3.5 shrink-0 opacity-80" />
        <span className="truncate">{tabLabels[value]}</span>
      </TabsTrigger>
    );
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(value) => {
        openDialog(value ? 'settings' : null);
      }}
    >
      <DialogContent className="flex h-[min(calc(620rem/14),85vh)] max-w-[min(calc(760rem/14),calc(100vw-2rem))] flex-col gap-0 p-0 sm:max-w-[min(calc(760rem/14),calc(100vw-2rem))]">
        <DialogTitle className="px-6 pt-5 pb-3">
          {t('nav.settings')}
        </DialogTitle>
        <DialogDescription className="sr-only">
          {pick({
            zh: '通用、外观与语言、联网搜索、引擎管理，以及服务连接、状态、Agent、模型配置与通知',
            en: 'General, appearance, web search, engines, server connection, status, agents, models and notifications',
          })}
        </DialogDescription>
        <Tabs
          value={tab}
          onValueChange={(value) => {
            const matched = SETTINGS_TABS.find((item) => item === value);
            if (matched) setTab(matched);
          }}
          orientation="vertical"
          className="flex min-h-0 flex-1 flex-row gap-0"
        >
          <TabsList className="h-full w-[calc(212rem/14)] shrink-0 flex-col items-stretch justify-start gap-0.5 overflow-y-auto rounded-none bg-transparent px-3 pb-3">
            {WORKSPACE_TABS.map(renderTrigger)}
            <div
              aria-hidden="true"
              className="my-2 h-px shrink-0 bg-border/80"
            />
            {SERVICE_TABS.map(renderTrigger)}
          </TabsList>
          <div className="min-h-0 flex-1 overflow-y-auto border-l border-border px-6 py-4">
            <TabsContent value="general">
              <GeneralSection />
            </TabsContent>
            <TabsContent value="appearance">
              <AppearanceSection />
            </TabsContent>
            <TabsContent value="search">
              <SearchSection />
            </TabsContent>
            <TabsContent value="engines">
              <EnginesSection />
            </TabsContent>
            <TabsContent value="connections">
              <ConnectionSection />
            </TabsContent>
            <TabsContent value="status">
              <StatusSection />
            </TabsContent>
            <TabsContent value="agents">
              <AgentsSection />
            </TabsContent>
            <TabsContent value="models">
              <ModelsSection />
            </TabsContent>
            <TabsContent value="notifications">
              <NotificationsSection />
            </TabsContent>
          </div>
        </Tabs>
        <div className="border-t border-border px-6 py-2 text-2xs text-muted-foreground">
          Ello App {env.appVersion}
          {version && ` · ${pick({ zh: '服务', en: 'Server' })} ${version}`}
        </div>
      </DialogContent>
    </Dialog>
  );
}
