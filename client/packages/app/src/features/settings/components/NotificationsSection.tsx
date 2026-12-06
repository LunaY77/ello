import type { InfiniteData } from '@tanstack/react-query';
import { BellOff, Folder, Moon, ShieldAlert } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { toast } from 'sonner';

import { DENIED_HOW, NOT_READABLE } from '../model/notification-text';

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
  WhereToChange,
  type SettingsStatusTone,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { queryKeys, useBots, useShell } from '@/features/connection';
import { useNotificationPermission } from '@/features/notifications';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, BotPage } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { isDesktop } from '@/lib/platform';
import {
  usePrefsStore,
  type NotificationPreset,
  type NotificationTiers,
  type TeamFolder,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

/** 30 分钟步长的时间选项（00:00 – 23:30）。 */
const TIME_OPTIONS: readonly string[] = Array.from({ length: 48 }, (_, idx) => {
  const hours = String(Math.floor(idx / 2)).padStart(2, '0');
  const minutes = idx % 2 === 0 ? '00' : '30';
  return `${hours}:${minutes}`;
});

function formatUntilLabel(untilIso: string | null): string | null {
  if (!untilIso) return null;
  const date = new Date(untilIso);
  if (Number.isNaN(date.getTime())) return null;
  const hours = String(date.getHours()).padStart(2, '0');
  const minutes = String(date.getMinutes()).padStart(2, '0');
  return `${hours}:${minutes}`;
}

function nextMorningIso(): string {
  const target = new Date();
  target.setDate(target.getDate() + 1);
  target.setHours(8, 0, 0, 0);
  return target.toISOString();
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

/** C32 · Q8 分级通知与免打扰矩阵：Radix Switch + 4 档预设联动 + 跨午夜 DND + Folder/Bot 独立静音。 */
export function NotificationsSection() {
  const { pick } = useI18n();
  const shell = useShell();
  const prefs = usePrefsStore((state) => state.notifications);
  const teamFolders = usePrefsStore((state) => state.teamFolders);
  const setNotification = usePrefsStore((state) => state.setNotification);
  const setDnd = usePrefsStore((state) => state.setDnd);
  const setNotificationPreset = usePrefsStore(
    (state) => state.setNotificationPreset,
  );
  const setNotificationTier = usePrefsStore(
    (state) => state.setNotificationTier,
  );
  const setMutedFolderIds = usePrefsStore((state) => state.setMutedFolderIds);

  const { permission, ask } = useNotificationPermission();
  const { bots, refetch: refetchBots } = useBots();

  const [scheduleDraft, setScheduleDraft] = useState({
    start: prefs.dnd.schedule.start,
    end: prefs.dnd.schedule.end,
  });
  const [scheduleError, setScheduleError] = useState<string | null>(null);
  const [pendingBotIds, setPendingBotIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [pendingFolderIds, setPendingFolderIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [muteError, setMuteError] = useState<string | null>(null);

  useEffect(() => {
    setScheduleDraft({
      start: prefs.dnd.schedule.start,
      end: prefs.dnd.schedule.end,
    });
    setScheduleError(null);
  }, [prefs.dnd.schedule.start, prefs.dnd.schedule.end]);

  const botById = useMemo(
    () => new Map<string, Bot>(bots.map((bot) => [bot.id, bot])),
    [bots],
  );

  const timeChoices = useMemo(() => {
    const set = new Set<string>(TIME_OPTIONS);
    set.add(scheduleDraft.start);
    set.add(scheduleDraft.end);
    return Array.from(set).sort();
  }, [scheduleDraft.start, scheduleDraft.end]);

  const syncLegacyKinds = (tiers: NotificationTiers) => {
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
    syncLegacyKinds(nextTiers);
  };

  const handleToggleTier = (tier: keyof NotificationTiers, value: boolean) => {
    const nextTiers: NotificationTiers = { ...prefs.tiers, [tier]: value };
    setNotificationTier(tier, value);
    setNotificationPreset('custom');
    syncLegacyKinds(nextTiers);
  };

  const handleScheduleTimeChange = (field: 'start' | 'end', value: string) => {
    const next = { ...scheduleDraft, [field]: value };
    setScheduleDraft(next);
    const error = validateDndSchedule(next.start, next.end);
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
    setDnd({ enabled: true, untilIso: nextMorningIso() });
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
          zh: '尚未连接控制面服务',
          en: 'Not connected to control plane',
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

  const handleToggleFolderMute = async (
    folder: TeamFolder,
    nextMuted: boolean,
  ) => {
    if (pendingFolderIds.has(folder.id)) return;

    const folderBots = folder.botIds
      .map((id) => botById.get(id))
      .filter((bot): bot is Bot => bot !== undefined);

    if (folderBots.some((bot) => pendingBotIds.has(bot.id))) return;
    setMuteError(null);

    const latestBefore = usePrefsStore.getState().notifications.mutedFolderIds;
    const wasMuted = latestBefore.includes(folder.id);
    const nextMutedFolderIds = nextMuted
      ? Array.from(new Set([...latestBefore, folder.id]))
      : latestBefore.filter((id) => id !== folder.id);
    setMutedFolderIds(nextMutedFolderIds);

    if (!shell || folderBots.length === 0) return;

    const affectedIds = folderBots.map((bot) => bot.id);
    setPendingFolderIds((prev) => new Set(prev).add(folder.id));
    setPendingBotIds((prev) => {
      const next = new Set(prev);
      for (const id of affectedIds) next.add(id);
      return next;
    });
    const rollback = applyBotsMuteOptimistic(folderBots, nextMuted);

    try {
      const results = await Promise.allSettled(
        folderBots.map((bot) =>
          nextMuted
            ? shell.api.muteBot(bot.id, bot.revision)
            : shell.api.unmuteBot(bot.id, bot.revision),
        ),
      );

      const failedIds = new Set<string>();
      let firstError: unknown = null;
      results.forEach((result, index) => {
        if (result.status === 'rejected') {
          if (firstError === null) firstError = result.reason;
          const failedBot = folderBots[index];
          if (failedBot) failedIds.add(failedBot.id);
        }
      });

      if (failedIds.size > 0) {
        const currentIds =
          usePrefsStore.getState().notifications.mutedFolderIds;
        const revertedIds = wasMuted
          ? Array.from(new Set([...currentIds, folder.id]))
          : currentIds.filter((id) => id !== folder.id);
        setMutedFolderIds(revertedIds);
        rollback?.(failedIds);
        const message = describeError(firstError).text;
        setMuteError(message);
        toast.error(message);
      }

      await refetchBots();
    } finally {
      setPendingFolderIds((prev) => {
        const next = new Set(prev);
        next.delete(folder.id);
        return next;
      });
      setPendingBotIds((prev) => {
        const next = new Set(prev);
        for (const id of affectedIds) next.delete(id);
        return next;
      });
    }
  };

  const presetOptions: readonly {
    id: NotificationPreset;
    label: string;
  }[] = [
    { id: 'all', label: pick({ zh: '全部', en: 'All' }) },
    {
      id: 'mentions',
      label: pick({ zh: '提及与待办', en: 'Mentions' }),
    },
    { id: 'p0-only', label: pick({ zh: '仅紧急', en: 'P0 Only' }) },
    { id: 'custom', label: pick({ zh: '自定义', en: 'Custom' }) },
  ];

  const overnight = isOvernightSchedule(scheduleDraft.start, scheduleDraft.end);
  const scheduleActiveNow =
    prefs.dnd.schedule.enabled &&
    isInDndSchedule(prefs.dnd.schedule.start, prefs.dnd.schedule.end);
  const untilLabel = formatUntilLabel(prefs.dnd.untilIso);

  const dndDescription = prefs.dnd.enabled
    ? untilLabel
      ? pick({
          zh: `免打扰已开启，将在 ${untilLabel} 自动结束`,
          en: `DND active until ${untilLabel}`,
        })
      : pick({
          zh: '免打扰已开启，持续至手动关闭',
          en: 'DND active until turned off manually',
        })
    : scheduleActiveNow
      ? pick({
          zh: '当前处于定时免打扰时段内',
          en: 'Currently inside scheduled DND window',
        })
      : pick({
          zh: '开启后将静默非紧急通知，并同步降噪侧栏未读与底栏 DND 状态',
          en: 'Silences non-urgent alerts and syncs sidebar unread dimming & status bar DND',
        });

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={pick({ zh: '通知与免打扰', en: 'Notifications & DND' })}
        description={pick({
          zh: '配置分级通知预设、跨午夜定时免打扰（DND）以及按分组或单个 Bot 的独立静音策略。',
          en: 'Configure tiered notification presets, overnight Do Not Disturb schedules, and per-folder or per-bot mutes.',
        })}
      />

      <SettingsGroup
        title={pick({ zh: '通知总览与系统权限', en: 'Overview & permission' })}
      >
        <PermissionRow
          permission={permission}
          onAsk={() => {
            void ask();
          }}
        />
        <SettingsRow
          title={pick({ zh: '允许通知', en: 'Enable notifications' })}
          description={pick({
            zh: '关闭后所有分级的系统通知均暂停发送，窗口在前台时默认不打扰',
            en: 'Master toggle for OS notifications; foreground windows stay quiet by default',
          })}
          control={
            <Switch
              id="notify-enabled"
              aria-label={pick({ zh: '允许通知', en: 'Enable notifications' })}
              checked={prefs.enabled}
              onCheckedChange={(checked) => {
                setNotification('enabled', checked);
              }}
            />
          }
        />
      </SettingsGroup>

      <SettingsGroup
        title={pick({ zh: '分级通知矩阵', en: 'Tiered notification matrix' })}
      >
        <div
          className="flex flex-col gap-2 px-4 py-3"
          data-testid="notification-preset-row"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[13px] font-medium text-foreground">
              {pick({ zh: '通知预设', en: 'Notification preset' })}
            </span>
            <div
              role="group"
              aria-label={pick({ zh: '通知预设', en: 'Notification preset' })}
              className="inline-flex flex-wrap items-center rounded-[7px] border border-border bg-muted/50 p-0.5"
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
                      'h-6 rounded-[5px] px-2 text-[11px] font-medium transition-[background-color,color] duration-[120ms] outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-40',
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
          </div>
          <p className="text-[11px] text-muted-foreground">
            {pick({
              zh: '选择预设可一键套用三级策略；手动拨动下方任一开关将自动切换为「自定义」。',
              en: 'Choose a preset to apply all tiers at once; toggling any tier below switches to Custom.',
            })}
          </p>
        </div>

        <SettingsRow
          data-testid="notify-tier-p0-row"
          title={
            <span className="inline-flex flex-wrap items-center gap-1.5">
              <span>
                {pick({
                  zh: 'P0 · Needs you / 审批与报错',
                  en: 'P0 · Needs you / approvals & errors',
                })}
              </span>
              <span className="inline-flex h-4 items-center gap-1 rounded-[4px] bg-warning/15 px-1.5 text-[10px] font-medium text-warning">
                <ShieldAlert aria-hidden="true" className="size-3" />
                <span>P0</span>
              </span>
            </span>
          }
          description={pick({
            zh: '需要人工决策的审批请求、Needs you 阻塞与控制面异常告警',
            en: 'Approval requests, Needs you blockers, and degraded service alerts',
          })}
          control={
            <Switch
              id="notify-tier-p0"
              aria-label="P0 · Needs you / 审批与报错"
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
            zh: 'P1 · 常规完成与 @ 提及',
            en: 'P1 · Completions & @mentions',
          })}
          description={pick({
            zh: '你在对话中发起的任务完成回复以及 @ 提及你的消息',
            en: 'Completed runs you initiated and messages mentioning you',
          })}
          control={
            <Switch
              id="notify-tier-p1"
              aria-label="P1 · 常规完成与 @ 提及"
              checked={prefs.tiers.p1}
              disabled={!prefs.enabled}
              onCheckedChange={(checked) => {
                handleToggleTier('p1', checked);
              }}
            />
          }
        />

        <SettingsRow
          data-testid="notify-tier-p2-row"
          title={pick({
            zh: 'P2 · 静默巡检与后台例行',
            en: 'P2 · Background routines & patrols',
          })}
          description={pick({
            zh: '定时任务主动推送、低优先级巡检与后台例行汇报',
            en: 'Proactive scheduled messages, routine patrols, and background updates',
          })}
          control={
            <Switch
              id="notify-tier-p2"
              aria-label="P2 · 静默巡检与后台例行"
              checked={prefs.tiers.p2}
              disabled={!prefs.enabled}
              onCheckedChange={(checked) => {
                handleToggleTier('p2', checked);
              }}
            />
          }
        />
      </SettingsGroup>

      <SettingsGroup
        title={pick({ zh: '免打扰（DND）与定时', en: 'Do Not Disturb (DND)' })}
      >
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
          description={dndDescription}
          control={
            <div className="flex items-center gap-2">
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
            zh: 'P0 Needs you 穿透',
            en: 'Allow P0 Needs you bypass',
          })}
          description={pick({
            zh: '开启免打扰时，P0 审批与报错仍穿透保持暖琥珀提示（同步影响侧栏未读与 Tasks 徽标）',
            en: 'Keep warm-amber P0 approvals & errors visible during DND across sidebar unread and Tasks indicator',
          })}
          control={
            <Switch
              id="dnd-p0-bypass"
              aria-label={pick({
                zh: 'P0 Needs you 穿透',
                en: 'Allow P0 Needs you bypass',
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
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-medium text-foreground">
                {pick({ zh: '定时免打扰', en: 'Scheduled DND' })}
              </div>
              <div className="mt-0.5 text-[12px] text-muted-foreground">
                {scheduleError
                  ? pick({
                      zh: '请选择不同的起止时间以启用定时免打扰',
                      en: 'Choose different start and end times for scheduled DND',
                    })
                  : overnight
                    ? pick({
                        zh: `每天 ${scheduleDraft.start} 至 次日 ${scheduleDraft.end} 自动进入免打扰`,
                        en: `Daily from ${scheduleDraft.start} to Next day ${scheduleDraft.end}`,
                      })
                    : pick({
                        zh: `每天 ${scheduleDraft.start} 至 ${scheduleDraft.end} 自动进入免打扰`,
                        en: `Daily from ${scheduleDraft.start} to ${scheduleDraft.end}`,
                      })}
              </div>
            </div>
            <Switch
              id="dnd-schedule-enabled"
              aria-label={pick({ zh: '定时免打扰', en: 'Scheduled DND' })}
              checked={prefs.dnd.schedule.enabled}
              onCheckedChange={(checked) => {
                setDnd({
                  schedule: { ...prefs.dnd.schedule, enabled: checked },
                });
              }}
            />
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <span className="text-[12px] text-muted-foreground">
              {pick({ zh: '开始', en: 'Start' })}
            </span>
            <Select
              value={scheduleDraft.start}
              disabled={!prefs.dnd.schedule.enabled}
              onValueChange={(value) => {
                handleScheduleTimeChange('start', value);
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label={pick({
                  zh: '免打扰开始时间',
                  en: 'DND start time',
                })}
                aria-invalid={Boolean(scheduleError) || undefined}
                data-testid="dnd-schedule-start"
                className="w-[92px] font-mono tabular-nums"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {timeChoices.map((time) => (
                  <SelectItem
                    key={`start-${time}`}
                    value={time}
                    className="font-mono tabular-nums"
                  >
                    {time}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <span className="text-[12px] text-muted-foreground">–</span>

            <span className="text-[12px] text-muted-foreground">
              {pick({ zh: '结束', en: 'End' })}
            </span>
            <Select
              value={scheduleDraft.end}
              disabled={!prefs.dnd.schedule.enabled}
              onValueChange={(value) => {
                handleScheduleTimeChange('end', value);
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label={pick({ zh: '免打扰结束时间', en: 'DND end time' })}
                aria-invalid={Boolean(scheduleError) || undefined}
                data-testid="dnd-schedule-end"
                className="w-[92px] font-mono tabular-nums"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {timeChoices.map((time) => (
                  <SelectItem
                    key={`end-${time}`}
                    value={time}
                    className="font-mono tabular-nums"
                  >
                    {time}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            {overnight && !scheduleError && (
              <span
                data-testid="dnd-overnight-hint"
                className="text-[11px] font-medium text-muted-foreground tabular-nums"
              >
                {pick({
                  zh: `次日 ${scheduleDraft.end}`,
                  en: `Next day ${scheduleDraft.end}`,
                })}
              </span>
            )}
          </div>

          {scheduleError && (
            <p
              role="alert"
              data-testid="dnd-schedule-error"
              className="text-[11px] text-[var(--destructive)]"
            >
              {scheduleError}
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
            <span>
              {pick({ zh: '按分组静音（TeamFolder）', en: 'Mute by folder' })}
            </span>
            <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
              {teamFolders.length}
            </span>
          </span>
        }
      >
        {teamFolders.length > 0 ? (
          <CollapsibleSettingsList
            items={teamFolders}
            limit={5}
            ariaLabel={pick({ zh: '分组静音列表', en: 'Folder mute list' })}
            testIdPrefix="mute-folders"
            getKey={(folder) => folder.id}
            expandLabel={(remaining) =>
              pick({
                zh: `展开其余 ${remaining} 项`,
                en: `Show ${remaining} more`,
              })
            }
            collapseLabel={pick({ zh: '收起', en: 'Show less' })}
            renderItem={(folder) => {
              const muted = prefs.mutedFolderIds.includes(folder.id);
              const busy = pendingFolderIds.has(folder.id);
              return (
                <div className="flex min-h-[44px] items-center justify-between gap-3 px-4 py-2.5">
                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                    <Folder
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-[13px] font-medium text-foreground">
                        {folder.name}
                      </div>
                      <div className="text-[11px] text-muted-foreground tabular-nums">
                        {pick({
                          zh: `${folder.botIds.length} 个 Bot`,
                          en: `${folder.botIds.length} bots`,
                        })}
                      </div>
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
                        zh: `静音分组 ${folder.name}`,
                        en: `Mute folder ${folder.name}`,
                      })}
                      checked={muted}
                      disabled={busy}
                      onCheckedChange={(checked) => {
                        void handleToggleFolderMute(folder, checked);
                      }}
                    />
                  </div>
                </div>
              );
            }}
          />
        ) : (
          <div className="px-4 py-3 text-[12px] text-muted-foreground">
            {pick({
              zh: '暂无本地分组，可在左侧栏创建 TeamFolder 后按分组批量静音。',
              en: 'No local team folders yet. Create folders in the sidebar to mute bots in bulk.',
            })}
          </div>
        )}
      </SettingsGroup>

      <SettingsGroup
        title={
          <span className="inline-flex items-center gap-1.5">
            <span>{pick({ zh: '按 Bot 独立静音', en: 'Mute by bot' })}</span>
            <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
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
                      <div className="flex items-baseline gap-2">
                        <span className="truncate font-mono text-[13px] font-medium text-foreground">
                          @{bot.handle}
                        </span>
                        <span className="truncate text-[12px] text-muted-foreground">
                          {bot.display_name}
                        </span>
                      </div>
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
                        zh: `静音 @${bot.handle}`,
                        en: `Mute @${bot.handle}`,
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
          <div className="px-4 py-3 text-[12px] text-muted-foreground">
            {pick({
              zh: '控制面尚未创建任何 Bot。',
              en: 'No bots registered on the control plane.',
            })}
          </div>
        )}
      </SettingsGroup>

      <WhereToChange>
        {pick({
          zh: `分级偏好与免打扰设置保存在本机并立即联动侧栏、底栏与系统通知（跨设备同步将在服务端后续版本接入）。系统通知权限由${isDesktop() ? '系统设置' : '浏览器'}决定，App 改不了。`,
          en: `Tiered preferences and DND save locally and sync immediately with the sidebar, status bar, and OS alerts (cross-device sync planned for BE-Wave 3). OS permission is managed by ${isDesktop() ? 'System Settings' : 'the browser'}.`,
        })}
      </WhereToChange>
    </div>
  );
}

function PermissionRow({
  permission,
  onAsk,
}: {
  permission: ReturnType<typeof useNotificationPermission>['permission'];
  onAsk: () => void;
}) {
  const { pick } = useI18n();
  if (permission === null) return null;

  if (permission === 'granted') {
    return (
      <SettingsRow
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        description={
          <span role="status">
            {pick({
              zh: '系统允许通知。',
              en: 'System notifications are allowed.',
            })}
          </span>
        }
        control={
          <SettingsStatusBadge tone="ready">
            {pick({ zh: '已授权', en: 'Granted' })}
          </SettingsStatusBadge>
        }
      />
    );
  }

  if (permission === 'unknown') {
    return (
      <SettingsRow
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        description={
          <span role="status">
            {pick({
              zh: `无法确认系统是否允许通知，请到系统设置里查看。${NOT_READABLE}`,
              en: 'Unable to verify system notification permission; check System Settings.',
            })}
          </span>
        }
        control={
          <SettingsStatusBadge tone="neutral">
            {pick({ zh: '未确认', en: 'Unknown' })}
          </SettingsStatusBadge>
        }
      />
    );
  }

  if (permission === 'unsupported') {
    return (
      <SettingsRow
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        description={
          <span role="status" className="text-[var(--destructive)]">
            {pick({
              zh: '这个浏览器不支持系统通知。',
              en: 'This browser does not support system notifications.',
            })}
          </span>
        }
        control={
          <SettingsStatusBadge tone="error">
            {pick({ zh: '不支持', en: 'Unsupported' })}
          </SettingsStatusBadge>
        }
      />
    );
  }

  if (permission === 'default') {
    return (
      <SettingsRow
        title={pick({ zh: '系统通知权限', en: 'System permission' })}
        description={
          <span role="status">
            {pick({
              zh: '还没有向系统申请通知的权限。第一次要发通知时会申请，也可以现在申请。',
              en: 'Notification permission has not been requested yet.',
            })}
          </span>
        }
        control={
          <div className="flex items-center gap-2">
            <SettingsStatusBadge tone="neutral">
              {pick({ zh: '未申请', en: 'Not requested' })}
            </SettingsStatusBadge>
            <Button variant="outline" size="sm" onClick={onAsk}>
              {pick({ zh: '申请通知权限', en: 'Request permission' })}
            </Button>
          </div>
        }
      />
    );
  }

  const tone: SettingsStatusTone = 'error';
  return (
    <div
      role="alert"
      className="flex flex-wrap items-start justify-between gap-3 px-4 py-3"
    >
      <div className="min-w-0 flex-1">
        <p className="text-[13px] font-medium text-[var(--destructive)]">
          {pick({
            zh: '系统没有允许通知',
            en: 'System notifications are blocked',
          })}
        </p>
        <p className="mt-0.5 text-[12px] text-muted-foreground">
          {isDesktop()
            ? pick({
                zh: DENIED_HOW.desktop,
                en: 'Enable notifications for Ello in System Settings → Notifications.',
              })
            : pick({
                zh: DENIED_HOW.browser,
                en: 'Allow notifications for this site in your browser settings.',
              })}
        </p>
      </div>
      <SettingsStatusBadge tone={tone}>
        {pick({ zh: '已拒绝', en: 'Denied' })}
      </SettingsStatusBadge>
    </div>
  );
}
