import { AlertTriangle, Bell, BellOff, Loader2, RefreshCw } from 'lucide-react';
import { useMemo, useState } from 'react';
import { toast } from 'sonner';

import { useShell } from '../model/context';
import { queryKeys } from '../model/query-keys';
import {
  useAgyQuota,
  useHarnesses,
  useSession,
  useUsage,
} from '../model/use-queries';

import { AgyQuotaPopover } from './AgyQuotaPopover';

import { Breathing } from '@/components/status';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { Switch } from '@/components/ui/switch';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type { AgyQuotaSnapshot, Health } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { healthReasons, openReason } from '@/lib/health';
import { shortcutText } from '@/lib/keymap';
import { logger } from '@/lib/logger';
import { useConnectionView } from '@/store/connection';
import { getOverlaysActions } from '@/store/overlays';
import {
  untilTomorrowMorningIso,
  useDndPrefs,
  useIsDndActive,
  usePrefsActions,
} from '@/store/prefs';
import { cn } from '@/utils/cn';
import { formatTokens } from '@/utils/format';

const FOCUS_RING =
  'focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring';

export interface ShellStatusProps {
  /** 当前活跃会话 ID（用于实时订阅 `context.updated` 驱动的上下文占用百分比）。 */
  sessionId?: string | null;
  /** 供 Storybook 覆盖占用率百分比（0–100，null 表示加载/未知）。 */
  quotaPercentOverride?: number | null;
  /** 供 Storybook / 单测覆盖左下角 Antigravity 分组额度池快照（传 `null` 隐藏芯片）。 */
  agyQuotaOverride?: AgyQuotaSnapshot | null;
  /** 供 Storybook 覆盖连接阶段。 */
  connectionPhaseOverride?:
    'live' | 'degraded' | 'reconnecting' | 'disconnected';
  /** 供 Storybook 覆盖运行任务数。 */
  runningCountOverride?: number;
  /** 供 Storybook 覆盖降级原因短文案（避免被 ConnectionProvider 竞态覆盖）。 */
  degradedReasonOverride?: string;
}

function addMinutesIso(minutes: number): string {
  return new Date(Date.now() + minutes * 60_000).toISOString();
}

/**
 * C07 · 24px 极低存在感底部 StatusBar（独立升级 ShellStatus.tsx）：
 * - 左侧：配额微芯片（点击开 UsageRoster ⌘U，>=90% 琥珀预警，100% 红警）+ 刷新钮
 * - 右侧：守护进程连接四态（保留 healthReasons 诊断跳转）+ 素色 Q8 DND 快速触发器
 */
export function ShellStatus({
  sessionId = null,
  quotaPercentOverride,
  agyQuotaOverride,
  connectionPhaseOverride,
  runningCountOverride,
  degradedReasonOverride,
}: ShellStatusProps) {
  const { locale, pick } = useI18n();
  const connection = useConnectionView();
  const shell = useShell();
  const usageQuery = useUsage();
  const harnessesQuery = useHarnesses();
  const agyInstalled = harnessesQuery.byId.get('agy')?.installed ?? false;
  const shouldFetchAgyQuota =
    agyQuotaOverride === undefined && shell !== null && agyInstalled;
  const agyQuotaQuery = useAgyQuota(shouldFetchAgyQuota);
  const sessionQuery = useSession(sessionId);
  const dnd = useDndPrefs();
  const dndActive = useIsDndActive();
  const setDnd = usePrefsActions().setDnd;

  const [refreshing, setRefreshing] = useState(false);
  const [agyRefreshing, setAgyRefreshing] = useState(false);
  const [dndOpen, setDndOpen] = useState(false);

  // 状态栏 DND 浮层展开期间避让 Electron 原生浏览器 WebContentsView
  useNativeBrowserOcclusion(dndOpen);

  const health: Health | null = connection.health;
  const effectivePhase: 'live' | 'degraded' | 'reconnecting' | 'disconnected' =
    useMemo(() => {
      if (connectionPhaseOverride) return connectionPhaseOverride;
      if (connection.phase === 'live') {
        if (health?.status === 'degraded' || health?.status === 'draining') {
          return 'degraded';
        }
        return 'live';
      }
      if (
        connection.phase === 'connecting' ||
        (connection.phase === 'offline' && connection.everLive)
      ) {
        return 'reconnecting';
      }
      return 'disconnected';
    }, [
      connection.everLive,
      connection.phase,
      connectionPhaseOverride,
      health?.status,
    ]);

  const running =
    runningCountOverride ??
    (effectivePhase === 'live' ? (health?.active_runs ?? 0) : 0);

  const reasons = useMemo(
    () =>
      effectivePhase === 'degraded' && health ? healthReasons(health) : [],
    [effectivePhase, health],
  );

  const sessionContext = sessionQuery.data?.context ?? null;
  const contextPercent = useMemo<number | null>(() => {
    if (!sessionContext || sessionContext.window <= 0) return null;
    if (
      typeof sessionContext.tokens !== 'number' ||
      !Number.isFinite(sessionContext.tokens)
    ) {
      return null;
    }
    return Math.min(
      100,
      Math.max(
        0,
        Math.round((sessionContext.tokens / sessionContext.window) * 100),
      ),
    );
  }, [sessionContext]);

  const effectiveAgyQuota: AgyQuotaSnapshot | null =
    agyQuotaOverride !== undefined
      ? agyQuotaOverride
      : (agyQuotaQuery.data ?? null);
  const showAgyQuotaChip =
    agyQuotaOverride !== undefined
      ? agyQuotaOverride !== null
      : (effectivePhase === 'live' || effectivePhase === 'degraded') &&
        (agyInstalled ||
          (effectiveAgyQuota !== null &&
            effectiveAgyQuota.status !== 'unavailable'));

  // 计算左侧占用率：优先响应当前活跃会话实时上下文水位（消费 context.updated），无上下文或为 0 时回退账户配额。
  // 当专属 `<AgyQuotaChip />` 已展示时过滤掉 `unit === 'quota_percent'`，避免在 24px 底栏重复展示 AGY 百分比或泄露亮琥珀告警色。
  const quotaPercent = useMemo<number | null>(() => {
    if (quotaPercentOverride !== undefined) return quotaPercentOverride;
    if (effectivePhase !== 'live' && effectivePhase !== 'degraded') return null;
    if (contextPercent !== null && contextPercent > 0) {
      return contextPercent;
    }
    const rawLimits = usageQuery.data?.limits;
    const limits = showAgyQuotaChip
      ? rawLimits?.filter((item) => item.unit !== 'quota_percent')
      : rawLimits;
    if (!limits || limits.length === 0) {
      return contextPercent;
    }
    let maxPct = 0;
    for (const item of limits) {
      if (
        typeof item.used_percent === 'number' &&
        Number.isFinite(item.used_percent)
      ) {
        if (item.used_percent > maxPct) maxPct = item.used_percent;
      }
    }
    const roundedLimit = Math.round(maxPct);
    if (roundedLimit === 0 && contextPercent !== null) {
      return contextPercent;
    }
    return roundedLimit;
  }, [
    contextPercent,
    effectivePhase,
    quotaPercentOverride,
    showAgyQuotaChip,
    usageQuery.data?.limits,
  ]);

  const isLimitReached = quotaPercent !== null && quotaPercent >= 100;
  const isQuotaWarn =
    quotaPercent !== null && quotaPercent >= 90 && quotaPercent < 100;

  const handleRefreshAgyQuota = () => {
    if (agyRefreshing) return;
    setAgyRefreshing(true);
    const task = shell
      ? shell.api
          .refreshAgyQuota()
          .then((fresh) => {
            shell.queryClient.setQueryData(queryKeys.agyQuota(), fresh);
            void shell.queryClient.invalidateQueries({ queryKey: ['usage'] });
          })
          .catch(() => agyQuotaQuery.refetch())
      : agyQuotaQuery.refetch();
    void Promise.resolve(task).finally(() => {
      setAgyRefreshing(false);
    });
  };

  const handleAgySignIn = (intent: 'sign_in' | 'change_account') => {
    if (shell) {
      void shell.api
        .startAgyAuthLogin({ intent })
        .then((flow) => {
          void shell.queryClient.invalidateQueries({
            queryKey: queryKeys.agyAuth(),
          });
          if (flow.phase === 'failed' && flow.error) {
            toast.error(flow.error);
          }
        })
        .catch((error: unknown) => {
          const msg = describeError(error, locale).text;
          logger.warn(
            'Failed to start Antigravity Google login from status bar quota popover',
            {
              intent,
              error: msg,
            },
          );
          toast.error(msg);
        });
    }
    getOverlaysActions().openSettings('engines');
  };

  const handleRefresh = () => {
    if (refreshing) return;
    setRefreshing(true);
    const tasks: Promise<unknown>[] = [usageQuery.refetch()];
    if (showAgyQuotaChip && shell) {
      tasks.push(
        shell.api
          .refreshAgyQuota()
          .then((fresh) => {
            shell.queryClient.setQueryData(queryKeys.agyQuota(), fresh);
          })
          .catch(() => agyQuotaQuery.refetch()),
      );
    }
    void Promise.allSettled(tasks).finally(() => {
      setRefreshing(false);
    });
  };

  const handleConnectionClick = () => {
    if (effectivePhase === 'disconnected') {
      if (shell) {
        shell.retryNow();
      } else {
        getOverlaysActions().openSettings('connections');
      }
      return;
    }
    if (effectivePhase === 'degraded' && reasons[0]) {
      const overlays = getOverlaysActions();
      openReason(reasons[0].target, {
        openSettings: overlays.openSettings,
        closeDialogs: () => {
          overlays.openDialog(null);
        },
      });
      return;
    }
    getOverlaysActions().openSettings('status');
  };

  return (
    <footer
      data-landmark="status-bar"
      data-testid="status-bar"
      aria-label={pick({ zh: '底部状态栏', en: 'Status bar' })}
      className="flex h-6 w-full shrink-0 [scrollbar-width:none] items-center justify-between gap-2 overflow-x-auto border-t border-border bg-sidebar px-2.5 text-[11px] whitespace-nowrap text-muted-foreground tabular-nums select-none [&::-webkit-scrollbar]:hidden"
    >
      {/* Left: Antigravity grouped quota chip + session/usage microchip + Refresh */}
      <div className="flex shrink-0 items-center gap-1">
        {showAgyQuotaChip && (
          <>
            <AgyQuotaPopover
              snapshot={effectiveAgyQuota}
              loading={shouldFetchAgyQuota && agyQuotaQuery.isLoading}
              refreshing={agyRefreshing || refreshing}
              onRefresh={handleRefreshAgyQuota}
              onSignIn={() => {
                handleAgySignIn('sign_in');
              }}
              onSwitchAccount={() => {
                handleAgySignIn('change_account');
              }}
            />
            <span aria-hidden="true" className="h-3 w-px bg-border" />
          </>
        )}

        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid="status-quota-chip"
              onClick={() => {
                getOverlaysActions().openDialog('usage');
              }}
              className={cn(
                'flex h-[18px] items-center gap-1.5 rounded-[4px] px-1.5 transition-colors hover:bg-accent hover:text-foreground',
                FOCUS_RING,
                isLimitReached && 'font-medium text-[var(--destructive)]',
                isQuotaWarn && 'font-medium text-[var(--warning)]',
              )}
            >
              {isLimitReached && (
                <AlertTriangle aria-hidden className="size-3 shrink-0" />
              )}
              <span>
                {isLimitReached
                  ? pick({ zh: '配额已耗尽', en: 'Limit reached' })
                  : quotaPercent !== null
                    ? pick({
                        zh: `已用 ${quotaPercent}%`,
                        en: `Used ${quotaPercent}%`,
                      })
                    : pick({ zh: '配额 --', en: 'Used --' })}
              </span>
            </button>
          </TooltipTrigger>
          <TooltipContent side="top" align="start">
            {sessionContext &&
            sessionContext.window > 0 &&
            contextPercent !== null
              ? `${pick({ zh: '上下文', en: 'Context' })} ${formatTokens(sessionContext.tokens)} / ${formatTokens(sessionContext.window)} (${contextPercent}%) · `
              : ''}
            {pick({ zh: '用量与配额', en: 'Usage & limits' })}{' '}
            {shortcutText('app.usage')}
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              data-testid="status-refresh"
              aria-label={pick({ zh: '刷新配额', en: 'Refresh usage' })}
              onClick={handleRefresh}
              className={cn(
                'inline-flex size-[18px] items-center justify-center rounded-[4px] transition-colors hover:bg-accent hover:text-foreground',
                FOCUS_RING,
              )}
            >
              <RefreshCw
                aria-hidden
                className={cn('size-3', refreshing && 'animate-spin')}
              />
            </button>
          </TooltipTrigger>
          <TooltipContent side="top">
            {pick({ zh: '刷新配额', en: 'Refresh usage' })}
          </TooltipContent>
        </Tooltip>
      </div>

      {/* Right: Daemon connection status + neutral Q8 DND trigger */}
      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          data-testid="status-connection"
          title={reasons[0]?.raw ?? reasons[0]?.todo}
          onClick={handleConnectionClick}
          className={cn(
            'flex h-[18px] items-center gap-1.5 rounded-[4px] px-1.5 transition-colors hover:bg-accent hover:text-foreground',
            FOCUS_RING,
            effectivePhase === 'degraded' && 'text-[var(--warning)]',
            effectivePhase === 'disconnected' && 'text-[var(--destructive)]',
          )}
        >
          {effectivePhase === 'live' && running > 0 ? (
            <Breathing />
          ) : effectivePhase === 'reconnecting' ? (
            <Loader2 aria-hidden className="size-3 animate-spin" />
          ) : (
            <span
              aria-hidden
              className={cn(
                'size-1.5 shrink-0 rounded-full',
                effectivePhase === 'live'
                  ? 'bg-muted-foreground'
                  : effectivePhase === 'degraded'
                    ? 'bg-[var(--warning-dot)]'
                    : 'bg-destructive',
              )}
            />
          )}
          <span>
            {effectivePhase === 'live'
              ? running > 0
                ? pick({ zh: `${running} 运行中`, en: `${running} running` })
                : pick({ zh: '在线', en: 'Online' })
              : effectivePhase === 'degraded'
                ? (degradedReasonOverride ??
                  reasons[0]?.short ??
                  pick({ zh: '服务降级', en: 'Degraded' }))
                : effectivePhase === 'reconnecting'
                  ? pick({ zh: '重连中…', en: 'Reconnecting…' })
                  : pick({
                      zh: '未连接 · 重试',
                      en: 'Disconnected · Retry',
                    })}
          </span>
        </button>

        <span aria-hidden className="h-3 w-px bg-border" />

        {/* Neutral Q8 DND Trigger */}
        <Popover open={dndOpen} onOpenChange={setDndOpen}>
          <Tooltip>
            <TooltipTrigger asChild>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  data-testid="status-dnd-trigger"
                  aria-label={
                    dndActive
                      ? pick({
                          zh: 'DND 免打扰已开启',
                          en: 'DND · Do Not Disturb is on',
                        })
                      : pick({ zh: '免打扰设置', en: 'Do Not Disturb' })
                  }
                  aria-pressed={dndActive}
                  className={cn(
                    'inline-flex h-[18px] items-center gap-1 rounded-[4px] transition-colors',
                    FOCUS_RING,
                    dndActive
                      ? 'bg-accent/80 px-1.5 text-foreground'
                      : 'px-1 hover:bg-accent hover:text-foreground',
                  )}
                >
                  {dndActive ? (
                    <>
                      <BellOff aria-hidden className="size-3" />
                      <span>DND</span>
                    </>
                  ) : (
                    <Bell aria-hidden className="size-3" />
                  )}
                </button>
              </PopoverTrigger>
            </TooltipTrigger>
            <TooltipContent side="top" align="end">
              {dndActive
                ? pick({ zh: '免打扰已开启', en: 'Do Not Disturb: On' })
                : pick({ zh: '免打扰', en: 'Do Not Disturb' })}
            </TooltipContent>
          </Tooltip>
          <PopoverContent
            side="top"
            align="end"
            sideOffset={6}
            className="w-[220px] p-2.5"
          >
            <div className="flex items-center justify-between gap-2 pb-2">
              <span className="text-xs font-medium text-foreground">
                {pick({ zh: '免打扰（DND）', en: 'Do Not Disturb' })}
              </span>
              <Switch
                aria-label={pick({ zh: '切换免打扰', en: 'Toggle DND' })}
                checked={dndActive}
                onCheckedChange={(checked) => {
                  setDnd({
                    enabled: checked,
                    untilIso: null,
                    ...(!checked && dnd.schedule.enabled
                      ? {
                          schedule: { ...dnd.schedule, enabled: false },
                        }
                      : {}),
                  });
                }}
              />
            </div>

            <div className="grid grid-cols-3 gap-1 border-t border-border py-2">
              <button
                type="button"
                onClick={() => {
                  setDnd({ enabled: true, untilIso: addMinutesIso(30) });
                }}
                className="rounded-[4px] border border-border bg-secondary/60 px-1.5 py-1 text-2xs text-foreground transition-colors hover:bg-accent"
              >
                30m
              </button>
              <button
                type="button"
                onClick={() => {
                  setDnd({ enabled: true, untilIso: addMinutesIso(60) });
                }}
                className="rounded-[4px] border border-border bg-secondary/60 px-1.5 py-1 text-2xs text-foreground transition-colors hover:bg-accent"
              >
                1h
              </button>
              <button
                type="button"
                onClick={() => {
                  setDnd({
                    enabled: true,
                    untilIso: untilTomorrowMorningIso(),
                  });
                }}
                className="rounded-[4px] border border-border bg-secondary/60 px-1 py-1 text-2xs text-foreground transition-colors hover:bg-accent"
              >
                {pick({ zh: '至明早 08:00', en: 'Until 08:00' })}
              </button>
            </div>

            <div className="flex items-center justify-between gap-2 border-t border-border py-2">
              <span className="text-2xs text-muted-foreground">
                {pick({
                  zh: 'P0 待处理穿透提醒',
                  en: 'Allow P0 Needs you',
                })}
              </span>
              <Switch
                aria-label={pick({
                  zh: 'P0 Needs you 穿透',
                  en: 'Allow P0 Needs you bypass',
                })}
                checked={dnd.allowP0Bypass}
                onCheckedChange={(checked) => {
                  setDnd({ allowP0Bypass: checked });
                }}
              />
            </div>

            <div className="border-t border-border pt-1.5">
              <button
                type="button"
                onClick={() => {
                  setDndOpen(false);
                  getOverlaysActions().openSettings('notifications');
                }}
                className="w-full rounded-[4px] px-1.5 py-1 text-left text-2xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
              >
                {pick({
                  zh: '通知设置…',
                  en: 'Notification Settings…',
                })}
              </button>
            </div>
          </PopoverContent>
        </Popover>
      </div>
    </footer>
  );
}
