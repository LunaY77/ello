import {
  Activity,
  ArrowLeft,
  BarChart3,
  Bell,
  Bot,
  Check,
  ChevronDown,
  Cpu,
  Folder,
  Globe,
  Keyboard,
  Layers,
  Plug,
  SlidersHorizontal,
  Sun,
  Terminal,
} from 'lucide-react';
import {
  useCallback,
  useMemo,
  useState,
  type ComponentType,
  type CSSProperties,
} from 'react';

import type { SettingsUsageShellProps } from './settings-usage-types';
import { SettingsUsageRedesign } from './SettingsUsageRedesign';

import { useMacTrafficLightInset } from '@/components/layouts';
import {
  REDESIGN_SETTINGS_GROUPS,
  RedesignSettingsNav,
  useRedesignI18n,
  type RedesignSettingsTabId,
} from '@/components/layouts/redesign';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

const NEUTRAL_FLOOR_STYLE = {
  '--bot-hue': '260',
  '--bot-chroma': '0',
} as CSSProperties;

const SETTINGS_SECTION_ICONS: Record<
  RedesignSettingsTabId,
  ComponentType<{ className?: string }>
> = {
  general: SlidersHorizontal,
  appearance: Sun,
  terminal: Terminal,
  workspaces: Folder,
  shortcuts: Keyboard,
  search: Globe,
  engines: Cpu,
  usage: BarChart3,
  models: Layers,
  agents: Bot,
  notifications: Bell,
  connections: Plug,
  status: Activity,
};

/**
 * 设置页内嵌「用量」组合外壳（复用 `RedesignSettingsNav` + 右侧 `--paper` 纸面）：
 * - 容器宽 `>= 960px`：左侧渲染完整 `272px` `RedesignSettingsNav`（选中「用量」），右侧独占全高 `--paper` 纸面；
 * - 容器宽 `< 960px`（含 `720px` 窄屏）：左侧导航平滑退让为顶部紧凑分区选择器（含 macOS 红绿灯避让区与动态分区图标，并接入 `useNativeBrowserOcclusion` 避让原生浏览器视口），右侧用量页独占全部宽度且零横向溢出。
 */
export function SettingsUsageShell({
  activeTab: controlledActiveTab,
  defaultActiveTab = 'usage',
  onSelectTab,
  onBack,
  simulateMacTrafficLights,
  usageProps,
  className,
  style,
}: SettingsUsageShellProps) {
  const { pick } = useRedesignI18n();
  const hasMacTrafficLights = useMacTrafficLightInset(simulateMacTrafficLights);
  const [uncontrolledTab, setUncontrolledTab] =
    useState<RedesignSettingsTabId>(defaultActiveTab);
  const [compactMenuOpen, setCompactMenuOpen] = useState(false);

  // 对称维护 Electron 原生 WebContentsView 遮罩避让计数
  useNativeBrowserOcclusion(compactMenuOpen);

  const activeTab = controlledActiveTab ?? uncontrolledTab;

  const handleSelectTab = useCallback(
    (tab: RedesignSettingsTabId) => {
      if (controlledActiveTab === undefined) {
        setUncontrolledTab(tab);
      }
      onSelectTab?.(tab);
    },
    [controlledActiveTab, onSelectTab],
  );

  const handleBack = useCallback(() => {
    onBack?.();
  }, [onBack]);

  const activeSection = useMemo(() => {
    for (const group of REDESIGN_SETTINGS_GROUPS) {
      const hit = group.items.find((item) => item.id === activeTab);
      if (hit) return hit;
    }
    return REDESIGN_SETTINGS_GROUPS[1]?.items[0];
  }, [activeTab]);

  const ActiveSectionIcon = SETTINGS_SECTION_ICONS[activeTab];
  const settingsLabel = pick({ zh: '设置', en: 'Settings' });
  const activeSectionLabel = pick(
    activeSection?.label ?? { zh: '用量', en: 'Usage' },
  );

  return (
    <div
      data-bot-floor=""
      data-testid="settings-usage-shell"
      style={{ ...NEUTRAL_FLOOR_STYLE, ...style }}
      className={cn(
        '@container/settings-shell relative h-full w-full overflow-hidden bg-floor text-foreground',
        className,
      )}
    >
      {/* 容器查询不能作用在声明 @container 的自身节点上，因此由直接子节点切换 flex-col / flex-row */}
      <div className="flex h-full w-full flex-col @[960px]/settings-shell:flex-row">
        {/* 宽屏左侧 272px 真实设置目录（< 960px 隐藏并由顶部紧凑栏接管） */}
        <div className="hidden h-full shrink-0 @[960px]/settings-shell:flex">
          <RedesignSettingsNav
            activeTab={activeTab}
            onSelectTab={handleSelectTab}
            onBack={handleBack}
            simulateMacTrafficLights={simulateMacTrafficLights}
          />
        </div>

        {/* 窄屏顶部紧凑分区选择器（< 960px 显示，兼容 macOS 76px 红绿灯安全区与 720px 桌面最小宽度） */}
        <div
          data-testid="settings-usage-compact-nav"
          data-mac-traffic-lights={hasMacTrafficLights ? 'true' : 'false'}
          className={cn(
            'app-drag-region flex h-[44px] shrink-0 items-center justify-between gap-2 pr-3 @[960px]/settings-shell:hidden',
            hasMacTrafficLights ? 'pl-[76px]' : 'pl-3',
          )}
        >
          <div className="app-no-drag flex min-w-0 items-center gap-1.5">
            <button
              type="button"
              data-testid="settings-usage-compact-back"
              onClick={handleBack}
              className="ello-press-subtle inline-flex h-[30px] items-center gap-1.5 rounded-[7px] px-2 text-[12.5px] font-semibold text-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.06]"
            >
              <ArrowLeft aria-hidden="true" className="size-3.5 shrink-0" />
              <span>{settingsLabel}</span>
            </button>

            <span
              aria-hidden="true"
              className="text-[12px] text-muted-foreground"
            >
              /
            </span>

            <DropdownMenu
              open={compactMenuOpen}
              onOpenChange={setCompactMenuOpen}
            >
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  data-testid="settings-usage-compact-section-trigger"
                  data-active-section={activeTab}
                  aria-label={`${pick({ zh: '切换设置分区', en: 'Switch settings section' })}: ${activeSectionLabel}`}
                  className="ello-press-subtle inline-flex h-[28px] max-w-[180px] items-center gap-1.5 rounded-[7px] bg-paper px-2.5 text-[12px] font-medium text-foreground shadow-[var(--paper-lift)] transition-colors duration-[120ms] hover:bg-popover"
                >
                  <ActiveSectionIcon
                    aria-hidden="true"
                    className="size-3.5 shrink-0 text-muted-foreground"
                  />
                  <span className="truncate">{activeSectionLabel}</span>
                  <ChevronDown
                    aria-hidden="true"
                    className="size-3 shrink-0 text-muted-foreground"
                  />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="min-w-[200px]">
                {REDESIGN_SETTINGS_GROUPS.map((group, gIdx) => (
                  <DropdownMenuGroup key={group.id}>
                    {gIdx > 0 ? <DropdownMenuSeparator /> : null}
                    <DropdownMenuLabel className="text-[11px] font-medium text-muted-foreground">
                      {pick(group.label)}
                    </DropdownMenuLabel>
                    {group.items.map((item) => {
                      const ItemIcon = SETTINGS_SECTION_ICONS[item.id];
                      return (
                        <DropdownMenuItem
                          key={item.id}
                          onSelect={() => {
                            handleSelectTab(item.id);
                          }}
                          className="justify-between gap-2 text-[12px]"
                        >
                          <span className="flex min-w-0 items-center gap-2">
                            <ItemIcon
                              aria-hidden="true"
                              className="size-3.5 shrink-0 text-muted-foreground"
                            />
                            <span className="truncate">{pick(item.label)}</span>
                          </span>
                          {activeTab === item.id ? (
                            <Check
                              aria-hidden="true"
                              className="size-3.5 shrink-0 text-primary"
                            />
                          ) : null}
                        </DropdownMenuItem>
                      );
                    })}
                  </DropdownMenuGroup>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>

        {/* 右侧全高 --paper 主纸面（无弹窗标题栏与关闭按钮） */}
        <main
          aria-label={activeSectionLabel}
          className="mx-[10px] mb-[10px] flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)] @[960px]/settings-shell:my-[10px] @[960px]/settings-shell:mr-[10px] @[960px]/settings-shell:ml-0"
        >
          {activeTab === 'usage' ? (
            <SettingsUsageRedesign {...usageProps} embeddedInShell />
          ) : (
            <div
              data-testid="settings-usage-other-tab-panel"
              className="flex flex-1 flex-col items-center justify-center gap-2.5 p-8 text-center"
            >
              <h1 className="text-[16px] font-semibold text-foreground">
                {activeSectionLabel}
              </h1>
              <p className="max-w-sm text-[12.5px] text-muted-foreground">
                {pick({
                  zh: '当前预览聚焦于「用量」分区，你可以随时切回查看完整用量看板。',
                  en: 'This preview focuses on the Usage section. Switch back anytime to inspect the full analytics sheet.',
                })}
              </p>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  handleSelectTab('usage');
                }}
              >
                {pick({ zh: '返回用量分区', en: 'Back to Usage' })}
              </Button>
            </div>
          )}
        </main>
      </div>
    </div>
  );
}
