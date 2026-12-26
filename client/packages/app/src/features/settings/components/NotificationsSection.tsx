import type { InfiniteData } from '@tanstack/react-query';
import { BellOff, ExternalLink, Moon } from 'lucide-react';
import { useEffect, useState } from 'react';
import { toast } from 'sonner';

import { DENIED_HOW } from '../model/notification-text';

import {
  isInDndSchedule,
  isOvernightSchedule,
  PRESET_TIERS,
  validateDndSchedule,
} from './notifications-schedule';
import {
  CollapsibleSettingsList,
  SettingsGroup,
  SettingsInlineError,
  SettingsRow,
  SettingsSectionHeader,
  SettingsStatusBadge,
} from './SettingsParts';
import { TimePickerInput } from './TimePickerInput';

import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import {
  queryKeys,
  useBots,
  useSettings,
  useShell,
} from '@/features/connection';
import { useNotificationPermission } from '@/features/notifications';
import { useI18n } from '@/hooks/use-i18n';
import type { AppSettings, AppSettingsPatch, Bot, BotPage } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { isDesktop } from '@/lib/platform';
import {
  type NotificationPreset,
  type NotificationTiers,
  untilTomorrowMorningIso,
  useIsDndActive,
  useNotificationPrefs,
  usePrefsActions,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

const START_TIME_PRESETS = ['22:00', '23:00'] as const;
const END_TIME_PRESETS = ['07:00', '08:00'] as const;

function formatUntilLabel(untilIso: string | null): string | null {
  if (!untilIso) return null;
  const date = new Date(untilIso);
  if (Number.isNaN(date.getTime())) return null;
  const hours = String(date.getHours()).padStart(2, '0');
  const minutes = String(date.getMinutes()).padStart(2, '0');
  return `${hours}:${minutes}`;
}

function patchBotsMutedByMap(
  data: InfiniteData<BotPage> | undefined,
  mutedById: ReadonlyMap<string, boolean>,
): InfiniteData<BotPage> | undefined {
  if (!data || mutedById.size === 0) return data;
  return {
    ...data,
    pages: data.pages.map((page) => ({
      ...page,
      items: page.items.map((item) => {
        const nextMuted = mutedById.get(item.id);
        return nextMuted === undefined ? item : { ...item, muted: nextMuted };
      }),
    })),
  };
}

/** 通知与免打扰设置（全站唯一通知开关真源）：系统权限、总开关、前台静默、分级预设、免打扰时段与单 Bot 静音。 */
export function NotificationsSection() {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const prefs = useNotificationPrefs();
  const dndActive = useIsDndActive();
  const setNotification = usePrefsActions().setNotification;
  const setDnd = usePrefsActions().setDnd;
  const setNotificationPreset = usePrefsActions().setNotificationPreset;
  const setNotificationTier = usePrefsActions().setNotificationTier;

  const { permission, ask } = useNotificationPermission();
  const { data: settings, refetch: refetchSettings } = useSettings();
  const { bots, refetch: refetchBots } = useBots();

  const [savingSettings, setSavingSettings] = useState(false);
  const [scheduleDraft, setScheduleDraft] = useState({
    start: prefs.dnd.schedule.start,
    end: prefs.dnd.schedule.end,
  });
  const [scheduleError, setScheduleError] = useState<string | null>(null);
  const [scheduleFormatInvalid, setScheduleFormatInvalid] = useState({
    start: false,
    end: false,
  });
  const [pendingBotIds, setPendingBotIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [muteError, setMuteError] = useState<string | null>(null);

  const suppressFocused =
    settings?.suppress_notifications_while_focused ?? true;

  useEffect(() => {
    setScheduleDraft({
      start: prefs.dnd.schedule.start,
      end: prefs.dnd.schedule.end,
    });
    setScheduleError(null);
  }, [prefs.dnd.schedule.start, prefs.dnd.schedule.end]);

  const patchServerSettings = async (
    patch: Omit<AppSettingsPatch, 'expected_revision'>,
  ): Promise<AppSettings | null> => {
    if (!shell || savingSettings) return null;
    setSavingSettings(true);
    try {
      const rev =
        settings?.revision ?? (await shell.api.getSettings()).revision;
      const updated = await shell.api.patchSettings({
        ...patch,
        expected_revision: rev,
      });
      shell.queryClient.setQueryData(queryKeys.settings(), updated);
      void shell.queryClient.invalidateQueries({
        queryKey: queryKeys.bootstrap(),
      });
      return updated;
    } catch (error) {
      if (isConflict(error)) {
        await refetchSettings();
        toast.error(
          pick({
            zh: '全局设置已被其他端修改，已刷新最新值',
            en: 'Settings changed concurrently; refreshed latest values',
          }),
        );
      } else {
        toast.error(describeError(error).text);
      }
      return null;
    } finally {
      setSavingSettings(false);
    }
  };

  const syncNotificationKinds = (tiers: NotificationTiers) => {
    setNotification('approval', tiers.p0);
    setNotification('degraded', tiers.p0);
    setNotification('answer', tiers.p1);
    setNotification('proactive', tiers.p2);
  };

  const handleSelectPreset = (preset: NotificationPreset) => {
    setNotificationPreset(preset);
    if (preset === 'custom') return;
    const nextTiers = PRESET_TIERS[preset];
    setNotificationTier('p0', nextTiers.p0);
    setNotificationTier('p1', nextTiers.p1);
    setNotificationTier('p2', nextTiers.p2);
    syncNotificationKinds(nextTiers);
  };

  const handleToggleTier = (tier: keyof NotificationTiers, value: boolean) => {
    const nextTiers: NotificationTiers = { ...prefs.tiers, [tier]: value };
    setNotificationTier(tier, value);
    setNotificationPreset('custom');
    syncNotificationKinds(nextTiers);
  };

  const hasScheduleFormatError =
    scheduleFormatInvalid.start || scheduleFormatInvalid.end;
  const localizedScheduleError = scheduleError
    ? validateDndSchedule(scheduleDraft.start, scheduleDraft.end, locale)
    : null;

  const displayedScheduleError = hasScheduleFormatError
    ? pick({
        zh: '请输入有效时间（HH:MM，如 23:15）',
        en: 'Enter a valid time (HH:MM, e.g. 23:15)',
      })
    : localizedScheduleError;

  const handleScheduleTimeChange = (field: 'start' | 'end', value: string) => {
    const next = { ...scheduleDraft, [field]: value };
    setScheduleDraft(next);
    const error = validateDndSchedule(next.start, next.end, locale);
    setScheduleError(error);
    if (!error) {
      setDnd({
        schedule: {
          ...prefs.dnd.schedule,
          start: next.start,
          end: next.end,
        },
      });
    }
  };

  const handleDndDurationChange = (duration: string) => {
    if (duration === 'manual') {
      setDnd({ enabled: true, untilIso: null });
      return;
    }
    if (duration === '1h') {
      setDnd({
        enabled: true,
        untilIso: new Date(Date.now() + 3_600_000).toISOString(),
      });
      return;
    }
    if (duration === '2h') {
      setDnd({
        enabled: true,
        untilIso: new Date(Date.now() + 7_200_000).toISOString(),
      });
      return;
    }
    setDnd({ enabled: true, untilIso: untilTomorrowMorningIso() });
  };

  const handleOpenSystemSettings = () => {
    toast.info(
      isDesktop() ? pick(DENIED_HOW.desktop) : pick(DENIED_HOW.browser),
    );
  };

  const applyBotsMuteOptimistic = (
    targetBots: readonly Bot[],
    muted: boolean,
  ) => {
    if (!shell || targetBots.length === 0) return null;
    const prevMutedById = new Map<string, boolean>(
      targetBots.map((b) => [b.id, b.muted]),
    );
    const nextMutedById = new Map<string, boolean>(
      targetBots.map((b) => [b.id, muted]),
    );
    const keyPaused = queryKeys.bots({ include_paused: true });
    const keyDefault = queryKeys.bots({});

    shell.queryClient.setQueryData<InfiniteData<BotPage>>(keyPaused, (old) =>
      patchBotsMutedByMap(old, nextMutedById),
    );
    shell.queryClient.setQueryData<InfiniteData<BotPage>>(keyDefault, (old) =>
      patchBotsMutedByMap(old, nextMutedById),
    );

    return (onlyIds?: ReadonlySet<string>) => {
      const rollbackMap = onlyIds
        ? new Map<string, boolean>(
            Array.from(prevMutedById.entries()).filter(([id]) =>
              onlyIds.has(id),
            ),
          )
        : prevMutedById;
      shell.queryClient.setQueryData<InfiniteData<BotPage>>(keyPaused, (old) =>
        patchBotsMutedByMap(old, rollbackMap),
      );
      shell.queryClient.setQueryData<InfiniteData<BotPage>>(keyDefault, (old) =>
        patchBotsMutedByMap(old, rollbackMap),
      );
    };
  };

  const handleToggleBotMute = async (bot: Bot, nextMuted: boolean) => {
    if (pendingBotIds.has(bot.id)) return;
    setMuteError(null);

    if (!shell) {
      toast.error(
        pick({
          zh: '尚未连接服务',
          en: 'Not connected to service',
        }),
      );
      return;
    }

    setPendingBotIds((prev) => new Set(prev).add(bot.id));
    const rollback = applyBotsMuteOptimistic([bot], nextMuted);

    try {
      if (nextMuted) {
        await shell.api.muteBot(bot.id, bot.revision);
      } else {
        await shell.api.unmuteBot(bot.id, bot.revision);
      }
      await refetchBots();
    } catch (error) {
      rollback?.();
      const message = describeError(error).text;
      setMuteError(message);
      toast.error(message);
    } finally {
      setPendingBotIds((prev) => {
        const next = new Set(prev);
        next.delete(bot.id);
        return next;
      });
    }
  };

  const presetOptions: readonly {
    id: NotificationPreset;
    label: string;
  }[] = [
    { id: 'all', label: pick({ zh: '全部', en: 'All' }) },
    { id: 'p0-only', label: pick({ zh: '仅紧急', en: 'Urgent only' }) },
    { id: 'custom', label: pick({ zh: '自定义', en: 'Custom' }) },
  ];

  const overnight = isOvernightSchedule(scheduleDraft.start, scheduleDraft.end);
  const scheduleActiveNow =
    prefs.dnd.schedule.enabled &&
    isInDndSchedule(prefs.dnd.schedule.start, prefs.dnd.schedule.end);
  const manualDndActive =
    prefs.dnd.enabled &&
    (prefs.dnd.untilIso === null ||
      Date.parse(prefs.dnd.untilIso) > Date.now());
  const untilLabel = manualDndActive
    ? formatUntilLabel(prefs.dnd.untilIso)
    : null;

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={pick({ zh: '通知', en: 'Notifications' })}
      />

      <SettingsGroup
        title={pick({ zh: '系统通知与权限', en: 'System notifications' })}
      >
        <PermissionRow
          permission={permission}
          onAsk={() => {
            void ask();
          }}
          onOpenSystemSettings={handleOpenSystemSettings}
        />

        <SettingsRow
          data-testid="notify-enabled-row"
          title={pick({
            zh: '允许系统通知',
            en: 'Enable system notifications',
          })}
          searchText="notifications 系统通知 允许通知"
          control={
            <Switch
              id="notify-enabled"
              aria-label={pick({
                zh: '允许系统通知',
                en: 'Enable system notifications',
              })}
              checked={prefs.enabled}
              onCheckedChange={(checked) => {
                setNotification('enabled', checked);
              }}
            />
          }
        />

        <SettingsRow
          data-testid="notify-suppress-focused-row"
          title={pick({
            zh: '窗口在前台时不弹系统通知',
            en: 'Mute system notifications while window is focused',
          })}
          searchText="suppress_notifications_while_focused focus 前台 静默 窗口"
          control={
            <Switch
              id="notify-suppress-focused"
              checked={suppressFocused}
              disabled={savingSettings || !prefs.enabled}
              aria-label={pick({
                zh: '窗口在前台时不弹系统通知',
                en: 'Mute system notifications while window is focused',
              })}
              onCheckedChange={(checked) => {
                void patchServerSettings({
                  suppress_notifications_while_focused: checked,
                });
              }}
            />
          }
        />
      </SettingsGroup>

      <SettingsGroup title={pick({ zh: '提醒范围', en: 'Notification scope' })}>
        <SettingsRow
          data-testid="notification-preset-row"
          title={pick({ zh: '通知预设', en: 'Notification preset' })}
          searchText="preset 预设 全部 仅紧急 自定义"
          control={
            <div
              role="group"
              aria-label={pick({ zh: '通知预设', en: 'Notification preset' })}
              className="inline-flex flex-wrap items-center rounded-[var(--radius-sm)] border border-border bg-muted/50 p-0.5"
            >
              {presetOptions.map((opt) => {
                const active = prefs.preset === opt.id;
                return (
                  <button
                    key={opt.id}
                    type="button"
                    disabled={!prefs.enabled}
                    aria-pressed={active}
                    onClick={() => {
                      handleSelectPreset(opt.id);
                    }}
                    className={cn(
                      'h-6 rounded-[var(--radius-xs)] px-2 text-2xs font-medium transition-[background-color,color] duration-[120ms] outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-40',
                      active
                        ? 'bg-background text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {opt.label}
                  </button>
                );
              })}
            </div>
          }
        />

        <SettingsRow
          data-testid="notify-tier-p0-row"
          title={pick({
            zh: '待处理决策、审批与异常提醒',
            en: 'Decisions, approvals & errors',
          })}
          searchText="p0 needs you approval error 审批 报错 待处理 紧急"
          control={
            <Switch
              id="notify-tier-p0"
              aria-label={pick({
                zh: '待处理决策、审批与异常提醒',
                en: 'Decisions, approvals & errors',
              })}
              checked={prefs.tiers.p0}
              disabled={!prefs.enabled}
              onCheckedChange={(checked) => {
                handleToggleTier('p0', checked);
              }}
            />
          }
        />

        <SettingsRow
          data-testid="notify-tier-p1-row"
          title={pick({
            zh: '常规任务完成与提及提醒',
            en: 'Completions & mentions',
          })}
          searchText="p1 completion mention 任务完成 提及"
          control={
            <Switch
              id="notify-tier-p1"
              aria-label={pick({
                zh: '常规任务完成与提及提醒',
                en: 'Completions & mentions',
              })}
              checked={prefs.tiers.p1}
              disabled={!prefs.enabled}
              onCheckedChange={(checked) => {
                handleToggleTier('p1', checked);
              }}
            />
          }
        />
      </SettingsGroup>

      <SettingsGroup title={pick({ zh: '免打扰', en: 'Do Not Disturb' })}>
        <SettingsRow
          data-testid="dnd-immediate-row"
          title={
            <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
              <Moon
                aria-hidden="true"
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span>
                {pick({ zh: '立即开启免打扰', en: 'Turn on Do Not Disturb' })}
              </span>
            </span>
          }
          searchText="dnd 免打扰 立即"
          control={
            <div className="flex items-center gap-2">
              {dndActive && !manualDndActive && scheduleActiveNow && (
                <SettingsStatusBadge tone="neutral">
                  {pick({ zh: '定时生效中', en: 'Scheduled' })}
                </SettingsStatusBadge>
              )}
              {prefs.dnd.enabled && (
                <Select
                  value={prefs.dnd.untilIso ? 'timed' : 'manual'}
                  onValueChange={handleDndDurationChange}
                >
                  <SelectTrigger
                    size="sm"
                    aria-label={pick({ zh: '免打扰时长', en: 'DND duration' })}
                    className="w-[132px]"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="manual">
                      {pick({ zh: '持续至手动关闭', en: 'Until turned off' })}
                    </SelectItem>
                    <SelectItem value="1h">
                      {pick({ zh: '1 小时后结束', en: 'For 1 hour' })}
                    </SelectItem>
                    <SelectItem value="2h">
                      {pick({ zh: '2 小时后结束', en: 'For 2 hours' })}
                    </SelectItem>
                    <SelectItem value="morning">
                      {pick({ zh: '至明早 08:00', en: 'Until 08:00 tomorrow' })}
                    </SelectItem>
                    {prefs.dnd.untilIso && (
                      <SelectItem value="timed">
                        {untilLabel
                          ? pick({
                              zh: `至 ${untilLabel}`,
                              en: `Until ${untilLabel}`,
                            })
                          : pick({ zh: '定时结束', en: 'Scheduled end' })}
                      </SelectItem>
                    )}
                  </SelectContent>
                </Select>
              )}
              <Switch
                id="dnd-enabled"
                aria-label={pick({
                  zh: '立即开启免打扰',
                  en: 'Turn on Do Not Disturb',
                })}
                checked={prefs.dnd.enabled}
                onCheckedChange={(checked) => {
                  setDnd({
                    enabled: checked,
                    untilIso: checked ? prefs.dnd.untilIso : null,
                  });
                }}
              />
            </div>
          }
        />

        <SettingsRow
          data-testid="dnd-p0-bypass-row"
          title={pick({
            zh: '免打扰期间仍显示紧急审批与报错提醒',
            en: 'Allow urgent approvals & errors during Do Not Disturb',
          })}
          searchText="bypass urgent p0 穿透 紧急 免打扰"
          control={
            <Switch
              id="dnd-p0-bypass"
              aria-label={pick({
                zh: '免打扰期间仍显示紧急审批与报错提醒',
                en: 'Allow urgent approvals & errors during Do Not Disturb',
              })}
              checked={prefs.dnd.allowP0Bypass}
              onCheckedChange={(checked) => {
                setDnd({ allowP0Bypass: checked });
              }}
            />
          }
        />

        <div
          className="flex flex-col gap-2.5 px-4 py-3"
          data-testid="dnd-schedule-row"
        >
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0 flex-1 text-sm font-medium text-foreground">
              {pick({ zh: '定时免打扰', en: 'Scheduled Do Not Disturb' })}
            </div>
            <Switch
              id="dnd-schedule-enabled"
              aria-label={pick({
                zh: '定时免打扰',
                en: 'Scheduled Do Not Disturb',
              })}
              checked={prefs.dnd.schedule.enabled}
              onCheckedChange={(checked) => {
                setDnd({
                  schedule: { ...prefs.dnd.schedule, enabled: checked },
                });
              }}
            />
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted-foreground">
              {pick({ zh: '开始', en: 'Start' })}
            </span>
            <TimePickerInput
              value={scheduleDraft.start}
              disabled={!prefs.dnd.schedule.enabled}
              invalid={Boolean(scheduleError)}
              ariaLabel={pick({
                zh: '免打扰开始时间',
                en: 'DND start time',
              })}
              testId="dnd-schedule-start"
              presets={START_TIME_PRESETS}
              onChange={(value) => {
                handleScheduleTimeChange('start', value);
              }}
              onFormatInvalidChange={(invalid) => {
                setScheduleFormatInvalid((prev) =>
                  prev.start === invalid ? prev : { ...prev, start: invalid },
                );
              }}
            />

            <span className="text-xs text-muted-foreground">–</span>

            <span className="text-xs text-muted-foreground">
              {pick({ zh: '结束', en: 'End' })}
            </span>
            <TimePickerInput
              value={scheduleDraft.end}
              disabled={!prefs.dnd.schedule.enabled}
              invalid={Boolean(scheduleError)}
              ariaLabel={pick({ zh: '免打扰结束时间', en: 'DND end time' })}
              testId="dnd-schedule-end"
              presets={END_TIME_PRESETS}
              onChange={(value) => {
                handleScheduleTimeChange('end', value);
              }}
              onFormatInvalidChange={(invalid) => {
                setScheduleFormatInvalid((prev) =>
                  prev.end === invalid ? prev : { ...prev, end: invalid },
                );
              }}
            />

            {overnight && !displayedScheduleError && (
              <span
                data-testid="dnd-overnight-hint"
                className="text-2xs font-medium text-muted-foreground tabular-nums"
              >
                {pick({
                  zh: `次日 ${scheduleDraft.end}`,
                  en: `Next day ${scheduleDraft.end}`,
                })}
              </span>
            )}
          </div>

          {displayedScheduleError && (
            <p
              role="alert"
              data-testid="dnd-schedule-error"
              className="text-2xs text-[var(--destructive)]"
            >
              {displayedScheduleError}
            </p>
          )}
        </div>
      </SettingsGroup>

      {muteError && (
        <SettingsGroup title={pick({ zh: '静音操作失败', en: 'Mute error' })}>
          <SettingsInlineError
            message={pick({
              zh: '更新静音状态失败，已回滚至上次状态。',
              en: 'Failed to update mute state; reverted to previous state.',
            })}
            detail={muteError}
            retryLabel={pick({ zh: '刷新列表', en: 'Refresh' })}
            onRetry={() => {
              setMuteError(null);
              void refetchBots();
            }}
          />
        </SettingsGroup>
      )}

      <SettingsGroup
        title={
          <span className="inline-flex items-center gap-1.5">
            <span>{pick({ zh: '按 Bot 独立静音', en: 'Mute by bot' })}</span>
            <span className="font-mono text-2xs font-normal text-muted-foreground tabular-nums">
              {bots.length}
            </span>
          </span>
        }
      >
        {bots.length > 0 ? (
          <CollapsibleSettingsList
            items={bots}
            limit={5}
            ariaLabel={pick({ zh: 'Bot 静音列表', en: 'Bot mute list' })}
            testIdPrefix="mute-bots"
            getKey={(bot) => bot.id}
            expandLabel={(remaining) =>
              pick({
                zh: `展开其余 ${remaining} 项`,
                en: `Show ${remaining} more`,
              })
            }
            collapseLabel={pick({ zh: '收起', en: 'Show less' })}
            renderItem={(bot) => {
              const muted = bot.muted;
              const busy = pendingBotIds.has(bot.id);
              return (
                <div className="flex min-h-[44px] items-center justify-between gap-3 px-4 py-2.5">
                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                    <BellOff
                      aria-hidden="true"
                      className={cn(
                        'size-3.5 shrink-0',
                        muted
                          ? 'text-muted-foreground'
                          : 'text-muted-foreground/40',
                      )}
                    />
                    <div className="min-w-0 flex-1">
                      <span className="truncate font-sans text-sm font-medium text-foreground">
                        {bot.name}
                      </span>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-2.5">
                    <SettingsStatusBadge tone={muted ? 'neutral' : 'ready'}>
                      {muted
                        ? pick({ zh: '已静音', en: 'Muted' })
                        : pick({ zh: '正常', en: 'Active' })}
                    </SettingsStatusBadge>
                    <Switch
                      aria-label={pick({
                        zh: `静音 ${bot.name}`,
                        en: `Mute ${bot.name}`,
                      })}
                      checked={muted}
                      disabled={busy}
                      onCheckedChange={(checked) => {
                        void handleToggleBotMute(bot, checked);
                      }}
                    />
                  </div>
                </div>
              );
            }}
          />
        ) : (
          <div className="px-4 py-3 text-xs text-muted-foreground">
            {pick({
              zh: '尚未创建任何 Bot。',
              en: 'No bots registered yet.',
            })}
          </div>
        )}
      </SettingsGroup>
    </div>
  );
}

function PermissionRow({
  permission,
  onAsk,
  onOpenSystemSettings,
}: {
  permission: ReturnType<typeof useNotificationPermission>['permission'];
  onAsk: () => void;
  onOpenSystemSettings: () => void;
}) {
  const { pick } = useI18n();
  if (permission === null) return null;

  if (permission === 'granted') {
    return (
      <SettingsRow
        data-testid="notification-permission-row"
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        control={
          <span role="status">
            <SettingsStatusBadge tone="ready">
              {pick({ zh: '已授权', en: 'Granted' })}
            </SettingsStatusBadge>
          </span>
        }
      />
    );
  }

  if (permission === 'unknown') {
    return (
      <SettingsRow
        data-testid="notification-permission-row"
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        control={
          <div className="flex items-center gap-2">
            <span role="status">
              <SettingsStatusBadge tone="neutral">
                {pick({ zh: '未确认', en: 'Unknown' })}
              </SettingsStatusBadge>
            </span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="notification-open-system-settings"
              onClick={onOpenSystemSettings}
              className="gap-1.5"
            >
              <span>
                {pick({ zh: '打开系统设置', en: 'Open System Settings' })}
              </span>
              <ExternalLink aria-hidden="true" className="size-3" />
            </Button>
          </div>
        }
      />
    );
  }

  if (permission === 'unsupported') {
    return (
      <SettingsRow
        data-testid="notification-permission-row"
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        control={
          <span role="status">
            <SettingsStatusBadge tone="error">
              {pick({ zh: '当前环境不支持', en: 'Unsupported' })}
            </SettingsStatusBadge>
          </span>
        }
      />
    );
  }

  if (permission === 'default') {
    return (
      <SettingsRow
        data-testid="notification-permission-row"
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        control={
          <div className="flex items-center gap-2">
            <span role="status">
              <SettingsStatusBadge tone="neutral">
                {pick({ zh: '未申请', en: 'Not requested' })}
              </SettingsStatusBadge>
            </span>
            <Button type="button" variant="outline" size="sm" onClick={onAsk}>
              {pick({ zh: '申请通知权限', en: 'Request permission' })}
            </Button>
          </div>
        }
      />
    );
  }

  return (
    <SettingsRow
      data-testid="notification-permission-row"
      title={pick({ zh: '系统通知权限', en: 'System permission' })}
      tooltip={
        isDesktop() ? pick(DENIED_HOW.desktop) : pick(DENIED_HOW.browser)
      }
      control={
        <div role="alert" className="flex items-center gap-2">
          <SettingsStatusBadge tone="error">
            {pick({ zh: '已拒绝', en: 'Denied' })}
          </SettingsStatusBadge>
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="notification-open-system-settings"
            onClick={onOpenSystemSettings}
            className="gap-1.5"
          >
            <span>
              {pick({ zh: '打开系统设置', en: 'Open System Settings' })}
            </span>
            <ExternalLink aria-hidden="true" className="size-3" />
          </Button>
        </div>
      }
    />
  );
}
