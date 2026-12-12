import type { NodeViewProps } from '@tiptap/react';
import { NodeViewWrapper } from '@tiptap/react';
import {
  BookMarked,
  Bot,
  FileCode2,
  ImageIcon,
  MessageSquare,
  Terminal,
  X,
} from 'lucide-react';
import { useMemo } from 'react';

import {
  useComposerBots,
  useComposerImageContext,
} from './composer-bots-context';

import { BotAvatar } from '@/components/bot-avatar';
import { useI18n } from '@/hooks/use-i18n';
import {
  buildLiveImageIndexMap,
  formatTokenDisplayLabel,
  type ComposerTokenKind,
} from '@/lib/composer';
import { cn } from '@/utils/cn';

function isTokenKind(value: unknown): value is ComposerTokenKind {
  return (
    value === 'bot_mention' ||
    value === 'file_mention' ||
    value === 'chat_mention' ||
    value === 'slash_command' ||
    value === 'skill_ref' ||
    value === 'image_ref'
  );
}

/**
 * Tiptap 行内原子节点视图：
 * - 统一 95% 中性微底芯片（无蓝/绿彩色图标）；
 * - `image_ref` 节点实时从 `draft.attachments` 活图下标派生 `#1..#N`（零重排事务、不污染 Undo 栈）；
 * - 失效图渲染 `Image (missing) · Attach again`（不占活图序号防撞号），点击可重新绑定该 `attachmentId`。
 */
export function ComposerTokenView({
  node,
  selected,
  deleteNode,
}: NodeViewProps) {
  const { t } = useI18n();
  const bots = useComposerBots();
  const { attachments, onReattachImage } = useComposerImageContext();

  const attrs = node.attrs as Record<string, unknown>;
  const kind: ComposerTokenKind = isTokenKind(attrs.kind)
    ? attrs.kind
    : 'bot_mention';
  const id = typeof attrs.id === 'string' ? attrs.id : '';
  const attachmentId =
    kind === 'image_ref'
      ? (typeof attrs.attachmentId === 'string' && attrs.attachmentId) || id
      : '';

  const liveImageIndex = useMemo(() => {
    if (kind !== 'image_ref' || !attachmentId) return null;
    const map = buildLiveImageIndexMap(attachments);
    return map.get(attachmentId) ?? null;
  }, [attachmentId, attachments, kind]);

  const isMissingImage = kind === 'image_ref' && liveImageIndex === null;

  const displayLabel =
    kind === 'image_ref'
      ? isMissingImage
        ? t('composer.missingImageChip')
        : `Image #${liveImageIndex}`
      : formatTokenDisplayLabel(kind, attrs);

  const filePath = typeof attrs.path === 'string' ? attrs.path : '';
  const botId = typeof attrs.botId === 'string' ? attrs.botId : id;
  const sessionId = typeof attrs.sessionId === 'string' ? attrs.sessionId : '';
  const sessionTitle =
    kind === 'bot_mention' && typeof attrs.title === 'string'
      ? attrs.title
      : '';
  const bot =
    kind === 'bot_mention' ? bots.find((item) => item.id === botId) : undefined;
  const chipTitle =
    kind === 'file_mention' && filePath
      ? filePath
      : kind === 'bot_mention' && sessionTitle
        ? `${displayLabel} · ${sessionTitle}`
        : isMissingImage
          ? t('composer.reattachImage')
          : undefined;

  return (
    <NodeViewWrapper
      as="span"
      className="ello-composer-token-wrapper"
      contentEditable={false}
    >
      <span
        data-composer-token="true"
        data-token-kind={kind}
        data-token-id={id}
        data-token-attachment-id={attachmentId || undefined}
        data-token-session-id={sessionId || undefined}
        data-image-missing={isMissingImage ? 'true' : undefined}
        title={chipTitle}
        className={cn(
          'ello-composer-token group/token inline-flex h-[22px] items-center gap-1 rounded-[6px] border px-1.5 text-[12px] leading-none font-medium select-none',
          kind === 'bot_mention' ? 'font-sans' : 'font-mono',
          sessionTitle ? 'max-w-[260px]' : 'max-w-[240px]',
          isMissingImage
            ? 'border-dashed border-[var(--warning-dot)]/60 bg-transparent text-muted-foreground'
            : 'ello-composer-token--neutral text-foreground',
          selected && 'ring-2 ring-ring ring-offset-1 ring-offset-card',
        )}
      >
        {kind === 'bot_mention' ? (
          bot ? (
            <BotAvatar
              botId={bot.id}
              icon={bot.icon}
              color={bot.color}
              avatar={bot.avatar_ref}
              name={bot.name}
              size="xs"
              className="size-3.5 shrink-0 [&>svg]:size-2.5"
            />
          ) : (
            <Bot
              aria-hidden
              className="size-3 shrink-0 text-muted-foreground"
            />
          )
        ) : kind === 'file_mention' ? (
          <FileCode2
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        ) : kind === 'chat_mention' ? (
          <MessageSquare
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        ) : kind === 'slash_command' ? (
          <Terminal
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        ) : kind === 'image_ref' ? (
          <ImageIcon
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        ) : (
          <BookMarked
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        )}

        {isMissingImage && onReattachImage ? (
          <button
            type="button"
            data-testid={`composer-reattach-image-${attachmentId}`}
            onMouseDown={(event) => {
              event.preventDefault();
              event.stopPropagation();
            }}
            onClick={(event) => {
              event.preventDefault();
              event.stopPropagation();
              onReattachImage(attachmentId);
            }}
            className="truncate text-left hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {displayLabel}
          </button>
        ) : (
          <span className="truncate">{displayLabel}</span>
        )}

        {sessionTitle && (
          <span
            data-testid="token-session-scope"
            className="max-w-[96px] truncate font-sans text-2xs font-normal text-muted-foreground"
          >
            · {sessionTitle}
          </span>
        )}

        <button
          type="button"
          tabIndex={-1}
          aria-label={t('composer.removeToken', { label: displayLabel })}
          onMouseDown={(event) => {
            event.preventDefault();
            event.stopPropagation();
          }}
          onClick={(event) => {
            event.preventDefault();
            event.stopPropagation();
            deleteNode();
          }}
          className="-mr-0.5 inline-flex size-3.5 shrink-0 items-center justify-center rounded-sm text-muted-foreground opacity-70 transition-colors duration-[120ms] hover:bg-accent hover:text-foreground hover:opacity-100"
        >
          <X aria-hidden className="size-2.5" />
        </button>
      </span>
    </NodeViewWrapper>
  );
}
