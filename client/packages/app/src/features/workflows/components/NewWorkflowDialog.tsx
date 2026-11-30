import { Check, ChevronDown } from 'lucide-react';
import { useEffect, useMemo, useState, type SyntheticEvent } from 'react';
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
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type { WorkbenchWorkflow } from '@/lib/api';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const DAY_OPTIONS: readonly {
  value: WorkbenchWorkflow['days'];
  key: MessageKey;
}[] = [
  { value: 'everyDay', key: 'wf.everyDay' },
  { value: 'weekdays', key: 'wf.weekdays' },
  { value: 'monday', key: 'wf.monday' },
  { value: 'friday', key: 'wf.friday' },
];

/** 新建工作流弹窗（挂载到 dialog === 'new-workflow'）。 */
export function NewWorkflowDialog() {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: workbench, refresh } = useWorkbench();

  const open = useUiStore((state) => state.dialog === 'new-workflow');
  const openDialog = useUiStore((state) => state.openDialog);

  const bots = useMemo(() => workbench?.bots ?? [], [workbench?.bots]);
  const connectors = useMemo(
    () => workbench?.connectors ?? [],
    [workbench?.connectors],
  );

  const [name, setName] = useState('');
  const [days, setDays] = useState<WorkbenchWorkflow['days']>('everyDay');
  const [time, setTime] = useState('09:00');
  const [botId, setBotId] = useState('');
  const [toConnector, setToConnector] = useState('');
  const [submitting, setSubmitting] = useState(false);

  // 打开弹窗时初始化表单默认值。
  useEffect(() => {
    if (!open) return;
    setName('');
    setDays('everyDay');
    setTime('09:00');
    setBotId(bots[0]?.id ?? 'dev-lead');
    setToConnector(connectors[0]?.id ?? 'qq');
  }, [open, bots, connectors]);

  const effectiveBotId = botId || bots[0]?.id || 'dev-lead';
  const effectiveConnectorId = toConnector || connectors[0]?.id || 'qq';
  const selectedConnector = connectors.find(
    (item) => item.id === effectiveConnectorId,
  );

  const handleSubmit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || !shell || submitting) return;
    setSubmitting(true);
    try {
      await shell.api.createWorkflow({
        name: trimmed,
        days,
        time: time || '09:00',
        botId: effectiveBotId,
        toConnector: effectiveConnectorId,
      });
      await refresh();
      openDialog(null);
      toast.success(t('wf.added'));
    } catch {
      toast.error(
        pick({ zh: '新建工作流失败，请重试', en: 'Failed to create workflow' }),
      );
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
                aria-label={t('wf.when')}
                className="inline-flex rounded-md border border-border bg-muted/50 p-0.5"
              >
                {DAY_OPTIONS.map((option) => {
                  const active = days === option.value;
                  return (
                    <button
                      key={option.value}
                      type="button"
                      aria-pressed={active}
                      onClick={() => {
                        setDays(option.value);
                      }}
                      className={cn(
                        'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                        active
                          ? 'bg-background text-foreground shadow-sm'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {t(option.key)}
                    </button>
                  );
                })}
              </div>
              <Input
                type="time"
                aria-label={pick({ zh: '执行时刻', en: 'Time' })}
                value={time}
                onChange={(event) => {
                  setTime(event.target.value);
                }}
                className="w-28 font-mono text-xs tabular-nums"
              />
            </div>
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
                    <span className="truncate">@{effectiveBotId}</span>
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
                      <span>@{bot.id}</span>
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
                      {selectedConnector
                        ? pick(selectedConnector.name)
                        : effectiveConnectorId}
                    </span>
                    <ChevronDown className="size-3.5 text-muted-foreground" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="start" className="min-w-44">
                  {connectors.map((connector) => (
                    <DropdownMenuItem
                      key={connector.id}
                      onSelect={() => {
                        setToConnector(connector.id);
                      }}
                      className="justify-between text-xs"
                    >
                      <span>{pick(connector.name)}</span>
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
              disabled={!name.trim() || submitting}
            >
              {t('common.create')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
