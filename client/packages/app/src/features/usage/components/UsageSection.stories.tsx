import type { Meta, StoryObj } from '@storybook/react-vite';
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
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type CSSProperties,
} from 'react';

import {
  createEmptyUsageSectionReport,
  filterUsageSectionReport,
} from '../model/usage-mappers';

import type {
  UsageBotOption,
  UsageHeatmapCell,
  UsageLimitItem,
  UsageSectionActivityCalendar,
  UsageSectionDailyPoint,
  UsageSectionProps,
  UsageSectionReport,
  UsageSectionWindow,
} from './usage-section-types';
import {
  classifyHeatmapLevel,
  formatAxisDateLabel,
  normalizeShares,
} from './usage-view-helpers';
import { UsageSection } from './UsageSection';

import { useMacTrafficLightInset } from '@/components/layouts';
import {
  REDESIGN_SETTINGS_GROUPS,
  RedesignLocaleContext,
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
import type { HarnessId } from '@/lib/api';
import type { Locale } from '@/lib/i18n';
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

interface UsageSettingsPreviewShellProps {
  readonly activeTab?: RedesignSettingsTabId;
  readonly defaultActiveTab?: RedesignSettingsTabId;
  readonly onSelectTab?: (tab: RedesignSettingsTabId) => void;
  readonly onBack?: () => void;
  readonly simulateMacTrafficLights?: boolean;
  readonly usageProps: UsageSectionProps;
  readonly className?: string;
  readonly style?: CSSProperties;
}

/**
 * Story 预览外壳：左侧设置导航 + 右侧 `--paper` 纸面中的 `UsageSection`，
 * 仅用于在 Storybook 中演示宽屏与 720px 窄屏的设置页内嵌效果。
 */
function UsageSettingsPreviewShell({
  activeTab: controlledActiveTab,
  defaultActiveTab = 'usage',
  onSelectTab,
  onBack,
  simulateMacTrafficLights,
  usageProps,
  className,
  style,
}: UsageSettingsPreviewShellProps) {
  const { pick } = useRedesignI18n();
  const hasMacTrafficLights = useMacTrafficLightInset(simulateMacTrafficLights);
  const [uncontrolledTab, setUncontrolledTab] =
    useState<RedesignSettingsTabId>(defaultActiveTab);
  const [compactMenuOpen, setCompactMenuOpen] = useState(false);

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
      data-testid="usage-preview-shell"
      style={{ ...NEUTRAL_FLOOR_STYLE, ...style }}
      className={cn(
        '@container/settings-shell relative h-full w-full overflow-hidden bg-floor text-foreground',
        className,
      )}
    >
      <div className="flex h-full w-full flex-col @[960px]/settings-shell:flex-row">
        <div className="hidden h-full shrink-0 @[960px]/settings-shell:flex">
          <RedesignSettingsNav
            activeTab={activeTab}
            onSelectTab={handleSelectTab}
            onBack={handleBack}
            simulateMacTrafficLights={simulateMacTrafficLights}
          />
        </div>

        <div
          data-testid="usage-preview-compact-nav"
          data-mac-traffic-lights={hasMacTrafficLights ? 'true' : 'false'}
          className={cn(
            'app-drag-region flex h-[44px] shrink-0 items-center justify-between gap-2 pr-3 @[960px]/settings-shell:hidden',
            hasMacTrafficLights ? 'pl-[76px]' : 'pl-3',
          )}
        >
          <div className="app-no-drag flex min-w-0 items-center gap-1.5">
            <button
              type="button"
              onClick={handleBack}
              className="ello-press-subtle inline-flex h-[30px] items-center gap-1.5 rounded-[var(--radius-sm)] px-2 text-xs font-semibold text-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.06]"
            >
              <ArrowLeft aria-hidden="true" className="size-3.5 shrink-0" />
              <span>{settingsLabel}</span>
            </button>

            <span aria-hidden="true" className="text-xs text-muted-foreground">
              /
            </span>

            <DropdownMenu
              open={compactMenuOpen}
              onOpenChange={setCompactMenuOpen}
            >
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  data-active-section={activeTab}
                  aria-label={`${pick({ zh: '切换设置分区', en: 'Switch settings section' })}: ${activeSectionLabel}`}
                  className="ello-press-subtle inline-flex h-[28px] max-w-[180px] items-center gap-1.5 rounded-[var(--radius-sm)] bg-paper px-2.5 text-xs font-medium text-foreground shadow-[var(--paper-lift)] transition-colors duration-[120ms] hover:bg-popover"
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
                    <DropdownMenuLabel className="text-2xs font-medium text-muted-foreground">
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
                          className="justify-between gap-2 text-xs"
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

        <main
          aria-label={activeSectionLabel}
          className="mx-[10px] mb-[10px] flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)] @[960px]/settings-shell:my-[10px] @[960px]/settings-shell:mr-[10px] @[960px]/settings-shell:ml-0"
        >
          {activeTab === 'usage' ? (
            <UsageSection {...usageProps} embeddedInShell />
          ) : (
            <div className="flex flex-1 flex-col items-center justify-center gap-2.5 p-8 text-center">
              <h1 className="text-lg font-semibold text-foreground">
                {activeSectionLabel}
              </h1>
              <p className="max-w-sm text-xs text-muted-foreground">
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

/** 生成确定性 44 周（308 天）活跃度热力图数据（零随机抖动，截断日期为 2026-12-23）。 */
function buildDeterministicHeatmap(weeks = 44): UsageSectionActivityCalendar {
  const totalDays = weeks * 7;
  const endMs = Date.parse('2026-12-23T00:00:00Z');
  const startMs = endMs - (totalDays - 1) * 86_400_000;
  const cells: UsageHeatmapCell[] = [];
  let activeDays = 0;

  for (let idx = 0; idx < totalDays; idx += 1) {
    const w = Math.floor(idx / 7);
    const d = idx % 7;
    const dateObj = new Date(startMs + idx * 86_400_000);
    const isoDate = dateObj.toISOString().slice(0, 10);
    const hash = (((idx * 37 + w * 13 + d * 7) * 2654435761) >>> 24) & 0xff;
    const isWeekend = d === 0 || d === 6;
    const isRecent = w >= weeks - 2;

    let rawTokens: number;
    if (isRecent && d <= 5) {
      rawTokens = ((hash % 4) + 2) * 620_000;
    } else if (isWeekend) {
      rawTokens = hash % 10 < 6 ? 0 : ((hash % 2) + 1) * 410_000;
    } else {
      rawTokens = hash % 10 < 2 ? 0 : ((hash % 5) + 1) * 580_000;
    }

    const level = classifyHeatmapLevel(rawTokens, 3_100_000);
    const sessions = level === 0 ? 0 : level + (hash % 3);
    const runs = sessions * 5;
    const costUsd = Number(((rawTokens / 1_000_000) * 0.9).toFixed(2));
    if (sessions > 0) activeDays += 1;

    cells.push({
      date: isoDate,
      monthIndex: dateObj.getUTCMonth(),
      weekIndex: w,
      dayOfWeek: dateObj.getUTCDay(),
      level,
      sessions,
      runs,
      tokens: rawTokens,
      costUsd,
    });
  }

  return {
    weeks,
    activeDays,
    currentStreak: 12,
    cells,
  };
}

/** 构造确定性每日趋势序列（按窗口长度 2 / 7 / 30 / 90 天缩放）。 */
function buildDeterministicDaily(
  window: UsageSectionWindow,
): UsageSectionDailyPoint[] {
  const daysByWindow: Record<UsageSectionWindow, number> = {
    '24h': 2,
    '7d': 7,
    '30d': 30,
    '90d': 90,
  };
  const count = daysByWindow[window];
  const endMs = Date.parse('2026-12-23T00:00:00Z');
  const startMs = endMs - (count - 1) * 86_400_000;
  const out: UsageSectionDailyPoint[] = [];

  for (let i = 0; i < count; i += 1) {
    const isoDate = new Date(startMs + i * 86_400_000)
      .toISOString()
      .slice(0, 10);
    const progress = count > 1 ? i / (count - 1) : 1;
    const trend = 0.25 + 0.75 * progress;
    const ripple = 0.82 + 0.18 * Math.sin(i * 0.9 + 0.4);
    const peakBoost = i === Math.floor(count * 0.8) ? 1.55 : 1;

    const claudeCost = Number((1.65 * trend * ripple * peakBoost).toFixed(2));
    const agyCost = Number(
      (
        0.92 *
        (0.3 + 0.7 * progress) *
        (0.85 + 0.15 * Math.cos(i * 0.7)) *
        peakBoost
      ).toFixed(2),
    );
    const codexCost = Number(
      (
        0.42 *
        (0.2 + 0.8 * progress) *
        (0.88 + 0.12 * Math.sin(i * 0.5 + 1.2))
      ).toFixed(2),
    );
    const totalCost = Number((claudeCost + agyCost + codexCost).toFixed(2));

    const claudeTokens = Math.round(claudeCost * 1_120_000);
    const agyTokens = Math.round(agyCost * 1_080_000);
    const codexTokens = Math.round(codexCost * 1_200_000);
    const totalTokens = claudeTokens + agyTokens + codexTokens;

    out.push({
      date: isoDate,
      label: formatAxisDateLabel(isoDate),
      sessions: Math.max(1, Math.round(totalCost * 1.4)),
      runs: Math.max(2, Math.round(totalCost * 8.5)),
      costUsd: totalCost,
      cacheSavingsUsd: Number((totalCost * 0.38).toFixed(2)),
      tokens: totalTokens,
      costByHarness: {
        claude: claudeCost,
        agy: agyCost,
        codex: codexCost,
      },
      tokensByHarness: {
        claude: claudeTokens,
        agy: agyTokens,
        codex: codexTokens,
      },
    });
  }

  return out;
}

const DEFAULT_LIMITS: readonly UsageLimitItem[] = [
  {
    id: 'global:concurrent',
    harness: null,
    windowLabel: 'Concurrency',
    used: 2,
    limit: 6,
    unit: 'concurrent_runs',
    usedPercent: 33,
    resetsIn: '—',
  },
  {
    id: 'agy:gemini-pool',
    harness: 'agy',
    windowLabel: 'Gemini Pool',
    used: 36,
    limit: 100,
    unit: 'quota_percent',
    usedPercent: 36,
    resetsIn: '3h 15m',
  },
  {
    id: 'claude:5h-window',
    harness: 'claude',
    windowLabel: '5h Window',
    used: 82,
    limit: 100,
    unit: 'quota_percent',
    usedPercent: 82,
    resetsIn: '45m',
  },
];

const SAMPLE_HEATMAP = buildDeterministicHeatmap(44);

const SAMPLE_BOTS_ZH: readonly UsageBotOption[] = [
  { id: 'bot-lead', name: '主控', avatar: 'preset:lead' },
  { id: 'bot-backend', name: '后端', avatar: 'preset:backend' },
  { id: 'bot-frontend', name: '前端', avatar: 'preset:frontend' },
  { id: 'bot-designer', name: '设计', avatar: 'preset:designer' },
  { id: 'bot-docs', name: '文档', avatar: 'preset:studio' },
];

const SAMPLE_BOTS_EN: readonly UsageBotOption[] = [
  { id: 'bot-lead', name: 'Lead', avatar: 'preset:lead' },
  { id: 'bot-backend', name: 'Backend', avatar: 'preset:backend' },
  { id: 'bot-frontend', name: 'Frontend', avatar: 'preset:frontend' },
  { id: 'bot-designer', name: 'Designer', avatar: 'preset:designer' },
  { id: 'bot-docs', name: 'Docs', avatar: 'preset:studio' },
];

function getSampleBots(locale: Locale): readonly UsageBotOption[] {
  return locale === 'en' ? SAMPLE_BOTS_EN : SAMPLE_BOTS_ZH;
}

/** 按四档真实时间窗口（`24h | 7d | 30d | 90d`）与当前语言生成数学完全自洽的演示报告。 */
function buildSampleReport(
  window: UsageSectionWindow,
  locale: Locale = 'zh-CN',
): UsageSectionReport {
  const sampleBots = getSampleBots(locale);
  const botNameOf = (id: string, fallback: string) =>
    sampleBots.find((b) => b.id === id)?.name ?? fallback;
  const scaleByWindow: Record<UsageSectionWindow, number> = {
    '24h': 0.08,
    '7d': 0.32,
    '30d': 1,
    '90d': 2.75,
  };
  const scale = scaleByWindow[window];

  const input = Math.round(9_600_000 * scale);
  const cacheRead = Math.round(28_600_000 * scale);
  const cacheWrite = Math.round(1_850_000 * scale);
  const output = Math.round(2_750_000 * scale);
  const totalTokens = input + cacheRead + cacheWrite + output;

  const claudeCost = Number((21.8 * scale).toFixed(2));
  const agyCost = Number((11.42 * scale).toFixed(2));
  const codexCost = Number((5.2 * scale).toFixed(2));
  const netSpendUsd = Number((claudeCost + agyCost + codexCost).toFixed(2));
  const cacheSavingsUsd = Number((14.6 * scale).toFixed(2));

  const claudeTokens = Math.round(24_000_000 * scale);
  const agyTokens = Math.round(12_600_000 * scale);
  const codexTokens = Math.max(0, totalTokens - claudeTokens - agyTokens);

  const costShares = normalizeShares([claudeCost, agyCost, codexCost]);
  const tokenShares = normalizeShares([claudeTokens, agyTokens, codexTokens]);

  return {
    window,
    totalSessions: Math.max(2, Math.round(48 * scale)),
    totalRuns: Math.max(9, Math.round(312 * scale)),
    netSpendUsd,
    cacheSavingsUsd,
    tokens: {
      input,
      output,
      cacheRead,
      cacheWrite,
      total: totalTokens,
    },
    providers: [
      {
        harness: 'claude',
        sessions: Math.max(1, Math.round(24 * scale)),
        runs: Math.max(4, Math.round(162 * scale)),
        costUsd: claudeCost,
        costShare: costShares[0] ?? 0,
        tokens: claudeTokens,
        tokenShare: tokenShares[0] ?? 0,
      },
      {
        harness: 'agy',
        sessions: Math.max(1, Math.round(15 * scale)),
        runs: Math.max(3, Math.round(96 * scale)),
        costUsd: agyCost,
        costShare: costShares[1] ?? 0,
        tokens: agyTokens,
        tokenShare: tokenShares[1] ?? 0,
      },
      {
        harness: 'codex',
        sessions: Math.max(1, Math.round(9 * scale)),
        runs: Math.max(2, Math.round(54 * scale)),
        costUsd: codexCost,
        costShare: costShares[2] ?? 0,
        tokens: codexTokens,
        tokenShare: tokenShares[2] ?? 0,
      },
    ],
    daily: buildDeterministicDaily(window),
    byModel: [
      {
        id: 'model:claude:claude-sonnet-4-5',
        model: 'claude-sonnet-4-5',
        harness: 'claude',
        sessions: Math.max(1, Math.round(19 * scale)),
        runs: Math.max(4, Math.round(128 * scale)),
        costUsd: Number((16.4 * scale).toFixed(2)),
        cacheSavingsUsd: Number((7.2 * scale).toFixed(2)),
        inputTokens: Math.round(4_300_000 * scale),
        outputTokens: Math.round(1_250_000 * scale),
        cacheReadTokens: Math.round(12_850_000 * scale),
        cacheWriteTokens: Math.round(800_000 * scale),
        totalTokens: Math.round(19_200_000 * scale),
      },
      {
        id: 'model:agy:gemini-3-pro',
        model: 'gemini-3-pro',
        harness: 'agy',
        sessions: Math.max(1, Math.round(15 * scale)),
        runs: Math.max(3, Math.round(96 * scale)),
        costUsd: agyCost,
        cacheSavingsUsd: Number((4.1 * scale).toFixed(2)),
        inputTokens: Math.round(2_800_000 * scale),
        outputTokens: Math.round(820_000 * scale),
        cacheReadTokens: Math.round(8_420_000 * scale),
        cacheWriteTokens: Math.round(560_000 * scale),
        totalTokens: agyTokens,
      },
      {
        id: 'model:claude:claude-opus-4-5',
        model: 'claude-opus-4-5',
        harness: 'claude',
        sessions: Math.max(1, Math.round(5 * scale)),
        runs: Math.max(1, Math.round(34 * scale)),
        costUsd: Number((5.4 * scale).toFixed(2)),
        cacheSavingsUsd: Number((2.1 * scale).toFixed(2)),
        inputTokens: Math.round(1_050_000 * scale),
        outputTokens: Math.round(310_000 * scale),
        cacheReadTokens: Math.round(3_210_000 * scale),
        cacheWriteTokens: Math.round(230_000 * scale),
        totalTokens: Math.round(4_800_000 * scale),
      },
      {
        id: 'model:codex:gpt-5.3-codex',
        model: 'gpt-5.3-codex',
        harness: 'codex',
        sessions: Math.max(1, Math.round(9 * scale)),
        runs: Math.max(2, Math.round(54 * scale)),
        costUsd: codexCost,
        cacheSavingsUsd: Number((1.2 * scale).toFixed(2)),
        inputTokens: Math.round(1_450_000 * scale),
        outputTokens: Math.round(370_000 * scale),
        cacheReadTokens: Math.round(4_120_000 * scale),
        cacheWriteTokens: Math.round(260_000 * scale),
        totalTokens: codexTokens,
      },
    ],
    byBot: [
      {
        botId: 'bot-lead',
        botName: botNameOf('bot-lead', 'Lead'),
        avatar: 'preset:lead',
        sessions: Math.max(1, Math.round(14 * scale)),
        runs: Math.max(3, Math.round(96 * scale)),
        costUsd: Number((14.8 * scale).toFixed(2)),
        cacheSavingsUsd: Number((5.6 * scale).toFixed(2)),
        inputTokens: Math.round(3_680_000 * scale),
        outputTokens: Math.round(1_060_000 * scale),
        cacheReadTokens: Math.round(10_960_000 * scale),
        cacheWriteTokens: Math.round(700_000 * scale),
        totalTokens: Math.round(16_400_000 * scale),
      },
      {
        botId: 'bot-backend',
        botName: botNameOf('bot-backend', 'Backend'),
        avatar: 'preset:backend',
        sessions: Math.max(1, Math.round(12 * scale)),
        runs: Math.max(2, Math.round(82 * scale)),
        costUsd: Number((10.9 * scale).toFixed(2)),
        cacheSavingsUsd: Number((4.1 * scale).toFixed(2)),
        inputTokens: Math.round(2_710_000 * scale),
        outputTokens: Math.round(780_000 * scale),
        cacheReadTokens: Math.round(8_090_000 * scale),
        cacheWriteTokens: Math.round(520_000 * scale),
        totalTokens: Math.round(12_100_000 * scale),
      },
      {
        botId: 'bot-frontend',
        botName: botNameOf('bot-frontend', 'Frontend'),
        avatar: 'preset:frontend',
        sessions: Math.max(1, Math.round(11 * scale)),
        runs: Math.max(2, Math.round(71 * scale)),
        costUsd: Number((7.82 * scale).toFixed(2)),
        cacheSavingsUsd: Number((3.0 * scale).toFixed(2)),
        inputTokens: Math.round(2_060_000 * scale),
        outputTokens: Math.round(590_000 * scale),
        cacheReadTokens: Math.round(6_150_000 * scale),
        cacheWriteTokens: Math.round(400_000 * scale),
        totalTokens: Math.round(9_200_000 * scale),
      },
      {
        botId: 'bot-designer',
        botName: botNameOf('bot-designer', 'Designer'),
        avatar: 'preset:designer',
        sessions: Math.max(1, Math.round(7 * scale)),
        runs: Math.max(1, Math.round(41 * scale)),
        costUsd: Number((3.4 * scale).toFixed(2)),
        cacheSavingsUsd: Number((1.3 * scale).toFixed(2)),
        inputTokens: Math.round(810_000 * scale),
        outputTokens: Math.round(230_000 * scale),
        cacheReadTokens: Math.round(2_410_000 * scale),
        cacheWriteTokens: Math.round(150_000 * scale),
        totalTokens: Math.round(3_600_000 * scale),
      },
      {
        botId: 'bot-docs',
        botName: botNameOf('bot-docs', 'Docs'),
        avatar: 'preset:studio',
        sessions: Math.max(1, Math.round(4 * scale)),
        runs: Math.max(1, Math.round(22 * scale)),
        costUsd: Number((1.5 * scale).toFixed(2)),
        cacheSavingsUsd: Number((0.6 * scale).toFixed(2)),
        inputTokens: Math.round(340_000 * scale),
        outputTokens: Math.round(90_000 * scale),
        cacheReadTokens: Math.round(990_000 * scale),
        cacheWriteTokens: Math.round(80_000 * scale),
        totalTokens: Math.round(1_500_000 * scale),
      },
    ],
    activity: SAMPLE_HEATMAP,
    limits: DEFAULT_LIMITS,
  };
}

/** 构造英文长模型名与长 Bot 名报告（用于 720px 窄屏溢出压力测试）。 */
function buildLongEnglishReport(): UsageSectionReport {
  const base = buildSampleReport('30d', 'en');
  const longModelNames = [
    'anthropic/claude-opus-4-5-20251101-extended-thinking-preview',
    'google/gemini-3-pro-experimental-1m-context-window',
    'anthropic/claude-sonnet-4-5-prompt-caching-enterprise',
    'openai/gpt-5.3-codex-autonomous-refactoring-high',
  ] as const;
  const longBotNames = [
    'Principal Architecture & Release Coordinator',
    'Distributed Systems & SQLite WAL Engineer',
    'Cross-Platform Electron Frontend Specialist',
    'Accessibility & Design Systems Verifier',
  ] as const;

  return {
    ...base,
    byModel: base.byModel.map((item, idx) => ({
      ...item,
      model: longModelNames[idx] ?? item.model,
    })),
    byBot: base.byBot.slice(0, longBotNames.length).map((item, idx) => ({
      ...item,
      botName: longBotNames[idx] ?? item.botName,
    })),
  };
}

function InteractiveShellStory() {
  const { locale } = useRedesignI18n();
  const [window, setWindow] = useState<UsageSectionWindow>('30d');
  const [botFilter, setBotFilter] = useState<string>('all');
  const [harnessFilter, setHarnessFilter] = useState<HarnessId | 'all'>('all');
  const [refreshing, setRefreshing] = useState(false);
  const timerRef = useRef<ReturnType<typeof globalThis.setTimeout> | null>(
    null,
  );

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        globalThis.clearTimeout(timerRef.current);
      }
    };
  }, []);

  const bots = useMemo(() => getSampleBots(locale), [locale]);
  const baseReport = useMemo(
    () => buildSampleReport(window, locale),
    [window, locale],
  );
  const filteredReport = useMemo(
    () =>
      filterUsageSectionReport(baseReport, {
        botFilter,
        harnessFilter,
      }),
    [baseReport, botFilter, harnessFilter],
  );

  const handleRefresh = useCallback(() => {
    setRefreshing(true);
    if (timerRef.current !== null) {
      globalThis.clearTimeout(timerRef.current);
    }
    timerRef.current = globalThis.setTimeout(() => {
      setRefreshing(false);
      timerRef.current = null;
    }, 360);
  }, []);

  return (
    <div className="h-[950px] w-[1240px] max-w-full overflow-hidden rounded-[var(--radius-paper)] border border-border shadow-lg">
      <UsageSettingsPreviewShell
        simulateMacTrafficLights
        usageProps={{
          report: filteredReport,
          bots,
          window,
          onWindowChange: setWindow,
          botFilter,
          onBotFilterChange: setBotFilter,
          harnessFilter,
          onHarnessFilterChange: setHarnessFilter,
          refreshing,
          onRefresh: handleRefresh,
        }}
      />
    </div>
  );
}

function StandaloneFullReportStory() {
  const { locale } = useRedesignI18n();
  const bots = useMemo(() => getSampleBots(locale), [locale]);
  const report = useMemo(() => buildSampleReport('30d', locale), [locale]);
  return (
    <div className="flex h-[950px] w-[1020px] max-w-full flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor p-[10px] shadow-lg">
      <UsageSection report={report} bots={bots} />
    </div>
  );
}

function ZeroUsageEmptyStory() {
  const { locale } = useRedesignI18n();
  const bots = useMemo(() => getSampleBots(locale), [locale]);
  return (
    <div className="flex h-[680px] w-[1020px] max-w-full flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor p-[10px] shadow-lg">
      <UsageSection
        report={createEmptyUsageSectionReport(
          '30d',
          DEFAULT_LIMITS.slice(0, 1),
        )}
        bots={bots}
      />
    </div>
  );
}

function FilteredEmptyInteractiveStory() {
  const { locale } = useRedesignI18n();
  const [window, setWindow] = useState<UsageSectionWindow>('7d');
  const [botFilter, setBotFilter] = useState<string>('bot-docs');
  const [harnessFilter, setHarnessFilter] = useState<HarnessId | 'all'>(
    'native',
  );
  const bots = useMemo(() => getSampleBots(locale), [locale]);

  const report = useMemo(() => {
    if (botFilter === 'bot-docs' && harnessFilter === 'native') {
      return createEmptyUsageSectionReport(window, DEFAULT_LIMITS.slice(0, 1));
    }
    return filterUsageSectionReport(buildSampleReport(window, locale), {
      botFilter,
      harnessFilter,
    });
  }, [window, locale, botFilter, harnessFilter]);

  return (
    <div className="flex h-[740px] w-[1040px] max-w-full flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor p-[10px] shadow-lg">
      <UsageSection
        report={report}
        bots={bots}
        window={window}
        onWindowChange={setWindow}
        botFilter={botFilter}
        onBotFilterChange={setBotFilter}
        harnessFilter={harnessFilter}
        onHarnessFilterChange={setHarnessFilter}
      />
    </div>
  );
}

function LoadingSkeletonStory() {
  const { locale } = useRedesignI18n();
  const bots = useMemo(() => getSampleBots(locale), [locale]);
  return (
    <div className="flex h-[860px] w-[1020px] max-w-full flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor p-[10px] shadow-lg">
      <UsageSection
        report={createEmptyUsageSectionReport('30d')}
        bots={bots}
        loading
      />
    </div>
  );
}

function ErrorRetryInteractiveStory() {
  const { locale } = useRedesignI18n();
  const [failed, setFailed] = useState(true);
  const bots = useMemo(() => getSampleBots(locale), [locale]);
  const report = useMemo(() => buildSampleReport('30d', locale), [locale]);

  return (
    <div className="flex h-[740px] w-[1040px] max-w-full flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border bg-floor p-[10px] shadow-lg">
      <UsageSection
        report={report}
        bots={bots}
        error={
          failed
            ? 'GET /v1/usage returned 503: SQLite usage ledger temporarily locked'
            : null
        }
        onRetry={() => {
          setFailed(false);
        }}
        onRefresh={() => {
          setFailed(false);
        }}
      />
    </div>
  );
}

const meta = {
  title: 'Settings/UsageSection',
  component: UsageSection,
  parameters: {
    layout: 'padded',
  },
} satisfies Meta<typeof UsageSection>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 1. 完整设置外壳联动：左侧 272px 设置导航选中「用量」+ 右侧宽屏可交互用量页。 */
export const InSettingsShellInteractive: Story = {
  render: () => <InteractiveShellStory />,
};

/** 2. 独立宽屏用量主面板（无侧栏），便于专注审查 4 层图表节奏与双主题防融边层次。 */
export const StandaloneFullReport: Story = {
  render: () => <StandaloneFullReportStory />,
};

/** 3. 全新工作区零用量空态（无误导重置筛选钮，下方保留实时并发槽位限额）。 */
export const ZeroUsageEmptyState: Story = {
  render: () => <ZeroUsageEmptyStory />,
};

/** 4. 筛选无匹配空态（附可点击「重置筛选」一键恢复完整账本）。 */
export const FilteredEmptyState: Story = {
  render: () => <FilteredEmptyInteractiveStory />,
};

/** 5. 加载骨架态（保留真实页头与筛选条，下方 4 层等高占位避免跳动）。 */
export const LoadingSkeletonState: Story = {
  render: () => <LoadingSkeletonStory />,
};

/** 6. 接口报错重试态（含真实错误说明与可点击「重试」恢复完整报告）。 */
export const ErrorRetryState: Story = {
  render: () => <ErrorRetryInteractiveStory />,
};

/** 7. 720px 窄屏退让与英文长模型名/Bot 名零横向溢出验证。 */
export const Narrow720pxResponsive: Story = {
  render: () => {
    const report = buildLongEnglishReport();
    const longBots: UsageBotOption[] = report.byBot.map((b) => ({
      id: b.botId,
      name: b.botName,
      avatar: b.avatar,
    }));
    return (
      <RedesignLocaleContext.Provider value="en">
        <div className="h-[880px] w-[720px] max-w-full overflow-hidden rounded-[var(--radius-paper)] border border-border shadow-lg">
          <UsageSettingsPreviewShell
            simulateMacTrafficLights={false}
            usageProps={{
              report,
              bots: longBots,
            }}
          />
        </div>
      </RedesignLocaleContext.Provider>
    );
  },
};
