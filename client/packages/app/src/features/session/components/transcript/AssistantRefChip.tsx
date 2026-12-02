import {
  Bot,
  FileCode2,
  FileJson,
  FileTerminal,
  FileText,
  Folder,
} from 'lucide-react';
import { memo } from 'react';

import './transcript-tokens.css';

import { openBotRef, openWorkspaceFileRef } from './transcript-ref-actions';
import { fileBaseName } from './user-message-tokens';

import { BotAvatar } from '@/components/bot-avatar';
import { useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESSES } from '@/lib/api';

function FileTypeIcon({ name, isDir }: { name: string; isDir: boolean }) {
  if (isDir) {
    return <Folder aria-hidden className="size-3.5 shrink-0 text-link/85" />;
  }
  const lower = name.toLowerCase();
  if (
    lower.endsWith('.json') ||
    lower.endsWith('.jsonc') ||
    lower.endsWith('.json5')
  ) {
    return <FileJson aria-hidden className="size-3.5 shrink-0 text-warning" />;
  }
  if (
    lower === 'makefile' ||
    lower === 'dockerfile' ||
    lower === 'justfile' ||
    lower.endsWith('.sh') ||
    lower.endsWith('.bash') ||
    lower.endsWith('.zsh')
  ) {
    return (
      <FileTerminal aria-hidden className="size-3.5 shrink-0 text-running" />
    );
  }
  if (
    lower.endsWith('.md') ||
    lower.endsWith('.mdx') ||
    lower.endsWith('.txt') ||
    lower.endsWith('.rst') ||
    lower === 'license'
  ) {
    return (
      <FileText
        aria-hidden
        className="size-3.5 shrink-0 text-muted-foreground"
      />
    );
  }
  return <FileCode2 aria-hidden className="size-3.5 shrink-0 text-link/85" />;
}

export interface AssistantFileRefChipProps {
  path: string;
  isDir: boolean;
  startLine?: number;
  endLine?: number;
  label?: string;
}

/**
 * Assistant 回复中的行内文件/目录引用芯片（对标 T3 Code 极简无厚框风格）：
 * 带语义文件/目录图标、简洁文件名与可选行号徽标，点击立即展开右侧文件浏览器并高亮对应行。
 */
export const AssistantFileRefChip = memo(function AssistantFileRefChip({
  path,
  isDir,
  startLine,
  endLine,
  label,
}: AssistantFileRefChipProps) {
  const { t } = useI18n();
  const { data: workbench } = useWorkbench();

  const baseName = fileBaseName(path) || path;
  const displayName =
    label && !label.includes('/') && !label.startsWith('@') ? label : baseName;
  const lineBadge =
    typeof startLine === 'number' && startLine > 0
      ? typeof endLine === 'number' && endLine > startLine
        ? `:${startLine}-${endLine}`
        : `:${startLine}`
      : '';
  const fullPathLabel = `${path}${isDir ? '/' : ''}${lineBadge}`;
  const ariaLabel = isDir
    ? t('ref.openDir', { path: fullPathLabel })
    : t('ref.openFile', { path: fullPathLabel });

  return (
    <button
      type="button"
      data-assistant-ref="file"
      data-ref-path={path}
      data-ref-dir={isDir ? 'true' : 'false'}
      data-ref-lines={lineBadge ? lineBadge.slice(1) : undefined}
      title={fullPathLabel}
      aria-label={ariaLabel}
      onClick={() => {
        openWorkspaceFileRef({ path, isDir, startLine, endLine }, workbench);
      }}
      className="mx-0.5 inline-flex max-w-[300px] cursor-pointer items-center gap-1 rounded-[5px] px-1 py-px align-[-2px] font-mono text-[0.875em] leading-[1.35] font-medium text-link transition-colors duration-[150ms] hover:bg-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
    >
      <FileTypeIcon name={baseName} isDir={isDir} />
      <span className="truncate">{displayName}</span>
      {lineBadge && (
        <span className="shrink-0 font-normal text-muted-foreground tabular-nums">
          {lineBadge}
        </span>
      )}
    </button>
  );
});

export interface AssistantBotRefChipProps {
  handle: string;
}

/**
 * Assistant 回复中的 `@bot` 可点击行内芯片（与 UserMessage / Composer 视觉完全统一，无前导 `@`）：
 * 悬停展示 Bot 句柄与引擎信息，点击打开右侧 Bot 详情并跳转到该 Bot 上下文。
 */
export const AssistantBotRefChip = memo(function AssistantBotRefChip({
  handle,
}: AssistantBotRefChipProps) {
  const { t, pick } = useI18n();
  const { data: workbench } = useWorkbench();

  const cleanHandle = handle.replace(/^@+/, '');
  const bot = workbench?.bots.find((item) => item.id === cleanHandle);
  const title = bot
    ? `@${bot.id} · ${pick(HARNESSES[bot.engine].label)}`
    : `@${cleanHandle}`;

  return (
    <button
      type="button"
      data-assistant-ref="bot"
      data-ref-bot={cleanHandle}
      title={title}
      aria-label={t('ref.openBot', { bot: cleanHandle })}
      onClick={() => {
        openBotRef(
          cleanHandle,
          workbench,
          t('ref.botNotFound', { bot: cleanHandle }),
        );
      }}
      className="ello-transcript-token--bot mx-0.5 inline-flex h-[21px] max-w-[220px] cursor-pointer items-center gap-1 rounded-md border px-1.5 align-[-3px] font-mono text-xs leading-none font-medium text-foreground transition-colors duration-[150ms] hover:bg-accent/80 focus-visible:outline-2 focus-visible:outline-ring"
    >
      {bot ? (
        <BotAvatar
          icon={bot.icon}
          color={bot.color}
          avatar={bot.avatar}
          size="xs"
          className="size-3.5 shrink-0 [&>svg]:size-2.5"
        />
      ) : (
        <Bot aria-hidden className="size-3 shrink-0 text-primary" />
      )}
      <span className="truncate">{cleanHandle}</span>
    </button>
  );
});
