import { useQueryClient } from '@tanstack/react-query';
import { useMemo } from 'react';
import { toast } from 'sonner';

import { resolveDefaultSessionWorkspace } from '../model/session-meta';

import { Composer } from './composer/Composer';
import { SessionFrame } from './SessionFrame';
import { PlainHeader } from './SessionHeader';
import { PendingMessage } from './transcript/PendingMessage';

import {
  ConnectionBanner,
  queryKeys,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useSessions,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate, useRoute } from '@/lib/navigation';
import type { DraftCodeComment } from '@/store/composer-drafts';
import { useOutgoingMap } from '@/store/connection';

export interface NewSessionViewProps {
  /** 显式锁定目标 Bot（Bot Spaces v2 主聊空态 / 新建子会话草稿标签使用）。 */
  lockedBotId?: string;
  /** 显式指定创建会话类型：`home`（主聊）或 `project`（子会话）。 */
  sessionKind?: 'home' | 'project';
  /** 新建 `project` 会话的优先默认绑定项目 ID（如从当前工作区上下文继承）。 */
  defaultProjectId?: string | null;
  /** 新建 `project` 会话的优先默认绑定工作树 ID（如从当前工作区上下文继承）。 */
  defaultWorktreeId?: string | null;
  /** 隔离每个草稿标签的 Composer 输入草稿键。 */
  draftKeyOverride?: string;
  titleOverride?: string;
  /** 首条消息发送并建会话成功后的原位晋升回调（返回后不再触发默认整页跳转）。 */
  onSessionCreated?: (session: Session) => void;
}

/**
 * 新会话：写第一句，通过 `POST /v1/sessions` + `POST /v1/sessions/{sid}/messages` 建会话并发出，成功后打开这个会话。
 * 当处于 `/bots/:botId` 单聊路由（且未显式要求子会话 `project`）且该 Bot 已有 `home_session_id` 时，直接复用既有主会话发送，杜绝撞 409 与 `bot_id` 串台。
 * 发送失败的第一句留在这里，可以用同一个 client_id 重发。
 */
export function NewSessionView(props: NewSessionViewProps) {
  const {
    lockedBotId,
    sessionKind,
    defaultProjectId = null,
    defaultWorktreeId = null,
    draftKeyOverride,
    titleOverride,
    onSessionCreated,
  } = props;
  const shell = useShell();
  const queryClient = useQueryClient();
  const route = useRoute();
  const { locale, pick } = useI18n();
  const routeBotId =
    lockedBotId ?? (route?.kind === 'bot' ? route.botId : null);
  const wantHomeSession =
    sessionKind === 'home' ||
    (sessionKind === undefined && route?.kind === 'bot');
  const { bots } = useBots({ include_paused: true });
  const bootstrapWorktrees = useBootstrapWorktrees();
  const botDetailQuery = useBotDetail(routeBotId);
  const homeSessionsQuery = useSessions(
    routeBotId && wantHomeSession
      ? {
          bot_id: routeBotId,
          session_kind: 'home',
          include_home: true,
          limit: 5,
        }
      : { limit: 1 },
  );

  const targetBot = useMemo(() => {
    if (routeBotId) {
      return (
        botDetailQuery.data ?? bots.find((b) => b.id === routeBotId) ?? null
      );
    }
    return bots[0] ?? null;
  }, [botDetailQuery.data, bots, routeBotId]);

  const targetBotId = routeBotId ?? targetBot?.id ?? '';

  const existingHomeSessionId = useMemo(() => {
    if (!routeBotId || !wantHomeSession) return null;
    if (botDetailQuery.data?.home_session_id) {
      return botDetailQuery.data.home_session_id;
    }
    const listBot = bots.find((b) => b.id === routeBotId);
    if (listBot?.home_session_id) return listBot.home_session_id;
    const matchedHome = homeSessionsQuery.sessions.find(
      (s) =>
        s.bot_id === routeBotId && s.session_kind === 'home' && !s.archived_at,
    );
    return matchedHome?.id ?? null;
  }, [
    botDetailQuery.data?.home_session_id,
    bots,
    homeSessionsQuery.sessions,
    routeBotId,
    wantHomeSession,
  ]);

  const outgoingMap = useOutgoingMap();
  const pending = useMemo(
    () =>
      Object.values(outgoingMap)
        .filter((item) => item.sessionId === null)
        .sort((a, b) => a.createdAt - b.createdAt),
    [outgoingMap],
  );
  const sending = pending.some((item) => item.status === 'sending');
  const title =
    titleOverride ??
    (wantHomeSession && routeBotId && targetBot
      ? targetBot.name
      : pick({ zh: '新会话', en: 'New conversation' }));

  const resolvedKind = sessionKind ?? (wantHomeSession ? 'home' : 'project');
  const defaultWorkspace = useMemo(
    () =>
      resolvedKind === 'project'
        ? resolveDefaultSessionWorkspace({
            bot: targetBot,
            worktrees: bootstrapWorktrees,
            preferredProjectId: defaultProjectId,
            preferredWorktreeId: defaultWorktreeId,
          })
        : { projectId: null, worktreeId: null },
    [
      bootstrapWorktrees,
      defaultProjectId,
      defaultWorktreeId,
      resolvedKind,
      targetBot,
    ],
  );

  const resolvedDraftKey =
    draftKeyOverride ?? (routeBotId ? `new:bot:${routeBotId}` : undefined);

  return (
    <SessionFrame
      header={<PlainHeader title={title} />}
      banner={<ConnectionBanner />}
    >
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex h-full max-w-[calc(720rem/14+48rem/14)] flex-col px-6 pt-6 pb-8">
          {pending.length === 0 ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-1 text-center">
              <p className="text-base">
                {pick({ zh: '有什么需要帮忙？', en: 'How can I help?' })}
              </p>
              <p className="text-xs text-muted-foreground">
                {pick({
                  zh: '发出第一句就开始一个新会话。它不会改变飞书上的当前会话。',
                  en: 'Send a first message to start a new conversation. This will not change your current Feishu thread.',
                })}
              </p>
            </div>
          ) : (
            <div className="flex flex-col gap-8">
              {pending.map((item) => (
                <PendingMessage key={item.clientId} item={item} />
              ))}
            </div>
          )}
        </div>
      </div>
      <Composer
        key={resolvedDraftKey ?? 'new'}
        sessionId={existingHomeSessionId}
        botId={targetBotId || null}
        defaultProjectId={defaultWorkspace.projectId}
        defaultWorktreeId={defaultWorkspace.worktreeId}
        draftKeyOverride={resolvedDraftKey}
        busy={sending || !shell || !targetBotId}
        onSubmit={(text, attachments, meta) => {
          if (!shell || !targetBotId) return;
          const draftComments: readonly DraftCodeComment[] =
            meta?.draftCodeComments ?? [];
          const persistDraftComments = async (
            targetSessionId: string,
          ): Promise<string[]> => {
            if (draftComments.length === 0) return [];
            const createdIds: string[] = [];
            for (const item of draftComments) {
              const created = await shell.api.createCodeComment({
                session_id: targetSessionId,
                worktree_id: item.worktree_id,
                project_id: item.project_id ?? null,
                file_path: item.file_path,
                side: item.side,
                start_line: item.start_line,
                end_line: item.end_line,
                body: item.body,
              });
              createdIds.push(created.id);
            }
            return createdIds;
          };

          if (existingHomeSessionId) {
            void (async () => {
              const createdCommentIds = await persistDraftComments(
                existingHomeSessionId,
              );
              const mergedCommentIds = [
                ...(meta?.codeCommentIds ?? []),
                ...createdCommentIds,
              ];
              await shell.send(existingHomeSessionId, text, attachments, {
                segments: meta?.apiSegments,
                ...(mergedCommentIds.length > 0
                  ? { codeCommentIds: mergedCommentIds }
                  : {}),
              });
              if (mergedCommentIds.length > 0) {
                void queryClient.invalidateQueries({
                  queryKey: queryKeys.codeCommentsRoot(),
                });
              }
              navigate(existingHomeSessionId, true);
            })().catch((err: unknown) => {
              toast.error(describeError(err, locale).text);
            });
            return;
          }
          const boundProjectId =
            resolvedKind === 'home'
              ? null
              : meta?.projectId !== undefined
                ? meta.projectId
                : defaultWorkspace.projectId;
          const boundWorktreeId =
            resolvedKind === 'home'
              ? null
              : meta?.worktreeId !== undefined
                ? meta.worktreeId
                : boundProjectId === defaultWorkspace.projectId
                  ? defaultWorkspace.worktreeId
                  : null;
          const createInput = {
            bot_id: targetBotId,
            project_id: boundProjectId,
            worktree_id: boundWorktreeId,
            session_kind: resolvedKind,
            title: '',
            model_override: meta?.modelOverride?.model ?? null,
            effort_override: meta?.modelOverride?.effort ?? null,
            fast_override: meta?.modelOverride?.fast ?? null,
            permission_mode_override: meta?.permissionMode ?? null,
          };

          // 若草稿态暂存了代码行批注：先创建真实会话，再以真实 session_id 落库批注并关联首条消息发送，彻底规避空 session_id 422。
          if (draftComments.length > 0) {
            void (async () => {
              const createdSession = await shell.api.createSession(
                createInput,
                undefined,
                `sess_${crypto.randomUUID()}`,
              );
              queryClient.setQueryData(
                queryKeys.session(createdSession.id),
                createdSession,
              );
              const createdCommentIds = await persistDraftComments(
                createdSession.id,
              );
              const mergedCommentIds = [
                ...(meta?.codeCommentIds ?? []),
                ...createdCommentIds,
              ];
              await shell.send(createdSession.id, text, attachments, {
                segments: meta?.apiSegments,
                ...(mergedCommentIds.length > 0
                  ? { codeCommentIds: mergedCommentIds }
                  : {}),
              });
              void Promise.all([
                queryClient.invalidateQueries({ queryKey: ['sessions'] }),
                queryClient.invalidateQueries({
                  queryKey: queryKeys.bootstrap(),
                }),
                queryClient.invalidateQueries({
                  queryKey: queryKeys.codeCommentsRoot(),
                }),
              ]);
              if (onSessionCreated) {
                onSessionCreated(createdSession);
              } else {
                navigate(createdSession.id, true);
              }
            })().catch((err: unknown) => {
              toast.error(describeError(err, locale).text);
            });
            return;
          }

          void shell
            .sendNew(createInput, text, attachments, {
              segments: meta?.apiSegments,
              codeCommentIds: meta?.codeCommentIds,
            })
            .then(({ session }) => {
              if (meta?.codeCommentIds?.length) {
                void queryClient.invalidateQueries({
                  queryKey: queryKeys.codeCommentsRoot(),
                });
              }
              if (!session) return;
              if (onSessionCreated) {
                onSessionCreated(session);
              } else {
                navigate(session.id, true);
              }
            });
        }}
      />
    </SessionFrame>
  );
}
