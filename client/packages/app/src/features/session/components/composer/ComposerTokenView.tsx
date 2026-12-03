import type { NodeViewProps } from '@tiptap/react';
import { NodeViewWrapper } from '@tiptap/react';
import {
  BookMarked,
  Bot,
  FileCode2,
  MessageSquare,
  Terminal,
  X,
} from 'lucide-react';

import { useComposerBots } from './composer-bots-context';

import { BotAvatar } from '@/components/bot-avatar';
import { useI18n } from '@/hooks/use-i18n';
import {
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
    value === 'skill_ref'
  );
}

function tokenStyleClass(kind: ComposerTokenKind): string {
  switch (kind) {
    case 'bot_mention':
      return 'ello-composer-token--bot text-foreground';
    case 'file_mention':
      return 'ello-composer-token--file text-foreground';
    case 'chat_mention':
      return 'ello-composer-token--chat text-foreground';
    case 'slash_command':
      return 'ello-composer-token--cmd text-foreground';
    case 'skill_ref':
      return 'ello-composer-token--skill text-foreground';
  }
}

/**
 * Tiptap 行内原子节点视图：渲染无前导触发符号的 Bot、文件、会话、命令与技能原子芯片。
 */
export function ComposerTokenView({
  node,
  selected,
  deleteNode,
}: NodeViewProps) {
  const { t } = useI18n();
  const bots = useComposerBots();
  const attrs = node.attrs as Record<string, unknown>;
  const kind: ComposerTokenKind = isTokenKind(attrs.kind)
    ? attrs.kind
    : 'bot_mention';
  const id = typeof attrs.id === 'string' ? attrs.id : '';
  const displayLabel = formatTokenDisplayLabel(kind, attrs);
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
        data-token-session-id={sessionId || undefined}
        title={chipTitle}
        className={cn(
          'ello-composer-token group/token inline-flex h-[22px] items-center gap-1 rounded-md border px-1.5 font-mono text-xs leading-none font-medium select-none',
          sessionTitle ? 'max-w-[260px]' : 'max-w-[220px]',
          tokenStyleClass(kind),
          selected && 'ring-2 ring-ring ring-offset-1 ring-offset-card',
        )}
      >
        {kind === 'bot_mention' ? (
          bot ? (
            <BotAvatar
              icon={bot.icon}
              color={bot.color}
              avatar={bot.avatar_ref}
              size="xs"
              className="size-3.5 shrink-0 [&>svg]:size-2.5"
            />
          ) : (
            <Bot aria-hidden className="size-3 shrink-0 text-primary" />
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
          <Terminal aria-hidden className="size-3 shrink-0 text-running" />
        ) : (
          <BookMarked aria-hidden className="size-3 shrink-0 text-success" />
        )}

        <span className="truncate">{displayLabel}</span>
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
