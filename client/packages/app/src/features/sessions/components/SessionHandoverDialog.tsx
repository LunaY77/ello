import {
  AlertCircle,
  ArrowRightLeft,
  Check,
  Loader2,
  Search,
} from 'lucide-react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';

import { BotAvatar, HarnessIcon } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import { useI18n } from '@/hooks/use-i18n';
import { isHarnessId, type Bot } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { isMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

/** 会话交接上下文打包策略（与后端 `HandoffStrategy` 一一对应）。 */
export type SessionHandoverStrategy =
  | 'latest_status'
  | 'recent_turns'
  | 'full_transcript';

export interface SessionHandoverPayload {
  targetBotId: string;
  strategy: SessionHandoverStrategy;
  note: string;
}

export interface SessionHandoverDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** 被移交会话的标题（为空时由调用方回退“新会话”）。 */
  sessionTitle: string;
  /** 当前会话是否关联项目目录或 Worktree（决定顶部说明文案）。 */
  hasProject?: boolean;
  /** 当前负责该会话的 Bot ID（在目标列表中置灰并标为“当前负责”）。 */
  currentBotId: string | null;
  bots: readonly Bot[];
  /** 确认移交回调；抛错时留在弹窗内展示错误且保留用户已填备注。 */
  onConfirm: (payload: SessionHandoverPayload) => Promise<void>;
  /** 外部注入提交中状态（供 Storybook / 受控场景）。 */
  loadingOverride?: boolean;
  /** 外部注入错误信息（供 Storybook / 受控场景）。 */
  errorOverride?: string | null;
}

const STRATEGY_OPTIONS: readonly {
  id: SessionHandoverStrategy;
  labelKey:
    | 'handoff.strategyLatest'
    | 'handoff.strategyRecent'
    | 'handoff.strategyFull';
}[] = [
  { id: 'recent_turns', labelKey: 'handoff.strategyRecent' },
  { id: 'latest_status', labelKey: 'handoff.strategyLatest' },
  { id: 'full_transcript', labelKey: 'handoff.strategyFull' },
];

/**
 * 统一会话交接弹窗（收口原 `HandToBotDialog` 与 `HandoffDialog`）：
 * 展示 Bot 唯一名称（无 `@` 前缀）、确定性 C04 `BotAvatar`、引擎图标、上下文交接策略与可选备注（⌘↵），
 * 提交走统一 `POST /v1/sessions/{sid}/handover` 并在成功后由调用方零闪烁切入目标 Bot 接力会话。
 */
export function SessionHandoverDialog({
  open,
  onOpenChange,
  sessionTitle,
  hasProject = false,
  currentBotId,
  bots,
  onConfirm,
  loadingOverride = false,
  errorOverride = null,
}: SessionHandoverDialogProps) {
  const { t } = useI18n();
  const noteId = useId();
  const filterId = useId();

  const [filterQuery, setFilterQuery] = useState('');
  const [selectedBotId, setSelectedBotId] = useState('');
  const [strategy, setStrategy] =
    useState<SessionHandoverStrategy>('recent_turns');
  const [note, setNote] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const busyRef = useRef(false);

  const visibleBots = useMemo(() => {
    const q = filterQuery.trim().toLowerCase();
    const activeList = bots.filter((bot) => !bot.archived_at);
    if (!q) return activeList;
    return activeList.filter(
      (bot) =>
        bot.name.toLowerCase().includes(q) ||
        bot.role.toLowerCase().includes(q) ||
        bot.default_harness_id.toLowerCase().includes(q),
    );
  }, [bots, filterQuery]);

  const eligibleBots = useMemo(
    () =>
      visibleBots.filter(
        (bot) => bot.enabled && !bot.archived_at && bot.id !== currentBotId,
      ),
    [visibleBots, currentBotId],
  );

  const allEligibleBots = useMemo(
    () =>
      bots.filter(
        (bot) => bot.enabled && !bot.archived_at && bot.id !== currentBotId,
      ),
    [bots, currentBotId],
  );

  useEffect(() => {
    if (!open) return;
    setFilterQuery('');
    setSelectedBotId(allEligibleBots[0]?.id ?? '');
    setStrategy('recent_turns');
    setNote('');
    setError(null);
  }, [open, allEligibleBots]);

  const resolvedBotId = eligibleBots.some((bot) => bot.id === selectedBotId)
    ? selectedBotId
    : (eligibleBots[0]?.id ?? '');

  const effectiveSubmitting = submitting || loadingOverride;
  const effectiveError = error ?? errorOverride;
  const submitShortcut = isMac() ? '⌘↵' : 'Ctrl+↵';

  const handleOpenChange = (nextOpen: boolean) => {
    if (effectiveSubmitting && !nextOpen) return;
    onOpenChange(nextOpen);
  };

  const handleListKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (eligibleBots.length === 0 || effectiveSubmitting) return;
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
    event.preventDefault();
    const currentIdx = eligibleBots.findIndex(
      (bot) => bot.id === resolvedBotId,
    );
    const delta = event.key === 'ArrowDown' ? 1 : -1;
    const nextIdx =
      currentIdx < 0
        ? 0
        : (currentIdx + delta + eligibleBots.length) % eligibleBots.length;
    const nextBot = eligibleBots[nextIdx];
    if (nextBot) setSelectedBotId(nextBot.id);
  };

  const handleSubmit = async () => {
    if (!resolvedBotId || busyRef.current || effectiveSubmitting) return;
    busyRef.current = true;
    setSubmitting(true);
    setError(null);
    try {
      await onConfirm({
        targetBotId: resolvedBotId,
        strategy,
        note: note.trim(),
      });
      onOpenChange(false);
    } catch (reason: unknown) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      busyRef.current = false;
      setSubmitting(false);
    }
  };

  const descriptionText = t(
    hasProject ? 'bot.handToBotDesc' : 'bot.handToBotDescNoProject',
    { name: sessionTitle || t('nav.newChat') },
  );

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        data-testid="session-handover-dialog"
        className="gap-0 overflow-hidden rounded-[12px] border border-border bg-popover p-0 text-popover-foreground shadow-lg sm:max-w-[460px]"
      >
        <DialogHeader className="gap-0 px-5 pt-5 pb-3.5 text-left">
          <DialogTitle className="flex items-center gap-2 pr-6 text-base font-semibold text-foreground">
            <ArrowRightLeft
              aria-hidden
              className="size-4 shrink-0 text-muted-foreground"
            />
            <span className="truncate">{t('bot.handToBotTitle')}</span>
          </DialogTitle>
          <DialogDescription className="mt-1 text-xs leading-[18px] text-muted-foreground">
            {descriptionText}
          </DialogDescription>
        </DialogHeader>

        {/* 目标 Bot 单选列表 */}
        <div className="flex flex-col gap-1.5 px-5">
          <span className="text-xs font-medium text-foreground">
            {t('bot.handToBotToLabel')}
          </span>

          {bots.length > 6 ? (
            <div className="relative">
              <Search
                aria-hidden
                className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
              />
              <Input
                id={filterId}
                type="search"
                value={filterQuery}
                disabled={effectiveSubmitting}
                onChange={(event) => {
                  setFilterQuery(event.target.value);
                }}
                placeholder={t('bot.handToBotFilterPh')}
                className="h-8 rounded-[7px] border-border bg-background pr-2.5 pl-7 text-xs"
              />
            </div>
          ) : null}

          {allEligibleBots.length === 0 ? (
            <div className="rounded-[9px] border border-border bg-card px-4 py-7 text-center text-xs text-muted-foreground">
              {t('bot.handToBotNoTarget')}
            </div>
          ) : (
            <div
              role="radiogroup"
              aria-label={t('bot.handToBotToLabel')}
              onKeyDown={handleListKeyDown}
              className="flex max-h-[232px] flex-col gap-0.5 overflow-y-auto rounded-[9px] border border-border bg-card p-1"
            >
              {visibleBots.map((bot) => {
                const isCurrent = bot.id === currentBotId;
                const disabled =
                  isCurrent || !bot.enabled || effectiveSubmitting;
                const selected = resolvedBotId === bot.id && !disabled;
                const engine = isHarnessId(bot.default_harness_id)
                  ? bot.default_harness_id
                  : 'native';
                const subtitle =
                  bot.role.trim() ||
                  bot.default_model ||
                  harnessText(bot.default_harness_id);

                return (
                  <button
                    key={bot.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    disabled={disabled}
                    data-testid={`handover-bot-option-${bot.id}`}
                    onClick={() => {
                      setSelectedBotId(bot.id);
                    }}
                    className={cn(
                      'flex h-[52px] w-full items-center gap-2.5 rounded-[7px] px-2.5 py-1.5 text-left transition-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
                      disabled
                        ? 'cursor-not-allowed opacity-50'
                        : selected
                          ? 'bg-accent text-foreground'
                          : 'pointer-hover:hover:bg-accent/55',
                    )}
                  >
                    <BotAvatar
                      botId={bot.id}
                      icon={bot.icon}
                      color={bot.color}
                      avatar={bot.avatar_ref}
                      name={bot.name}
                      size="md"
                    />
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="flex min-w-0 items-center justify-between gap-2">
                        <span className="truncate font-sans text-sm font-medium text-foreground">
                          {bot.name}
                        </span>
                        <span className="inline-flex shrink-0 items-center gap-1 text-2xs text-muted-foreground">
                          <HarnessIcon engine={engine} className="size-3" />
                          <span>{harnessText(bot.default_harness_id)}</span>
                        </span>
                      </span>
                      <span className="truncate text-xs text-muted-foreground">
                        {subtitle}
                      </span>
                    </span>
                    {isCurrent ? (
                      <span className="shrink-0 rounded-full bg-secondary px-2 py-0.5 text-2xs text-muted-foreground">
                        {t('bot.handToBotHasIt')}
                      </span>
                    ) : !bot.enabled ? (
                      <span className="shrink-0 text-2xs text-muted-foreground">
                        {t('bot.handToBotDisabled')}
                      </span>
                    ) : (
                      <Check
                        aria-hidden
                        className={cn(
                          'size-4 shrink-0 text-foreground',
                          !selected && 'invisible',
                        )}
                      />
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </div>

        {/* 交接上下文策略（紧凑三段切换） */}
        <div className="mt-3 flex flex-col gap-1.5 px-5">
          <span className="text-xs font-medium text-foreground">
            {t('handoff.strategyLabel')}
          </span>
          <div
            role="radiogroup"
            aria-label={t('handoff.strategyLabel')}
            className="grid grid-cols-3 gap-1 rounded-[8px] border border-border bg-card p-1"
          >
            {STRATEGY_OPTIONS.map((option) => {
              const active = strategy === option.id;
              return (
                <button
                  key={option.id}
                  type="button"
                  role="radio"
                  aria-checked={active}
                  disabled={effectiveSubmitting}
                  onClick={() => {
                    setStrategy(option.id);
                  }}
                  className={cn(
                    'truncate rounded-[6px] px-2 py-1 text-center text-2xs font-medium transition-none focus-visible:outline-2 focus-visible:outline-ring',
                    active
                      ? 'bg-accent text-foreground'
                      : 'text-muted-foreground pointer-hover:hover:bg-accent/45 pointer-hover:hover:text-foreground',
                  )}
                >
                  {t(option.labelKey)}
                </button>
              );
            })}
          </div>
        </div>

        {/* 可选交接说明（强制 resize-none 消除原生斜纹拖拽角） */}
        <div className="mt-3.5 flex flex-col gap-1.5 px-5 pb-4">
          <Label
            htmlFor={noteId}
            className="text-xs font-medium text-foreground"
          >
            {t('bot.handToBotInstruction')}
            <span className="font-normal text-muted-foreground">
              {t('bot.handToBotOptional')}
            </span>
          </Label>
          <Textarea
            id={noteId}
            rows={2}
            value={note}
            disabled={effectiveSubmitting || allEligibleBots.length === 0}
            onChange={(event) => {
              setNote(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                (event.metaKey || event.ctrlKey) &&
                event.key === 'Enter' &&
                !event.nativeEvent.isComposing
              ) {
                event.preventDefault();
                void handleSubmit();
              }
            }}
            placeholder={t('bot.handToBotInstructionPh')}
            className="max-h-[132px] min-h-[64px] resize-none rounded-[8px] border-border bg-background px-3 py-2 text-sm text-foreground placeholder:text-muted-foreground focus:border-ring"
          />
        </div>

        {effectiveError ? (
          <div
            role="alert"
            className="mx-5 mb-3 flex items-start gap-2 rounded-[8px] border border-destructive/35 bg-destructive/10 px-3 py-2 text-xs text-destructive"
          >
            <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
            <span className="min-w-0 flex-1 break-words">{effectiveError}</span>
          </div>
        ) : null}

        <DialogFooter className="flex flex-row items-center justify-end gap-2 border-t border-border bg-muted/25 px-5 py-3">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={effectiveSubmitting}
            onClick={() => {
              handleOpenChange(false);
            }}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            variant="default"
            size="sm"
            data-testid="handover-confirm-btn"
            disabled={!resolvedBotId || effectiveSubmitting}
            onClick={() => {
              void handleSubmit();
            }}
          >
            {effectiveSubmitting ? (
              <>
                <Loader2 aria-hidden className="size-3.5 animate-spin" />
                <span>{t('bot.handToBotSubmitting')}</span>
              </>
            ) : (
              <>
                <span>{t('bot.handToBotSubmit')}</span>
                <span className="ml-1 font-mono text-2xs opacity-75">
                  {submitShortcut}
                </span>
              </>
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
