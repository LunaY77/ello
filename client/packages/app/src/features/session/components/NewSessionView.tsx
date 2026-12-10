import { useMemo } from 'react';

import { Composer } from './composer/Composer';
import { SessionFrame } from './SessionFrame';
import { PlainHeader } from './SessionHeader';
import { PendingMessage } from './transcript/PendingMessage';

import { ConnectionBanner, useBots, useShell } from '@/features/connection';
import { navigate } from '@/lib/navigation';
import { useOutgoingMap } from '@/store/connection';

/**
 * 新会话：写第一句，通过 `POST /v1/sessions` + `POST /v1/sessions/{sid}/messages` 建会话并发出，成功后打开这个会话。
 * 发送失败的第一句留在这里，可以用同一个 client_id 重发。
 */
export function NewSessionView() {
  const shell = useShell();
  const { bots } = useBots();
  const defaultBotId = bots[0]?.id ?? '';
  const outgoingMap = useOutgoingMap();
  const pending = useMemo(
    () =>
      Object.values(outgoingMap)
        .filter((item) => item.sessionId === null)
        .sort((a, b) => a.createdAt - b.createdAt),
    [outgoingMap],
  );
  const sending = pending.some((item) => item.status === 'sending');
  return (
    <SessionFrame
      header={<PlainHeader title="新会话" />}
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
        sessionId={null}
        busy={sending || !shell || !defaultBotId}
        onSubmit={(text, attachments, meta) => {
          if (!shell || !defaultBotId) return;
          void shell
            .sendNew(
              {
                bot_id: defaultBotId,
                project_id: meta?.projectId ?? null,
                worktree_id: meta?.worktreeId ?? null,
                session_kind: 'project',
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
