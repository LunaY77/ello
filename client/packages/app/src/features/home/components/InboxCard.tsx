import { Check, ChevronRight, Loader2, RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { BotAvatar } from '@/components/bot-avatar';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { paths } from '@/config/paths';
import {
  extractSoulEditProposalFromInbox,
  isSoulEditInboxItem,
  SoulEditProposalCard,
} from '@/features/approvals';
import { useI18n } from '@/hooks/use-i18n';
import {
  createIdempotencyKey,
  type Bot,
  type InboxItem,
  type InboxResolveRequest,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigateTo } from '@/lib/navigation';
import { cn } from '@/utils/cn';

interface InboxCardProps {
  item: InboxItem;
  bot?: Bot;
  onResolve: (
    item: InboxItem,
    payload: InboxResolveRequest,
    idempotencyKey?: string,
  ) => Promise<void>;
}

interface ParsedChoiceOption {
  id: string;
  label: string;
  recommended?: boolean;
}

function summarizeCommand(command?: string): string {
  if (!command) return '';
  const parts = command.split(' && ');
  const first = parts[0] ?? command;
  return parts.length > 1 ? `${first} …` : first;
}

function extractCommand(payload: Record<string, unknown>): string | undefined {
  if (typeof payload.command === 'string') return payload.command;
  if (typeof payload.command_or_args === 'string') {
    return payload.command_or_args;
  }
  return undefined;
}

function extractOptions(
  payload: Record<string, unknown>,
): ParsedChoiceOption[] {
  const raw = payload.options;
  if (!Array.isArray(raw)) return [];
  const out: ParsedChoiceOption[] = [];
  for (const entry of raw) {
    if (typeof entry !== 'object' || entry === null) continue;
    const obj = entry as Record<string, unknown>;
    if (typeof obj.id === 'string' && typeof obj.label === 'string') {
      out.push({
        id: obj.id,
        label: obj.label,
        recommended: Boolean(obj.recommended),
      });
    }
  }
  return out;
}

/** 单条待办卡片（统一 `InboxItem`：纯 string 标题 + 实时 UTC ISO 8601 相对时间 + 强类型决议）。 */
export function InboxCard({ item, bot, onResolve }: InboxCardProps) {
  const { t, pick } = useI18n();
  const payload = item.payload as Record<string, unknown>;
  const options = useMemo(() => extractOptions(payload), [payload]);
  const command = extractCommand(payload);

  const [selectedOption, setSelectedOption] = useState(
    () => options.find((o) => o.recommended)?.id ?? options[0]?.id ?? '',
  );
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const mountedRef = useRef(true);
  const idempotencyKeysRef = useRef<Map<string, string>>(new Map());

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const commit = useCallback(
    async (req: InboxResolveRequest) => {
      if (busy) return;
      setBusy(true);
      const enrichedReq: InboxResolveRequest =
        item.args_hash && !req.expected_args_hash
          ? { ...req, expected_args_hash: item.args_hash }
          : req;
      const cacheKey = `${item.id}:${item.revision}:${JSON.stringify(enrichedReq)}`;
      let idempotencyKey = idempotencyKeysRef.current.get(cacheKey);
      if (!idempotencyKey) {
        idempotencyKey = createIdempotencyKey();
        idempotencyKeysRef.current.set(cacheKey, idempotencyKey);
      }
      try {
        await onResolve(item, enrichedReq, idempotencyKey);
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
    [busy, item, onResolve],
  );

  const openChatHref = item.session_id
    ? paths.session.getHref(item.session_id)
    : paths.bot.getHref(item.bot_id);

  // Command approval & browser_write / computer_foreground
  if (
    item.kind === 'cmd' ||
    item.kind === 'browser_write' ||
    item.kind === 'computer_foreground'
  ) {
    if (item.state !== 'pending') {
      return (
        <InboxReceipt
          text={
            item.outcome === 'denied' || item.state === 'rejected'
              ? t('home.rejected')
              : t('home.allowed')
          }
          code={summarizeCommand(command)}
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
          {item.title}
        </h3>
        {command && (
          <div className="overflow-x-auto rounded-lg border border-border bg-muted/70 px-3 py-2 font-mono text-xs text-foreground">
            <span aria-hidden className="text-muted-foreground select-none">
              ${' '}
            </span>
            {command}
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
              const argsHashField = item.args_hash
                ? { expected_args_hash: item.args_hash }
                : {};
              const payload: InboxResolveRequest =
                item.kind === 'cmd'
                  ? {
                      kind: 'cmd',
                      decision: 'deny',
                      remember_scope: 'once',
                      decided_via: 'app',
                      ...argsHashField,
                    }
                  : item.kind === 'browser_write'
                    ? {
                        kind: 'browser_write',
                        decision: 'deny',
                        decided_via: 'app',
                        ...argsHashField,
                      }
                    : {
                        kind: 'computer_foreground',
                        decision: 'deny',
                        decided_via: 'app',
                        ...argsHashField,
                      };
              void commit(payload);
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
              const argsHashField = item.args_hash
                ? { expected_args_hash: item.args_hash }
                : {};
              const payload: InboxResolveRequest =
                item.kind === 'cmd'
                  ? {
                      kind: 'cmd',
                      decision: 'allow',
                      remember_scope: 'once',
                      decided_via: 'app',
                      ...argsHashField,
                    }
                  : item.kind === 'browser_write'
                    ? {
                        kind: 'browser_write',
                        decision: 'allow',
                        decided_via: 'app',
                        ...argsHashField,
                      }
                    : {
                        kind: 'computer_foreground',
                        decision: 'allow',
                        decided_via: 'app',
                        ...argsHashField,
                      };
              void commit(payload);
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
    if (item.state !== 'pending') {
      const resolution = item.resolution as Record<string, unknown> | null;
      const chosenIds = Array.isArray(resolution?.selected_option_ids)
        ? (resolution.selected_option_ids as string[])
        : [];
      const picked = options.find((opt) => chosenIds.includes(opt.id));
      return (
        <InboxReceipt
          text={`${t('home.answered')}${picked ? `：${picked.label}` : ''}`}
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
          {item.title}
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
                <span className="min-w-0 flex-1">{opt.label}</span>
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
                kind: 'choice',
                decision: 'selected',
                selected_option_ids: [selectedOption],
                note: note.trim() || null,
                decided_via: 'app',
              });
            }}
          >
            {t('home.sendAnswer')}
          </Button>
        </div>
      </article>
    );
  }

  // Memory candidate
  if (item.kind === 'memory_candidate') {
    if (item.state !== 'pending') {
      return (
        <InboxReceipt
          text={
            item.state === 'rejected' ? t('home.rejected') : t('home.allowed')
          }
        />
      );
    }
    return (
      <article
        aria-labelledby={`inbox-title-${item.id}`}
        className="flex flex-col gap-3 rounded-xl border border-border bg-card p-4 shadow-sm"
      >
        <CardMeta
          item={item}
          bot={bot}
          kindLabel={pick({ zh: '记忆候选', en: 'Memory candidate' })}
        />
        <h3
          id={`inbox-title-${item.id}`}
          className="text-sm font-semibold text-card-foreground"
        >
          {item.title}
        </h3>
        {item.summary && (
          <p className="text-xs text-muted-foreground">{item.summary}</p>
        )}
        <div className="flex items-center justify-end gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => {
              void commit({
                kind: 'memory_candidate',
                action: 'reject',
                decided_via: 'app',
              });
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
              void commit({
                kind: 'memory_candidate',
                action: 'accept',
                decided_via: 'app',
              });
            }}
          >
            {t('home.allow')}
          </Button>
        </div>
      </article>
    );
  }

  // SOUL.md edit proposal card
  if (isSoulEditInboxItem(item)) {
    return (
      <SoulEditProposalCard
        proposal={extractSoulEditProposalFromInbox(item)}
        sessionId={item.session_id}
      />
    );
  }

  // Browser handoff
  if (item.kind === 'browser_handoff') {
    if (item.state !== 'pending') {
      return <InboxReceipt text={t('home.allowed')} />;
    }
    return (
      <article
        aria-labelledby={`inbox-title-${item.id}`}
        className="flex flex-col gap-3 rounded-xl border border-border bg-card p-4 shadow-sm"
      >
        <CardMeta
          item={item}
          bot={bot}
          kindLabel={pick({ zh: '浏览器接力', en: 'Browser handoff' })}
        />
        <h3
          id={`inbox-title-${item.id}`}
          className="text-sm font-semibold text-card-foreground"
        >
          {item.title}
        </h3>
        <div className="flex items-center justify-end gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => {
              void commit({
                kind: 'browser_handoff',
                action: 'cancel',
                decided_via: 'app',
              });
            }}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="button"
            variant="default"
            size="sm"
            disabled={busy}
            onClick={() => {
              void commit({
                kind: 'browser_handoff',
                action: 'completed',
                decided_via: 'app',
              });
            }}
          >
            {pick({ zh: '已完成验证', en: 'Mark completed' })}
          </Button>
        </div>
      </article>
    );
  }

  // Delivery / workflow failure (`fail`)
  if (item.state === 'resolved') {
    return <InboxReceipt text={t('home.resent')} />;
  }
  if (item.state === 'ignored') {
    return <InboxReceipt text={t('home.ignored')} />;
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
        {item.title}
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
            void commit({ kind: 'fail', action: 'ignore', decided_via: 'app' });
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
            void commit({ kind: 'fail', action: 'retry', decided_via: 'app' });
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
  item: InboxItem;
  bot?: Bot;
  kindLabel: string;
  isError?: boolean;
}) {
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
            botId={bot.id}
            icon={bot.icon}
            color={bot.color}
            avatar={bot.avatar_ref}
            name={bot.name}
            size="xs"
          />
        )}
        <span className="font-sans font-medium text-foreground">
          {bot?.name ?? item.bot_id}
        </span>
        <span aria-hidden>·</span>
        <span className="tabular-nums">
          <RelativeTime value={item.created_at} mode="ago" />
        </span>
      </span>
    </div>
  );
}

function InboxReceipt({ text, code }: { text: string; code?: string }) {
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
    </div>
  );
}
