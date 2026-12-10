import { useMemo } from 'react';

import { Composer } from './composer/Composer';
import { SessionFrame } from './SessionFrame';
import { PlainHeader } from './SessionHeader';
import { PendingMessage } from './transcript/PendingMessage';

import {
  ConnectionBanner,
  useBotDetail,
  useBots,
  useSessions,
  useShell,
} from '@/features/connection';
import { navigate, useRoute } from '@/lib/navigation';
import { useOutgoingMap } from '@/store/connection';

/**
 * 新会话：写第一句，通过 `POST /v1/sessions` + `POST /v1/sessions/{sid}/messages` 建会话并发出，成功后打开这个会话。
 * 当处于 `/bots/:botId` 单聊路由且该 Bot 已有 `home_session_id` 时，直接复用既有主会话发送，杜绝撞 409 与 `bot_id` 串台。
 * 发送失败的第一句留在这里，可以用同一个 client_id 重发。
 */
export function NewSessionView() {
  const shell = useShell();
  const route = useRoute();
  const routeBotId = route?.kind === 'bot' ? route.botId : null;
  const { bots } = useBots({ include_paused: true });
  const botDetailQuery = useBotDetail(routeBotId);
  const homeSessionsQuery = useSessions(
    routeBotId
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
    if (!routeBotId) return null;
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
    routeBotId && targetBot
      ? targetBot.display_name.trim() || targetBot.handle
      : '新会话';

  return (
    <SessionFrame
      header={<PlainHeader title={title} />}
      banner={<ConnectionBanner />}
    >
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex h-full max-w-[calc(720rem/14+48rem/14)] flex-col px-6 pt-6 pb-8">
          {pending.length === 0 ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-1 text-center">
              <p className="text-base">有什么需要帮忙？</p>
              <p className="text-xs text-muted-foreground">
                发出第一句就开始一个新会话。它不会改变飞书上的当前会话。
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
        key={routeBotId ? `bot:${routeBotId}` : 'new'}
        sessionId={existingHomeSessionId}
        draftKeyOverride={routeBotId ? `new:bot:${routeBotId}` : undefined}
        busy={sending || !shell || !targetBotId}
        onSubmit={(text, attachments, meta) => {
          if (!shell || !targetBotId) return;
          if (existingHomeSessionId) {
            void shell
              .send(existingHomeSessionId, text, attachments, {
                segments: meta?.apiSegments,
              })
              .then(() => {
                navigate(existingHomeSessionId, true);
              });
            return;
          }
          const isBotHomeRoute = routeBotId !== null;
          void shell
            .sendNew(
              {
                bot_id: targetBotId,
                project_id: isBotHomeRoute ? null : (meta?.projectId ?? null),
                worktree_id: isBotHomeRoute ? null : (meta?.worktreeId ?? null),
                session_kind: isBotHomeRoute ? 'home' : 'project',
                title: '',
                model_override: meta?.modelOverride?.model ?? null,
                effort_override: meta?.modelOverride?.effort ?? null,
                fast_override: meta?.modelOverride?.fast ?? null,
                permission_mode_override: meta?.permissionMode ?? null,
              },
              text,
              attachments,
              {
                segments: meta?.apiSegments,
              },
            )
            .then(({ session }) => {
              if (session) navigate(session.id, true);
            });
        }}
      />
    </SessionFrame>
  );
}
