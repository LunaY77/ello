import { useQueryClient } from '@tanstack/react-query';
import { Bot } from 'lucide-react';
import { memo, useMemo, useState } from 'react';

import './transcript-tokens.css';

import { ImageLightbox } from './ImageLightbox';
import {
  extractSessionTouchedPaths,
  openBotRef,
  openInternalResource,
  openWorkspaceFileRef,
  readScopedWorktreeTreePaths,
  type WorkspaceRefContext,
} from './transcript-ref-actions';
import { fileBaseName } from './user-message-tokens';

import { BotAvatar } from '@/components/bot-avatar';
import { BotItemStatusIcon, type BotItemStatus } from '@/components/status';
import {
  queryKeys,
  useBootstrapWorktrees,
  useBots,
  useProjects,
  useSession,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { RecordsPage } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { useRunEndedTreeInvalidation } from '@/lib/workbench/run-ended-tree-sync';
import { getPrefsActions } from '@/store/prefs';
import {
  extractBotIdFromSpaceKey,
  getWorkbenchActions,
  useActiveSpaceKey,
  useLastBotSpaceKey,
  useSpacesByKey,
} from '@/store/workbench';

/**
 * 解析当前激活会话精确绑定的 Worktree 与工具读写上下文（绝不跨 Worktree 混读目录树缓存）。
 */
function useScopedWorkspaceRefContext(): {
  effectiveSessionId: string | null;
  effectiveWorktreeId: string | null;
  effectiveWorktreePath: string | null;
  buildContext: () => WorkspaceRefContext;
} {
  const queryClient = useQueryClient();
  const { projects } = useProjects();
  const { bots } = useBots({ include_paused: true });
  const bootstrapWorktrees = useBootstrapWorktrees();
  const activeSpaceKey = useActiveSpaceKey();
  const lastBotSpaceKey = useLastBotSpaceKey();
  const spacesByKey = useSpacesByKey();

  const effectiveBotId = useMemo(
    () =>
      extractBotIdFromSpaceKey(activeSpaceKey) ??
      extractBotIdFromSpaceKey(lastBotSpaceKey),
    [activeSpaceKey, lastBotSpaceKey],
  );

  const effectiveSessionId = useMemo(() => {
    const spaceKey = activeSpaceKey ?? lastBotSpaceKey;
    const layout = spaceKey ? spacesByKey[spaceKey] : undefined;
    const primaryActive =
      layout?.primary.tabs.find((t) => t.id === layout.primary.activeTabId) ??
      layout?.primary.tabs[0];
    const secondaryActive = layout?.secondary
      ? (layout.secondary.tabs.find(
          (t) => t.id === layout.secondary?.activeTabId,
        ) ?? layout.secondary.tabs[0])
      : undefined;
    const focused =
      layout?.focusedPane === 'secondary' && secondaryActive
        ? secondaryActive
        : primaryActive;

    if (focused?.kind === 'session' && focused.sessionId) {
      return focused.sessionId;
    }
    if (primaryActive?.kind === 'session' && primaryActive.sessionId) {
      return primaryActive.sessionId;
    }
    if (effectiveBotId) {
      const bot = bots.find((b) => b.id === effectiveBotId);
      if (bot?.home_session_id) return bot.home_session_id;
    }
    return null;
  }, [activeSpaceKey, bots, effectiveBotId, lastBotSpaceKey, spacesByKey]);

  const { data: activeSession } = useSession(effectiveSessionId);
  const activeSessionWorktreeId = activeSession?.worktree_id;
  const activeSessionProjectId = activeSession?.project_id;

  const effectiveWorktreeId = useMemo(() => {
    if (activeSessionWorktreeId) return activeSessionWorktreeId;
    const findPrimaryForProject = (projectId: string | null | undefined) => {
      if (!projectId) return null;
      const list = bootstrapWorktrees.filter((w) => w.project_id === projectId);
      return (list.find((w) => w.is_primary) ?? list[0])?.id ?? null;
    };
    const fromSessionProject = findPrimaryForProject(activeSessionProjectId);
    if (fromSessionProject) return fromSessionProject;
    const bot = effectiveBotId
      ? bots.find((b) => b.id === effectiveBotId)
      : undefined;
    return findPrimaryForProject(bot?.project_ids[0]);
  }, [
    activeSessionProjectId,
    activeSessionWorktreeId,
    bootstrapWorktrees,
    bots,
    effectiveBotId,
  ]);

  const scopedWorktrees = useMemo(() => {
    if (effectiveWorktreeId) {
      const matched = bootstrapWorktrees.find(
        (w) => w.id === effectiveWorktreeId,
      );
      if (matched) return [matched];
    }
    return bootstrapWorktrees;
  }, [bootstrapWorktrees, effectiveWorktreeId]);

  const effectiveWorktreePath = useMemo(() => {
    if (!effectiveWorktreeId) return null;
    return (
      bootstrapWorktrees.find((w) => w.id === effectiveWorktreeId)?.path ?? null
    );
  }, [bootstrapWorktrees, effectiveWorktreeId]);

  useRunEndedTreeInvalidation(effectiveSessionId, effectiveWorktreeId);

  const buildContext = (): WorkspaceRefContext => {
    const { filePaths, isStale } = readScopedWorktreeTreePaths(
      queryClient,
      effectiveWorktreeId,
    );
    const transcriptPage = effectiveSessionId
      ? queryClient.getQueryData<RecordsPage>(
          queryKeys.transcript(effectiveSessionId),
        )
      : undefined;
    const touched = extractSessionTouchedPaths(transcriptPage, scopedWorktrees);

    return {
      filePaths,
      treeStale: isStale,
      projects,
      worktrees: scopedWorktrees,
      activeWorktreeId: effectiveWorktreeId,
      activeSessionId: effectiveSessionId,
      activeWorktreePath: effectiveWorktreePath,
      recentTurnTouchedPaths: touched.recentTurnTouchedPaths,
      recentTurnReadPaths: touched.recentTurnReadPaths,
      sessionTouchedPaths: touched.sessionTouchedPaths,
    };
  };

  return {
    effectiveSessionId,
    effectiveWorktreeId,
    effectiveWorktreePath,
    buildContext,
  };
}

export interface AssistantFileRefChipProps {
  path: string;
  isDir: boolean;
  startLine?: number;
  endLine?: number;
  label?: string;
}

/**
 * Assistant 回复中的纯净行内文件/目录引用芯片（对齐 Orca 风格，去除多余前导文件图标）：
 * - 点击执行三级路径精确解析（本轮工具读写 > 当前 Worktree 根精确匹配 > 最浅层级后缀匹配）；
 * - `.html`/`.htm`（无行号）直开右分屏内置浏览器（`file://`），源码直开代码查看器并高亮行号。
 */
export const AssistantFileRefChip = memo(function AssistantFileRefChip({
  path,
  isDir,
  startLine,
  endLine,
  label,
}: AssistantFileRefChipProps) {
  const { t } = useI18n();
  const { buildContext } = useScopedWorkspaceRefContext();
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
            buildContext(),
            {
              openExternal: event.metaKey || event.ctrlKey,
              onOpenImageLightbox: (resolvedPath) => {
                setLightboxPath(resolvedPath);
              },
            },
          );
        }}
        className="ello-press-subtle mx-[1px] inline-flex max-w-[300px] cursor-pointer items-baseline rounded-[5px] border border-link/20 bg-link/10 px-1.5 py-[1px] align-baseline font-mono text-[12.5px] leading-[18px] font-normal text-link select-none hover:border-link/35 hover:bg-link/18 focus-visible:outline-2 focus-visible:outline-ring"
      >
        <span className="truncate">{displayName}</span>
        {lineBadge && (
          <span className="shrink-0 font-normal text-link tabular-nums">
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
              buildContext(),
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
    (item) => item.id === cleanName || item.name.toLowerCase() === cleanKey,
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
      className="ello-press-subtle ello-transcript-token--bot mx-0.5 inline-flex h-[21px] max-w-[220px] cursor-pointer items-center gap-1 rounded-[5px] border px-1.5 align-[-3px] font-sans text-xs leading-none font-medium text-foreground hover:bg-accent/80 focus-visible:outline-2 focus-visible:outline-ring"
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
      className="ello-enter-chip ello-press-subtle mx-0.5 inline-flex h-[20px] max-w-[240px] cursor-pointer items-center gap-1.5 rounded-[5px] border border-border bg-secondary/70 px-1.5 align-baseline text-[11px] font-medium text-foreground hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
    >
      <BotItemStatusIcon status={status} />
      <span className="shrink-0 font-mono text-muted-foreground tabular-nums">
        #{number}
      </span>
      <span className="min-w-0 truncate">{title}</span>
    </button>
  );
});
