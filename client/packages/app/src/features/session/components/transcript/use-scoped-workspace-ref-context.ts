import { useQueryClient } from '@tanstack/react-query';
import { useMemo } from 'react';

import {
  extractSessionTouchedPaths,
  readScopedWorktreeTreePaths,
  type WorkspaceRefContext,
} from './transcript-ref-actions';

import {
  queryKeys,
  useBootstrapWorktrees,
  useBots,
  useProjects,
  useSession,
} from '@/features/connection';
import type { RecordsPage } from '@/lib/api';
import { useRunEndedTreeInvalidation } from '@/lib/workbench/run-ended-tree-sync';
import {
  extractBotIdFromSpaceKey,
  useActiveSpaceKey,
  useLastBotSpaceKey,
  useSpacesByKey,
} from '@/store/workbench';

/**
 * 解析当前激活会话精确绑定的 Worktree 与工具读写上下文（供 AssistantRefChip 与 UserMessageTokenChip 共用，
 * 绝不跨 Worktree 混读目录树缓存）。
 */
export function useScopedWorkspaceRefContext(): {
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
