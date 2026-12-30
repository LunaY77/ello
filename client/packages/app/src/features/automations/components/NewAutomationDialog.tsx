import { Check, ChevronDown } from 'lucide-react';
import { useEffect, useState, type SyntheticEvent } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  useBots,
  useConnectorWhitelist,
  useConnectors,
  useShell,
} from '@/features/connection';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type { Automation, AutomationTriggerKind } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { useDialog, useOverlaysActions } from '@/store/overlays';
import { cn } from '@/utils/cn';

type SchedulePreset = 'everyDay' | 'weekdays' | 'monday' | 'friday' | 'custom';

const PRESET_OPTIONS: readonly {
  value: SchedulePreset;
  key: MessageKey;
}[] = [
  { value: 'everyDay', key: 'auto.everyDay' },
  { value: 'weekdays', key: 'auto.weekdays' },
  { value: 'monday', key: 'auto.monday' },
  { value: 'friday', key: 'auto.friday' },
];

const DEFAULT_AUTOMATION_EVENT = 'github.ci_failed';

/** 后端真实发射的 10 类自动化事件（`server/biz/service/connector/`）。 */
const AUTOMATION_EVENT_OPTIONS = [
  'github.ci_failed',
  'github.ci_passed',
  'github.ci_finished',
  'github.pr_conflicted',
  'github.pr_merged',
  'github.pr_closed',
  'github.pr_review_submitted',
  'github.pr_review_comment',
  'github.issue_comment',
  'connector.message',
] as const;

const REGISTERED_CONNECTOR_KINDS = new Set(['github', 'feishu']);

function presetToCron(preset: SchedulePreset, time: string): string {
  const [hRaw = '09', mRaw = '00'] = time.split(':');
  const hour = Number(hRaw) || 9;
  const minute = Number(mRaw) || 0;
  switch (preset) {
    case 'weekdays':
      return `${minute} ${hour} * * 1-5`;
    case 'monday':
      return `${minute} ${hour} * * 1`;
    case 'friday':
      return `${minute} ${hour} * * 5`;
    default:
      return `${minute} ${hour} * * *`;
  }
}

function parseCronPreset(expr: string | null | undefined): {
  preset: SchedulePreset;
  time: string;
  customExpr: string;
} {
  const trimmed = (expr ?? '').trim();
  const match = /^(\d{1,2})\s+(\d{1,2})\s+\*\s+\*\s+(\*|1-5|1|5)$/.exec(
    trimmed,
  );
  if (match) {
    const minute = String(Number(match[1])).padStart(2, '0');
    const hour = String(Number(match[2])).padStart(2, '0');
    const dow = match[3];
    const preset: SchedulePreset =
      dow === '1-5'
        ? 'weekdays'
        : dow === '1'
          ? 'monday'
          : dow === '5'
            ? 'friday'
            : 'everyDay';
    return { preset, time: `${hour}:${minute}`, customExpr: trimmed };
  }
  return {
    preset: trimmed ? 'custom' : 'everyDay',
    time: '09:00',
    customExpr: trimmed || '0 9 * * *',
  };
}

export interface AutomationEditorDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** 传入已有自动化时进入编辑模式（调用 `PATCH /v1/automations/{automation_id}`）；缺省为新建模式。 */
  automation?: Automation | null;
}

/** 自动化创建/编辑弹窗（支持 Cron/间隔/事件/手动触发、执行指令与前置检查命令）。 */
export function AutomationEditorDialog({
  open,
  onOpenChange,
  automation = null,
}: AutomationEditorDialogProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { bots } = useBots();
  const { connectors } = useConnectors();
  const isEdit = automation !== null;

  const [name, setName] = useState('');
  const [triggerKind, setTriggerKind] = useState<AutomationTriggerKind>('cron');
  const [preset, setPreset] = useState<SchedulePreset>('everyDay');
  const [time, setTime] = useState('09:00');
  const [customExpr, setCustomExpr] = useState('0 9 * * *');
  const [prompt, setPrompt] = useState('');
  const [precheckCmd, setPrecheckCmd] = useState('');
  const [skipOnEmptyStdout, setSkipOnEmptyStdout] = useState(true);
  const [botId, setBotId] = useState('');
  const [toConnectorId, setToConnectorId] = useState<string>('__in_app__');
  const [targetPeerId, setTargetPeerId] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open) return;
    if (automation) {
      setName(automation.name);
      setTriggerKind(automation.trigger_kind);
      if (automation.trigger_kind === 'cron') {
        const parsed = parseCronPreset(automation.schedule_expr);
        setPreset(parsed.preset);
        setTime(parsed.time);
        setCustomExpr(parsed.customExpr);
      } else {
        setPreset('custom');
        setTime('09:00');
        setCustomExpr(
          automation.schedule_expr ??
            (automation.trigger_kind === 'event'
              ? DEFAULT_AUTOMATION_EVENT
              : '3600'),
        );
      }
      setPrompt(automation.prompt);
      setPrecheckCmd(automation.precheck_cmd ?? '');
      setSkipOnEmptyStdout(automation.skip_on_empty_stdout ?? true);
      setBotId(automation.bot_id);
      setToConnectorId(automation.target_connector_id ?? '__in_app__');
      setTargetPeerId(automation.target_peer_id ?? '');
    } else {
      setName('');
      setTriggerKind('cron');
      setPreset('everyDay');
      setTime('09:00');
      setCustomExpr('0 9 * * *');
      setPrompt('');
      setPrecheckCmd('');
      setSkipOnEmptyStdout(true);
      setBotId('');
      setToConnectorId('__in_app__');
      setTargetPeerId('');
    }
    // 仅在弹窗打开或切换编辑目标时重置表单，避免异步 refetch connectors 清空用户输入
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, automation?.id]);

  const effectiveBotId = botId || bots[0]?.id || '';
  const selectedBot = bots.find((b) => b.id === effectiveBotId);
  const effectiveConnectorId =
    toConnectorId === '__in_app__' ? '' : toConnectorId;
  const selectableConnectors = connectors.filter(
    (item) =>
      REGISTERED_CONNECTOR_KINDS.has(item.kind) ||
      item.id === automation?.target_connector_id,
  );
  const selectedConnector = selectableConnectors.find(
    (item) => item.id === effectiveConnectorId,
  );
  const { members: whitelistMembers } = useConnectorWhitelist(
    effectiveConnectorId,
    Boolean(open && effectiveConnectorId),
  );

  const triggerKindLabels: Record<AutomationTriggerKind, string> = {
    cron: pick({ zh: '定时', en: 'Schedule' }),
    interval: pick({ zh: '间隔', en: 'Interval' }),
    event: pick({ zh: '事件', en: 'Event' }),
    manual: pick({ zh: '手动', en: 'Manual' }),
  };

  const handleSubmit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || (!isEdit && !effectiveBotId) || !shell || submitting) {
      return;
    }
    setSubmitting(true);
    try {
      const scheduleExpr =
        triggerKind === 'cron'
          ? preset === 'custom'
            ? customExpr.trim() || '0 9 * * *'
            : presetToCron(preset, time || '09:00')
          : triggerKind === 'interval'
            ? customExpr.trim() || '3600'
            : triggerKind === 'event'
              ? customExpr.trim() || DEFAULT_AUTOMATION_EVENT
              : null;
      const normalizedPeerId = effectiveConnectorId
        ? targetPeerId.trim() || null
        : null;

      if (automation) {
        await shell.api.updateAutomation(automation.id, {
          name: trimmed,
          trigger_kind: triggerKind,
          schedule_expr: scheduleExpr,
          prompt: prompt.trim() || trimmed,
          precheck_cmd: precheckCmd.trim() || null,
          skip_on_empty_stdout: skipOnEmptyStdout,
          target_connector_id: effectiveConnectorId || null,
          target_peer_id: normalizedPeerId,
          expected_revision: automation.revision,
        });
        await shell.queryClient.invalidateQueries({
          queryKey: ['automations'],
        });
        onOpenChange(false);
        toast.success(
          pick({ zh: '已保存自动化修改', en: 'Automation updated' }),
        );
      } else {
        await shell.api.createAutomation({
          name: trimmed,
          bot_id: effectiveBotId,
          trigger_kind: triggerKind,
          schedule_expr: scheduleExpr,
          prompt: prompt.trim() || trimmed,
          precheck_cmd: precheckCmd.trim() || null,
          precheck_timeout_s: 30,
          skip_on_empty_stdout: skipOnEmptyStdout,
          target_connector_id: effectiveConnectorId || null,
          target_peer_id: normalizedPeerId,
          delivery_policy: 'on_non_empty',
          overlap_policy: 'skip',
          timezone:
            Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai',
          enabled: true,
        });
        await shell.queryClient.invalidateQueries({
          queryKey: ['automations'],
        });
        onOpenChange(false);
        toast.success(t('auto.added'));
      }
    } catch (error) {
      if (isConflict(error)) {
        await shell.queryClient.invalidateQueries({
          queryKey: ['automations'],
        });
        toast.error(
          pick({
            zh: '自动化已被其他端修改，已自动刷新最新内容',
            en: 'Automation modified concurrently; refreshed latest version',
          }),
        );
      } else {
        toast.error(describeError(error).text);
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>
            {isEdit
              ? pick({ zh: '编辑自动化', en: 'Edit automation' })
              : t('auto.new')}
          </DialogTitle>
          <DialogDescription className="sr-only">
            {isEdit
              ? pick({ zh: '编辑自动化配置', en: 'Edit automation settings' })
              : t('auto.new')}
          </DialogDescription>
        </DialogHeader>

        <form
          onSubmit={(event) => {
            void handleSubmit(event);
          }}
          className="flex flex-col gap-4"
        >
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="auto-name">{t('auto.name')}</Label>
            <Input
              id="auto-name"
              value={name}
              onChange={(event) => {
                setName(event.target.value);
              }}
              placeholder={t('auto.namePh')}
              autoFocus
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label>{t('auto.when')}</Label>
            <div className="flex flex-wrap items-center gap-2">
              <div
                role="group"
                aria-label={pick({ zh: '触发方式', en: 'Trigger kind' })}
                className="inline-flex rounded-md border border-border bg-muted/50 p-0.5"
              >
                {(['cron', 'interval', 'event', 'manual'] as const).map(
                  (kind) => (
                    <button
                      key={kind}
                      type="button"
                      aria-pressed={triggerKind === kind}
                      onClick={() => {
                        setTriggerKind(kind);
                        if (kind === 'interval') setCustomExpr('3600');
                        if (kind === 'event')
                          setCustomExpr(DEFAULT_AUTOMATION_EVENT);
                        if (kind === 'cron') setCustomExpr('0 9 * * *');
                      }}
                      className={cn(
                        'rounded-sm px-2 py-1 text-xs font-medium transition-colors',
                        triggerKind === kind
                          ? 'bg-background text-foreground shadow-sm'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {triggerKindLabels[kind]}
                    </button>
                  ),
                )}
              </div>
            </div>

            {triggerKind === 'cron' && (
              <div className="flex flex-wrap items-center gap-2 pt-1">
                <div
                  role="group"
                  aria-label={t('auto.when')}
                  className="inline-flex rounded-md border border-border bg-muted/50 p-0.5"
                >
                  {PRESET_OPTIONS.map((option) => {
                    const active = preset === option.value;
                    return (
                      <button
                        key={option.value}
                        type="button"
                        aria-pressed={active}
                        onClick={() => {
                          setPreset(option.value);
                        }}
                        className={cn(
                          'rounded-sm px-2 py-1 text-xs font-medium transition-colors',
                          active
                            ? 'bg-background text-foreground shadow-sm'
                            : 'text-muted-foreground hover:text-foreground',
                        )}
                      >
                        {t(option.key)}
                      </button>
                    );
                  })}
                  <button
                    type="button"
                    aria-pressed={preset === 'custom'}
                    onClick={() => {
                      setPreset('custom');
                    }}
                    className={cn(
                      'rounded-sm px-2 py-1 text-xs font-medium transition-colors',
                      preset === 'custom'
                        ? 'bg-background text-foreground shadow-sm'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    Cron
                  </button>
                </div>
                {preset === 'custom' ? (
                  <Input
                    value={customExpr}
                    onChange={(event) => {
                      setCustomExpr(event.target.value);
                    }}
                    placeholder="0 9 * * 1-5"
                    aria-label="Cron expression"
                    className="w-36 font-mono text-xs"
                  />
                ) : (
                  <Input
                    type="time"
                    aria-label={pick({ zh: '执行时刻', en: 'Time' })}
                    value={time}
                    onChange={(event) => {
                      setTime(event.target.value);
                    }}
                    className="w-28 font-mono text-xs tabular-nums"
                  />
                )}
              </div>
            )}

            {triggerKind === 'interval' && (
              <Input
                value={customExpr}
                onChange={(event) => {
                  setCustomExpr(event.target.value);
                }}
                aria-label={pick({
                  zh: '间隔秒数',
                  en: 'Interval seconds',
                })}
                placeholder="3600 (seconds)"
                className="mt-1 font-mono text-xs"
              />
            )}

            {triggerKind === 'event' && (
              <div className="mt-1 flex items-center gap-2">
                <Input
                  value={customExpr}
                  onChange={(event) => {
                    setCustomExpr(event.target.value);
                  }}
                  aria-label={pick({
                    zh: '触发事件名',
                    en: 'Event name',
                  })}
                  placeholder={DEFAULT_AUTOMATION_EVENT}
                  className="flex-1 font-mono text-xs"
                />
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      aria-label={pick({
                        zh: '选择系统事件',
                        en: 'Choose event',
                      })}
                      className="shrink-0 gap-1 text-xs"
                    >
                      <span>{pick({ zh: '预设事件', en: 'Events' })}</span>
                      <ChevronDown className="size-3.5 text-muted-foreground" />
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="min-w-56">
                    {AUTOMATION_EVENT_OPTIONS.map((evt) => (
                      <DropdownMenuItem
                        key={evt}
                        onSelect={() => {
                          setCustomExpr(evt);
                        }}
                        className="justify-between font-mono text-xs"
                      >
                        <span>{evt}</span>
                        {customExpr.trim() === evt && (
                          <Check className="size-3.5 text-primary" />
                        )}
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            )}
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="auto-prompt">
              {pick({ zh: '执行指令（可选）', en: 'Prompt (optional)' })}
            </Label>
            <Input
              id="auto-prompt"
              value={prompt}
              onChange={(event) => {
                setPrompt(event.target.value);
              }}
              placeholder={pick({
                zh: '留空则默认使用自动化名称作为执行说明',
                en: 'Defaults to automation name if left empty',
              })}
            />
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="auto-precheck">
              {pick({
                zh: '前置检查命令（可选）',
                en: 'Pre-run check command (optional)',
              })}
            </Label>
            <Input
              id="auto-precheck"
              value={precheckCmd}
              onChange={(event) => {
                setPrecheckCmd(event.target.value);
              }}
              placeholder="git status --porcelain"
              className="font-mono text-xs"
            />
            <label
              htmlFor="auto-skip-empty-stdout"
              className="flex cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] border border-border-subtle bg-paper-inset px-2.5 py-2 text-xs text-foreground select-none"
            >
              <input
                id="auto-skip-empty-stdout"
                data-testid="auto-skip-empty-stdout"
                type="checkbox"
                checked={skipOnEmptyStdout}
                onChange={(event) => {
                  setSkipOnEmptyStdout(event.target.checked);
                }}
                className="size-3.5 shrink-0 accent-primary"
              />
              <span>
                {pick({
                  zh: '退出码非零 或 标准输出为空时跳过',
                  en: 'Skip on non-zero exit or empty stdout',
                })}
              </span>
            </label>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {!isEdit && (
              <div className="flex flex-col gap-1.5">
                <Label>{t('auto.bot')}</Label>
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      aria-label={t('auto.bot')}
                      className="w-full justify-between font-sans text-xs"
                    >
                      <span className="truncate">
                        {selectedBot?.name ?? (effectiveBotId || '—')}
                      </span>
                      <ChevronDown className="size-3.5 text-muted-foreground" />
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="start" className="min-w-44">
                    {bots.map((bot) => (
                      <DropdownMenuItem
                        key={bot.id}
                        onSelect={() => {
                          setBotId(bot.id);
                        }}
                        className="justify-between font-sans text-xs"
                      >
                        <span>{bot.name}</span>
                        {bot.id === effectiveBotId && (
                          <Check className="size-3.5 text-primary" />
                        )}
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            )}

            <div
              className={cn('flex flex-col gap-1.5', isEdit && 'sm:col-span-2')}
            >
              <Label>{t('auto.to')}</Label>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t('auto.to')}
                    className="w-full justify-between text-xs"
                  >
                    <span className="truncate">
                      {selectedConnector?.name ??
                        pick({ zh: '仅工作台内', en: 'In-app only' })}
                    </span>
                    <ChevronDown className="size-3.5 text-muted-foreground" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="start" className="min-w-44">
                  <DropdownMenuItem
                    onSelect={() => {
                      setToConnectorId('__in_app__');
                      setTargetPeerId('');
                    }}
                    className="justify-between text-xs"
                  >
                    <span>{pick({ zh: '仅工作台内', en: 'In-app only' })}</span>
                    {!effectiveConnectorId && (
                      <Check className="size-3.5 text-primary" />
                    )}
                  </DropdownMenuItem>
                  {selectableConnectors.map((connector) => (
                    <DropdownMenuItem
                      key={connector.id}
                      onSelect={() => {
                        setToConnectorId(connector.id);
                      }}
                      className="justify-between text-xs"
                    >
                      <span>{connector.name}</span>
                      {connector.id === effectiveConnectorId && (
                        <Check className="size-3.5 text-primary" />
                      )}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </div>

          {effectiveConnectorId !== '' && (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="auto-target-peer">
                {pick({ zh: '接收人 ID', en: 'Target peer ID' })}
              </Label>
              <Input
                id="auto-target-peer"
                value={targetPeerId}
                onChange={(event) => {
                  setTargetPeerId(event.target.value);
                }}
                placeholder={
                  selectedConnector?.kind === 'github'
                    ? 'owner/repo#42'
                    : 'ou_xxx / oc_xxx'
                }
                className="font-mono text-xs"
              />
              {whitelistMembers.length > 0 && (
                <div className="flex flex-wrap gap-1.5 pt-0.5">
                  {whitelistMembers.map((member) => (
                    <button
                      key={member.peer_id}
                      type="button"
                      onClick={() => {
                        setTargetPeerId(member.peer_id);
                      }}
                      className={cn(
                        'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-2xs transition-colors',
                        targetPeerId.trim() === member.peer_id
                          ? 'border-primary/40 bg-primary/10 font-medium text-foreground'
                          : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-accent-foreground',
                      )}
                    >
                      <span>{member.display_name || member.peer_id}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          <DialogFooter className="mt-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={submitting}
              onClick={() => {
                onOpenChange(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              size="sm"
              disabled={
                !name.trim() || (!isEdit && !effectiveBotId) || submitting
              }
            >
              {isEdit
                ? pick({ zh: '保存修改', en: 'Save changes' })
                : t('common.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** 新建自动化全局弹窗（由 `overlays.dialog === 'new-automation'` 控制）。 */
export function NewAutomationDialog() {
  const open = useDialog() === 'new-automation';
  const openDialog = useOverlaysActions().openDialog;

  return (
    <AutomationEditorDialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) openDialog(null);
      }}
    />
  );
}
