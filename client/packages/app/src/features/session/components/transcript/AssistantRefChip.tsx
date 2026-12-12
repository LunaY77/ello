import { useQueryClient } from '@tanstack/react-query';
import {
  Bot,
  FileCode2,
  FileJson,
  FileTerminal,
  FileText,
  Folder,
} from 'lucide-react';
import { memo, useState } from 'react';

import './transcript-tokens.css';

import { ImageLightbox } from './ImageLightbox';
import {
  collectTreeFilePaths,
  openBotRef,
  openInternalResource,
  openWorkspaceFileRef,
} from './transcript-ref-actions';
import { fileBaseName } from './user-message-tokens';

import { BotAvatar } from '@/components/bot-avatar';
import { BotItemStatusIcon, type BotItemStatus } from '@/components/status';
import {
  useBootstrapWorktrees,
  useBots,
  useProjects,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { TreeResponse } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { getPrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';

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
 * Assistant 回复中的行内文件/目录引用芯片：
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
  const queryClient = useQueryClient();
  const { projects } = useProjects();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const [lightboxPath, setLightboxPath] = useState<string | null>(null);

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
    <>
      <button
        type="button"
        data-assistant-ref="file"
        data-ref-path={path}
        data-ref-dir={isDir ? 'true' : 'false'}
        data-ref-lines={lineBadge ? lineBadge.slice(1) : undefined}
        title={fullPathLabel}
        aria-label={ariaLabel}
        onClick={(event) => {
          openWorkspaceFileRef(
            { path, isDir, startLine, endLine },
            {
              filePaths: readCachedFilePaths(queryClient),
              projects,
              worktrees: bootstrapWorktrees,
            },
            {
              openExternal: event.metaKey || event.ctrlKey,
              onOpenImageLightbox: (resolvedPath) => {
                setLightboxPath(resolvedPath);
              },
            },
          );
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
      {lightboxPath && (
        <ImageLightbox
          open
          filePath={lightboxPath}
          onOpenChange={(open) => {
            if (!open) setLightboxPath(null);
          }}
          onOpenInRightSplit={(targetPath) => {
            openInternalResource(
              { path: targetPath, isDir: false },
              { filePaths: readCachedFilePaths(queryClient), projects },
            );
          }}
        />
      )}
    </>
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
  const { t } = useI18n();
  const { bots } = useBots({ include_paused: true });

  const cleanName = handle.replace(/^@+/, '');
  const cleanKey = cleanName.toLowerCase();
  const bot = bots.find(
    (item) =>
      item.id === cleanName || item.name.toLowerCase() === cleanKey,
  );
  const displayName = bot?.name ?? cleanName;
  const title = bot
    ? `${bot.name} · ${harnessText(bot.default_harness_id)}`
    : cleanName;

  return (
    <button
      type="button"
      data-assistant-ref="bot"
      data-ref-bot={displayName}
      title={title}
      aria-label={t('ref.openBot', { bot: displayName })}
      onClick={() => {
        openBotRef(
          bot?.id ?? cleanName,
          { bots },
          t('ref.botNotFound', { bot: displayName }),
        );
      }}
      className="ello-transcript-token--bot mx-0.5 inline-flex h-[21px] max-w-[220px] cursor-pointer items-center gap-1 rounded-[5px] border px-1.5 align-[-3px] font-sans text-xs leading-none font-medium text-foreground transition-colors duration-[150ms] hover:bg-accent/80 focus-visible:outline-2 focus-visible:outline-ring"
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
      <span className="truncate">{displayName}</span>
    </button>
  );
});

export type ItemChipStatus = BotItemStatus;

export interface AssistantItemRefChipProps {
  itemId: string;
  number: number;
  title: string;
  status: ItemChipStatus;
  onSelect?: (itemId: string) => void;
}

/**
 * C20 内联 `ItemChip`（挂载于 Markdown & 对话流）：
 * - 紧凑单色微件（`h-[20px] max-w-[240px]`），左侧复用 Batch 1 `BotItemStatusIcon`（10×10px）实时映射五态 + `#N` + `truncate` 标题；
 * - 点击联动右侧工作台：`setRightPanelOpen(true)` + `openPanelTab({ id: 'items', kind: 'items' })` + `setActiveTab('items')` + 选中该 `itemId`。
 */
export const AssistantItemRefChip = memo(function AssistantItemRefChip({
  itemId,
  number,
  title,
  status,
  onSelect,
}: AssistantItemRefChipProps) {
  return (
    <button
      type="button"
      data-assistant-ref="item"
      data-item-id={itemId}
      data-item-status={status}
      title={`#${number} ${title}`}
      aria-label={`打开工作项 #${number}：${title}`}
      onClick={() => {
        getPrefsActions().setRightPanelOpen(true);
        getWorkbenchActions().setActiveTab('items');
        getWorkbenchActions().selectItem(itemId);
        onSelect?.(itemId);
      }}
      className="mx-0.5 inline-flex h-[20px] max-w-[240px] cursor-pointer items-center gap-1.5 rounded-[5px] border border-border bg-secondary/70 px-1.5 align-baseline text-[11px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
    >
      <BotItemStatusIcon status={status} />
      <span className="shrink-0 font-mono text-muted-foreground tabular-nums">
        #{number}
      </span>
      <span className="min-w-0 truncate">{title}</span>
    </button>
  );
});
