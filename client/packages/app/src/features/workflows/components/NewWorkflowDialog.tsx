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
import { useBots, useConnectors, useShell } from '@/features/connection';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type { WorkflowTriggerKind } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

type SchedulePreset = 'everyDay' | 'weekdays' | 'monday' | 'friday' | 'custom';

const PRESET_OPTIONS: readonly {
  value: SchedulePreset;
  key: MessageKey;
}[] = [
  { value: 'everyDay', key: 'wf.everyDay' },
  { value: 'weekdays', key: 'wf.weekdays' },
  { value: 'monday', key: 'wf.monday' },
  { value: 'friday', key: 'wf.friday' },
];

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

/** 新建工作流弹窗（支持 Cron/间隔/事件触发器、提示词与零 Token `precheck_cmd`）。 */
export function NewWorkflowDialog() {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { bots } = useBots();
  const { connectors } = useConnectors();

  const open = useUiStore((state) => state.dialog === 'new-workflow');
  const openDialog = useUiStore((state) => state.openDialog);

  const [name, setName] = useState('');
  const [triggerKind, setTriggerKind] = useState<WorkflowTriggerKind>('cron');
  const [preset, setPreset] = useState<SchedulePreset>('everyDay');
  const [time, setTime] = useState('09:00');
  const [customExpr, setCustomExpr] = useState('0 9 * * *');
  const [prompt, setPrompt] = useState('');
  const [precheckCmd, setPrecheckCmd] = useState('');
  const [botId, setBotId] = useState('');
  const [toConnectorId, setToConnectorId] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open) return;
    setName('');
    setTriggerKind('cron');
    setPreset('everyDay');
    setTime('09:00');
    setCustomExpr('0 9 * * *');
    setPrompt('');
    setPrecheckCmd('');
    setBotId('');
    setToConnectorId('');
  }, [open]);

  const effectiveBotId = botId || bots[0]?.id || '';
  const selectedBot = bots.find((b) => b.id === effectiveBotId);
  const effectiveConnectorId = toConnectorId || connectors[0]?.id || '';
  const selectedConnector = connectors.find(
    (item) => item.id === effectiveConnectorId,
  );

  const handleSubmit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || !effectiveBotId || !shell || submitting) return;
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
              ? customExpr.trim() || 'git.push'
              : null;

      await shell.api.createWorkflow({
        name: trimmed,
        bot_id: effectiveBotId,
        trigger_kind: triggerKind,
        schedule_expr: scheduleExpr,
        prompt: prompt.trim() || trimmed,
        precheck_cmd: precheckCmd.trim() || null,
        precheck_timeout_s: 30,
        target_connector_id: effectiveConnectorId || null,
        delivery_policy: 'on_non_empty',
        overlap_policy: 'skip',
        timezone:
          Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai',
        enabled: true,
      });
      await shell.queryClient.invalidateQueries({ queryKey: ['workflows'] });
      openDialog(null);
      toast.success(t('wf.added'));
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) openDialog(null);
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t('wf.new')}</DialogTitle>
          <DialogDescription className="sr-only">
            {t('wf.new')}
          </DialogDescription>
        </DialogHeader>

        <form
          onSubmit={(event) => {
            void handleSubmit(event);
          }}
          className="flex flex-col gap-4"
        >
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="wf-name">{t('wf.name')}</Label>
            <Input
              id="wf-name"
              value={name}
              onChange={(event) => {
                setName(event.target.value);
              }}
              placeholder={t('wf.namePh')}
              autoFocus
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label>{t('wf.when')}</Label>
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
                        if (kind === 'event') setCustomExpr('pr.failed');
                        if (kind === 'cron') setCustomExpr('0 9 * * *');
                      }}
                      className={cn(
                        'rounded-sm px-2 py-1 text-xs font-medium transition-colors',
                        triggerKind === kind
                          ? 'bg-background text-foreground shadow-sm'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {kind}
                    </button>
                  ),
                )}
              </div>
            </div>

            {triggerKind === 'cron' && (
              <div className="flex flex-wrap items-center gap-2 pt-1">
                <div
                  role="group"
                  aria-label={t('wf.when')}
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

            {(triggerKind === 'interval' || triggerKind === 'event') && (
              <Input
                value={customExpr}
                onChange={(event) => {
                  setCustomExpr(event.target.value);
                }}
                placeholder={
                  triggerKind === 'interval' ? '3600 (seconds)' : 'pr.failed'
                }
                className="mt-1 font-mono text-xs"
              />
            )}
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="wf-prompt">
              {pick({ zh: '执行指令（可选）', en: 'Prompt (optional)' })}
            </Label>
            <Input
              id="wf-prompt"
              value={prompt}
              onChange={(event) => {
                setPrompt(event.target.value);
              }}
              placeholder={pick({
                zh: '留空则默认使用工作流名称作为提示词',
                en: 'Defaults to workflow name if empty',
              })}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="wf-precheck">
              {pick({
                zh: 'Precheck 命令（可选，非零跳过零 Token）',
                en: 'Precheck command (optional, skips LLM on non-zero)',
              })}
            </Label>
            <Input
              id="wf-precheck"
              value={precheckCmd}
              onChange={(event) => {
                setPrecheckCmd(event.target.value);
              }}
              placeholder="git status --porcelain | grep ."
              className="font-mono text-xs"
            />
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label>{t('wf.bot')}</Label>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t('wf.bot')}
                    className="w-full justify-between font-mono text-xs"
                  >
                    <span className="truncate">
                      @{selectedBot?.handle ?? (effectiveBotId || '—')}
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
                      className="justify-between font-mono text-xs"
                    >
                      <span>@{bot.handle}</span>
                      {bot.id === effectiveBotId && (
                        <Check className="size-3.5 text-primary" />
                      )}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label>{t('wf.to')}</Label>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t('wf.to')}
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
                  {connectors.map((connector) => (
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

          <DialogFooter className="mt-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={submitting}
              onClick={() => {
                openDialog(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              size="sm"
              disabled={!name.trim() || !effectiveBotId || submitting}
            >
              {t('common.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
