import { AgentsSection } from './AgentsSection';
import { ConnectionSection } from './ConnectionSection';
import { ModelsSection } from './ModelsSection';
import { NotificationsSection } from './NotificationsSection';
import { StatusSection } from './StatusSection';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog';
import { Label } from '@/components/ui/label';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { env } from '@/config/env';
import { isDesktop } from '@/lib/platform';
import { FONT_SIZE, usePrefsStore, type Theme } from '@/store/prefs';
import { shellSelectors, useShellStore } from '@/store/shell';
import { SETTINGS_TABS, useUiStore, type SettingsTab } from '@/store/ui';

const THEMES: { value: Theme; label: string }[] = [
  { value: 'system', label: '跟随系统' },
  { value: 'light', label: '亮色' },
  { value: 'dark', label: '暗色' },
];

const TAB_LABELS: Record<SettingsTab, string> = {
  general: '通用',
  appearance: '外观与语言',
  search: '联网搜索',
  engines: '引擎管理',
  connections: '连接',
  status: '服务状态',
  agents: 'Agent',
  models: '模型配置',
  notifications: '通知',
};

/** 设置：外观与连接即改即生效；服务状态、Agent、模型配置是只读的页面。 */
export function SettingsDialog() {
  const open = useUiStore((state) => state.dialog === 'settings');
  const openDialog = useUiStore((state) => state.openDialog);
  const tab = useUiStore((state) => state.settingsTab);
  const setTab = useUiStore((state) => state.setSettingsTab);
  const version = useShellStore(shellSelectors.health)?.version ?? null;
  return (
    <Dialog
      open={open}
      onOpenChange={(value) => {
        openDialog(value ? 'settings' : null);
      }}
    >
      <DialogContent className="flex h-[min(calc(620rem/14),85vh)] max-w-[min(calc(760rem/14),calc(100vw-2rem))] flex-col gap-0 p-0 sm:max-w-[min(calc(760rem/14),calc(100vw-2rem))]">
        <DialogTitle className="px-6 pt-5 pb-3">设置</DialogTitle>
        <DialogDescription className="sr-only">
          外观、连接、通知，以及服务的状态、Agent 和模型配置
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
          <TabsList className="h-full w-[calc(180rem/14)] shrink-0 flex-col items-stretch justify-start gap-0.5 rounded-none bg-transparent px-3">
            {SETTINGS_TABS.map((value) => (
              <TabsTrigger
                key={value}
                value={value}
                className="h-8 flex-none justify-start data-[state=active]:bg-accent data-[state=active]:shadow-none"
              >
                {TAB_LABELS[value]}
              </TabsTrigger>
            ))}
          </TabsList>
          <div className="min-h-0 flex-1 overflow-y-auto border-l border-border px-6 py-4">
            <TabsContent value="appearance">
              <Appearance />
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
          {version && ` · 服务 ${version}`}
        </div>
      </DialogContent>
    </Dialog>
  );
}

function Appearance() {
  const desktop = isDesktop();
  const theme = usePrefsStore((state) => state.theme);
  const setTheme = usePrefsStore((state) => state.setTheme);
  const fontSize = usePrefsStore((state) => state.fontSize);
  const setFontSize = usePrefsStore((state) => state.setFontSize);
  return (
    <div className="flex flex-col gap-6 text-sm">
      <section className="flex flex-col gap-2">
        <h3 className="font-medium">主题</h3>
        <RadioGroup
          value={theme}
          onValueChange={(value) => {
            const matched = THEMES.find((item) => item.value === value);
            if (matched) setTheme(matched.value);
          }}
          aria-label="主题"
          className="gap-2"
        >
          {THEMES.map((item) => (
            <div key={item.value} className="flex items-center gap-2">
              <RadioGroupItem value={item.value} id={`theme-${item.value}`} />
              <Label htmlFor={`theme-${item.value}`} className="font-normal">
                {item.label}
              </Label>
            </div>
          ))}
        </RadioGroup>
      </section>
      {desktop && (
        <section className="flex flex-col gap-2">
          <h3 className="font-medium">界面字号</h3>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              aria-label="缩小字号"
              disabled={fontSize <= FONT_SIZE.min}
              onClick={() => {
                setFontSize(fontSize - 1);
              }}
            >
              A−
            </Button>
            <span className="w-12 text-center tabular-nums" aria-live="polite">
              {fontSize}px
            </span>
            <Button
              variant="outline"
              size="sm"
              aria-label="放大字号"
              disabled={fontSize >= FONT_SIZE.max}
              onClick={() => {
                setFontSize(fontSize + 1);
              }}
            >
              A+
            </Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={fontSize === FONT_SIZE.default}
              onClick={() => {
                setFontSize(FONT_SIZE.default);
              }}
            >
              恢复默认
            </Button>
          </div>
        </section>
      )}
    </div>
  );
}
