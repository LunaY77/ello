import { Check, ChevronRight, Loader2, RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { paths } from '@/config/paths';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkbenchBot, WorkbenchInboxItem } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigateTo } from '@/lib/navigation';
import { cn } from '@/utils/cn';

interface InboxCardProps {
  item: WorkbenchInboxItem;
  bot?: WorkbenchBot;
  onUpdate: (id: string, patch: Partial<WorkbenchInboxItem>) => Promise<void>;
}

function summarizeCommand(command?: string): string {
  if (!command) return '';
  const parts = command.split(' && ');
  const first = parts[0] ?? command;
  return parts.length > 1 ? `${first} …` : first;
}

/** 单条待办卡片：支持命令审批（cmd）、单选决策（choice）、发送失败（fail），处理后就地切换为带撤销的回执。 */
export function InboxCard({ item, bot, onUpdate }: InboxCardProps) {
  const { t, pick } = useI18n();
  const [selectedOption, setSelectedOption] = useState(
    () => item.selectedOption ?? item.options?.[0]?.id ?? '',
  );
  const [note, setNote] = useState(() => item.note ?? '');
  const [busy, setBusy] = useState(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const commit = useCallback(
    async (patch: Partial<WorkbenchInboxItem>) => {
      if (busy) return;
      setBusy(true);
      try {
        await onUpdate(item.id, patch);
      } catch (error: unknown) {
        if (mountedRef.current) {
          toast.error(describeError(error).text);
        }
      } finally {
        if (mountedRef.current) {
          setBusy(false);
        }
      }
    },
    [busy, item.id, onUpdate],
  );

  const openChatHref = item.sessionId.startsWith('home-')
    ? paths.bot.getHref(item.botId)
    : paths.session.getHref(item.sessionId);

  // Command approval
  if (item.kind === 'cmd') {
    if (item.state !== 'pending') {
      return (
        <InboxReceipt
          text={item.state === 'done' ? t('home.allowed') : t('home.rejected')}
          code={summarizeCommand(item.command)}
          onUndo={() => {
            void commit({ state: 'pending' });
          }}
        />
      );
    }

    return (
      <article
        aria-labelledby={`inbox-title-${item.id}`}
        className="flex flex-col gap-3 rounded-xl border border-border bg-card p-4 shadow-sm"
      >
        <CardMeta item={item} bot={bot} kindLabel={t('home.kindCmd')} />
        <h3
          id={`inbox-title-${item.id}`}
          className="text-sm font-semibold text-card-foreground"
        >
          {pick(item.title)}
        </h3>
        {item.command && (
          <div className="overflow-x-auto rounded-lg border border-border bg-muted/70 px-3 py-2 font-mono text-xs text-foreground">
            <span aria-hidden className="text-muted-foreground select-none">
              ${' '}
            </span>
            {item.command}
          </div>
        )}
        <div className="flex items-center gap-2 pt-0.5">
          <button
            type="button"
            onClick={() => {
              navigateTo(openChatHref);
            }}
            className="inline-flex items-center gap-0.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            {t('home.viewChat')}
            <ChevronRight aria-hidden className="size-3.5" />
          </button>
          <span className="flex-1" />
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => {
              void commit({ state: 'rejected' });
            }}
          >
            {t('home.reject')}
          </Button>
          <Button
            type="button"
            variant="default"
            size="sm"
            disabled={busy}
            onClick={() => {
              void commit({ state: 'done' });
            }}
          >
            {t('home.allow')}
          </Button>
        </div>
      </article>
    );
  }

  // Choice decision
  if (item.kind === 'choice') {
    const options = item.options ?? [];
    if (item.state !== 'pending') {
      const picked = options.find(
        (opt) => opt.id === (item.selectedOption ?? selectedOption),
      );
      const pickedLabel = picked ? pick(picked.label) : '';
      return (
        <InboxReceipt
          text={`${t('home.answered')}：${pickedLabel}`}
          onUndo={() => {
            void commit({ state: 'pending' });
          }}
        />
      );
    }

    return (
      <article
        aria-labelledby={`inbox-title-${item.id}`}
        className="flex flex-col gap-3 rounded-xl border border-border bg-card p-4 shadow-sm"
      >
        <CardMeta item={item} bot={bot} kindLabel={t('home.kindChoice')} />
        <h3
          id={`inbox-title-${item.id}`}
          className="text-sm font-semibold text-card-foreground"
        >
          {pick(item.title)}
        </h3>
        <RadioGroup
          value={selectedOption}
          onValueChange={setSelectedOption}
          aria-labelledby={`inbox-title-${item.id}`}
          className="gap-2"
        >
          {options.map((opt) => {
            const checked = selectedOption === opt.id;
            const inputId = `inbox-${item.id}-opt-${opt.id}`;
            return (
              <label
                key={opt.id}
                htmlFor={inputId}
                className={cn(
                  'flex cursor-pointer items-center gap-2.5 rounded-lg border px-3 py-2 text-sm transition-colors',
                  checked
                    ? 'border-primary/50 bg-primary/5 text-foreground'
                    : 'border-border bg-background/60 text-foreground hover:bg-muted/50',
                )}
              >
                <RadioGroupItem id={inputId} value={opt.id} />
                <span className="min-w-0 flex-1">{pick(opt.label)}</span>
                {opt.recommended && (
                  <span className="rounded-full bg-secondary px-2 py-0.5 text-2xs font-medium text-muted-foreground">
                    {t('home.recommended')}
                  </span>
                )}
              </label>
            );
          })}
        </RadioGroup>
        <div className="flex items-center gap-2">
          <label className="sr-only" htmlFor={`inbox-note-${item.id}`}>
            {t('home.replyOptional')}
          </label>
          <Input
            id={`inbox-note-${item.id}`}
            value={note}
            placeholder={t('home.replyOptional')}
            onChange={(event) => {
              setNote(event.target.value);
            }}
            className="h-8 flex-1 text-sm"
          />
          <Button
            type="button"
            variant="default"
            size="sm"
            disabled={busy || !selectedOption}
            onClick={() => {
              void commit({
                state: 'done',
                selectedOption,
                note: note.trim(),
              });
            }}
          >
            {t('home.sendAnswer')}
          </Button>
        </div>
      </article>
    );
  }

  // Delivery failure
  if (item.state === 'done') {
    return <InboxReceipt text={t('home.resent')} />;
  }
  if (item.state === 'ignored') {
    return (
      <InboxReceipt
        text={t('home.ignored')}
        onUndo={() => {
          void commit({ state: 'pending' });
        }}
      />
    );
  }

  return (
    <article
      aria-labelledby={`inbox-title-${item.id}`}
      className="flex flex-col gap-3 rounded-xl border border-border bg-card p-4 shadow-sm"
    >
      <CardMeta item={item} bot={bot} kindLabel={t('home.kindFail')} isError />
      <h3
        id={`inbox-title-${item.id}`}
        className="text-sm font-semibold text-card-foreground"
      >
        {pick(item.title)}
      </h3>
      <div className="flex items-center gap-2">
        <button
          type="button"
          onClick={() => {
            navigateTo(openChatHref);
          }}
          className="inline-flex items-center gap-0.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
        >
          {t('home.viewChat')}
          <ChevronRight aria-hidden className="size-3.5" />
        </button>
        <span className="flex-1" />
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={busy}
          onClick={() => {
            void commit({ state: 'ignored' });
          }}
        >
          {t('home.ignore')}
        </Button>
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={busy}
          onClick={() => {
            void commit({ state: 'done' });
          }}
        >
          {busy ? (
            <>
              <Loader2 className="animate-spin" />
              {t('home.retrying')}
            </>
          ) : (
            <>
              <RefreshCw />
              {t('home.retry')}
            </>
          )}
        </Button>
      </div>
    </article>
  );
}

function CardMeta({
  item,
  bot,
  kindLabel,
  isError = false,
}: {
  item: WorkbenchInboxItem;
  bot?: WorkbenchBot;
  kindLabel: string;
  isError?: boolean;
}) {
  const { t } = useI18n();
  return (
    <div className="flex items-center justify-between gap-2 text-xs">
      <span
        className={cn(
          'inline-flex items-center gap-1.5 font-medium',
          isError ? 'text-destructive' : 'text-muted-foreground',
        )}
      >
        <span
          aria-hidden
          className={cn(
            'size-1.5 rounded-full',
            isError ? 'bg-destructive' : 'bg-primary',
          )}
        />
        {kindLabel}
      </span>

      <span className="inline-flex items-center gap-1.5 text-muted-foreground">
        {bot && (
          <BotAvatar
            icon={bot.icon}
            color={bot.color}
            avatar={bot.avatar}
            size="xs"
          />
        )}
        <span className="font-mono text-foreground">@{item.botId}</span>
        <span aria-hidden>·</span>
        <span className="tabular-nums">
          {t('home.minAgo', { n: item.minsAgo })}
        </span>
      </span>
    </div>
  );
}

function InboxReceipt({
  text,
  code,
  onUndo,
}: {
  text: string;
  code?: string;
  onUndo?: () => void;
}) {
  const { t } = useI18n();
  return (
    <div className="flex items-center gap-2.5 rounded-xl border border-border/80 bg-muted/40 px-4 py-2.5 text-xs text-muted-foreground">
      <span
        aria-hidden
        className="inline-grid size-5 shrink-0 place-items-center rounded-full bg-success/15 text-success"
      >
        <Check className="size-3" />
      </span>
      <span className="min-w-0 flex-1 truncate text-foreground">
        {text}
        {code && (
          <>
            {' · '}
            <code className="rounded bg-secondary px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
              {code}
            </code>
          </>
        )}
      </span>
      {onUndo && (
        <button
          type="button"
          onClick={onUndo}
          className="shrink-0 font-medium text-link underline-offset-2 hover:underline"
        >
          {t('common.undo')}
        </button>
      )}
    </div>
  );
}
