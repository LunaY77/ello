import { useQueryClient } from '@tanstack/react-query';
import {
  BookMarked,
  Bot,
  FileCode2,
  Image as ImageIcon,
  MessageSquare,
  Terminal,
} from 'lucide-react';
import { memo } from 'react';

import './transcript-tokens.css';

import {
  collectTreeFilePaths,
  openBotRef,
  openChatRef,
  openWorkspaceFileRef,
  parseFilePathWithLines,
} from './transcript-ref-actions';
import {
  formatUserTokenDisplayLabel,
  type UserMessageSegment,
  type UserMessageTokenKind,
} from './user-message-tokens';

import { BotAvatar } from '@/components/bot-avatar';
import { useBots, useProjects, useSessions } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { TreeResponse } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { cn } from '@/utils/cn';

type TokenSegment = Exclude<UserMessageSegment, { type: 'text' }>;

function readCachedFilePaths(
  queryClient: ReturnType<typeof useQueryClient>,
): string[] {
  const entries = queryClient.getQueriesData<TreeResponse>({
    queryKey: ['worktree'],
  });
  const paths = new Set<string>();
  for (const [, data] of entries) {
    if (data && Array.isArray(data.entries)) {
      for (const filePath of collectTreeFilePaths(data.entries)) {
        paths.add(filePath);
      }
    }
  }
  return Array.from(paths);
}

function tokenStyleClass(kind: UserMessageTokenKind): string {
  switch (kind) {
    case 'bot_mention':
      return 'ello-transcript-token--bot';
    case 'file_mention':
      return 'ello-transcript-token--file';
    case 'chat_mention':
      return 'ello-transcript-token--chat';
    case 'slash_command':
      return 'ello-transcript-token--cmd';
    case 'skill_ref':
      return 'ello-transcript-token--skill';
    case 'image_ref':
      return 'ello-transcript-token--image';
  }
}

const BASE_CHIP_CLASS =
  'mx-0.5 inline-flex h-[21px] max-w-[220px] items-center gap-1 rounded-md border px-1.5 align-[-3px] font-mono text-xs leading-none font-medium text-foreground';
const INTERACTIVE_CHIP_CLASS =
  'cursor-pointer transition-colors duration-[150ms] hover:bg-accent/80 focus-visible:outline-2 focus-visible:outline-ring';

function BotMentionChip({
  segment,
  displayLabel,
}: {
  segment: Extract<UserMessageSegment, { type: 'bot_mention' }>;
  displayLabel: string;
}) {
  const { t } = useI18n();
  const { bots } = useBots({ include_paused: true });
  const bot = bots.find(
    (item) =>
      item.id === segment.bot_id ||
      item.name.toLowerCase() === segment.name.toLowerCase() ||
      item.name.toLowerCase() === segment.bot_id.toLowerCase(),
  );
  const resolvedLabel = bot?.name ?? displayLabel;
  const title = bot
    ? `${bot.name} · ${harnessText(bot.default_harness_id)}`
    : resolvedLabel;

  return (
    <button
      type="button"
      data-transcript-token="true"
      data-token-kind="bot_mention"
      data-token-raw={segment.raw}
      title={title}
      aria-label={t('ref.openBot', { bot: resolvedLabel })}
      onClick={() => {
        openBotRef(
          bot?.id ?? segment.bot_id,
          { bots },
          t('ref.botNotFound', { bot: resolvedLabel }),
        );
      }}
      className={cn(
        'mx-0.5 inline-flex h-[21px] max-w-[220px] items-center gap-1 rounded-[5px] border px-1.5 align-[-3px] font-sans text-xs leading-none font-medium text-foreground',
        INTERACTIVE_CHIP_CLASS,
        tokenStyleClass('bot_mention'),
      )}
    >
      {bot ? (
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
        <Bot aria-hidden className="size-3 shrink-0 text-primary" />
      )}
      <span className="truncate">{resolvedLabel}</span>
    </button>
  );
}

function FileMentionChip({
  segment,
  displayLabel,
}: {
  segment: Extract<UserMessageSegment, { type: 'file_mention' }>;
  displayLabel: string;
}) {
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const { projects } = useProjects();
  const parsed = parseFilePathWithLines(segment.path);

  return (
    <button
      type="button"
      data-transcript-token="true"
      data-token-kind="file_mention"
      data-token-raw={segment.raw}
      title={segment.path}
      aria-label={
        parsed.isDir
          ? t('ref.openDir', { path: segment.path })
          : t('ref.openFile', { path: segment.path })
      }
      onClick={() => {
        openWorkspaceFileRef(parsed, {
          filePaths: readCachedFilePaths(queryClient),
          projects,
        });
      }}
      className={cn(
        BASE_CHIP_CLASS,
        INTERACTIVE_CHIP_CLASS,
        tokenStyleClass('file_mention'),
      )}
    >
      <FileCode2
        aria-hidden
        className="size-3 shrink-0 text-muted-foreground"
      />
      <span className="truncate">{displayLabel}</span>
    </button>
  );
}

function ChatMentionChip({
  segment,
  displayLabel,
}: {
  segment: Extract<UserMessageSegment, { type: 'chat_mention' }>;
  displayLabel: string;
}) {
  const { sessions } = useSessions();
  const exists = sessions.some((item) => item.id === segment.session_id);

  if (exists) {
    return (
      <button
        type="button"
        data-transcript-token="true"
        data-token-kind="chat_mention"
        data-token-raw={segment.raw}
        title={segment.raw || `#${displayLabel}`}
        onClick={() => {
          openChatRef(segment.session_id, { sessions });
        }}
        className={cn(
          BASE_CHIP_CLASS,
          INTERACTIVE_CHIP_CLASS,
          tokenStyleClass('chat_mention'),
        )}
      >
        <MessageSquare
          aria-hidden
          className="size-3 shrink-0 text-muted-foreground"
        />
        <span className="truncate">{displayLabel}</span>
      </button>
    );
  }

  return (
    <span
      data-transcript-token="true"
      data-token-kind="chat_mention"
      data-token-raw={segment.raw}
      title={segment.raw || undefined}
      className={cn(BASE_CHIP_CLASS, tokenStyleClass('chat_mention'))}
    >
      <MessageSquare
        aria-hidden
        className="size-3 shrink-0 text-muted-foreground"
      />
      <span className="truncate">{displayLabel}</span>
    </span>
  );
}

/**
 * 用户消息气泡内的行内原子胶囊芯片：
 * 与 Composer / Assistant 回复视觉语言和点击交互严格统一：
 * - 展示文本不含 `@`、`/`、`$`、`#` 前导符号；
 * - 点击 `@file` 在右侧文件浏览器打开对应文件，点击 `@bot` 聚焦该 Bot 上下文；
 * - 全量使用语义 CSS Token 保证在 `bg-muted` 气泡的亮暗双主题下清晰高对比。
 */
export const UserMessageTokenChip = memo(function UserMessageTokenChip({
  segment,
}: {
  segment: TokenSegment;
}) {
  const displayLabel = formatUserTokenDisplayLabel(segment);

  if (segment.type === 'bot_mention') {
    return <BotMentionChip segment={segment} displayLabel={displayLabel} />;
  }
  if (segment.type === 'file_mention') {
    return <FileMentionChip segment={segment} displayLabel={displayLabel} />;
  }
  if (segment.type === 'chat_mention') {
    return <ChatMentionChip segment={segment} displayLabel={displayLabel} />;
  }
  if (segment.type === 'image_ref') {
    return (
      <span
        data-transcript-token="true"
        data-token-kind="image_ref"
        data-token-missing={segment.missing ? 'true' : undefined}
        data-token-raw={segment.raw}
        title={segment.raw || displayLabel}
        className={cn(
          BASE_CHIP_CLASS,
          tokenStyleClass('image_ref'),
          segment.missing &&
            'max-w-[260px] border-dashed text-muted-foreground',
        )}
      >
        <ImageIcon
          aria-hidden
          className="size-3 shrink-0 text-muted-foreground"
        />
        <span className="truncate">{displayLabel}</span>
      </span>
    );
  }

  return (
    <span
      data-transcript-token="true"
      data-token-kind={segment.type}
      data-token-raw={segment.raw}
      title={segment.raw || undefined}
      className={cn(BASE_CHIP_CLASS, tokenStyleClass(segment.type))}
    >
      {segment.type === 'slash_command' ? (
        <Terminal
          aria-hidden
          className="size-3 shrink-0 text-muted-foreground"
        />
      ) : (
        <BookMarked
          aria-hidden
          className="size-3 shrink-0 text-muted-foreground"
        />
      )}
      <span className="truncate">{displayLabel}</span>
    </span>
  );
});
