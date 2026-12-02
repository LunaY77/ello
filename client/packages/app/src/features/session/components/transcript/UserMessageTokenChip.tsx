import {
  BookMarked,
  Bot,
  FileCode2,
  MessageSquare,
  Terminal,
} from 'lucide-react';
import { memo } from 'react';

import './transcript-tokens.css';

import {
  formatUserTokenDisplayLabel,
  type UserMessageSegment,
  type UserMessageTokenKind,
} from './user-message-tokens';

import { BotAvatar } from '@/components/bot-avatar';
import { useWorkbench } from '@/features/connection';
import { cn } from '@/utils/cn';

type TokenSegment = Exclude<UserMessageSegment, { type: 'text' }>;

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
  }
}

function BotMentionIcon({ botId }: { botId: string }) {
  const { data: workbench } = useWorkbench();
  const bot = workbench?.bots.find((item) => item.id === botId);
  if (bot) {
    return (
      <BotAvatar
        icon={bot.icon}
        color={bot.color}
        avatar={bot.avatar}
        size="xs"
        className="size-3.5 shrink-0 [&>svg]:size-2.5"
      />
    );
  }
  return <Bot aria-hidden className="size-3 shrink-0 text-primary" />;
}

/**
 * 用户消息气泡内的行内原子胶囊芯片：
 * 与 Composer 原子块视觉语言严格统一，展示文本不含 `@`、`/`、`$`、`#` 前导符号，
 * 全量使用语义 CSS Token 保证在 `bg-muted` 气泡的亮暗双主题下清晰高对比。
 */
export const UserMessageTokenChip = memo(function UserMessageTokenChip({
  segment,
}: {
  segment: TokenSegment;
}) {
  const displayLabel = formatUserTokenDisplayLabel(segment);
  const title =
    segment.type === 'file_mention' ? segment.path : segment.raw || undefined;

  return (
    <span
      data-transcript-token="true"
      data-token-kind={segment.type}
      data-token-raw={segment.raw}
      title={title}
      className={cn(
        'mx-0.5 inline-flex h-[21px] max-w-[220px] items-center gap-1 rounded-md border px-1.5 align-[-3px] font-mono text-xs leading-none font-medium text-foreground',
        tokenStyleClass(segment.type),
      )}
    >
      {segment.type === 'bot_mention' ? (
        <BotMentionIcon botId={segment.bot_id} />
      ) : segment.type === 'file_mention' ? (
        <FileCode2
          aria-hidden
          className="size-3 shrink-0 text-muted-foreground"
        />
      ) : segment.type === 'chat_mention' ? (
        <MessageSquare
          aria-hidden
          className="size-3 shrink-0 text-muted-foreground"
        />
      ) : segment.type === 'slash_command' ? (
        <Terminal aria-hidden className="size-3 shrink-0 text-running" />
      ) : (
        <BookMarked aria-hidden className="size-3 shrink-0 text-success" />
      )}
      <span className="truncate">{displayLabel}</span>
    </span>
  );
});
