import { useShallow } from 'zustand/react/shallow';

import { Composer } from './composer/Composer';
import { SessionFrame } from './SessionFrame';
import { PlainHeader } from './SessionHeader';
import { PendingMessage } from './transcript/PendingMessage';

import { ConnectionBanner, useShell } from '@/features/connection';
import { navigate } from '@/lib/navigation';
import { useShellStore } from '@/store/shell';

/**
 * 新会话：写第一句，用 `POST /v1/sessions/new-message` 一次建会话并发出，成功后打开这个会话。
 * 没发出去的第一句留在这里，可以用同一个 client_id 重发。
 */
export function NewSessionView() {
  const shell = useShell();
  const pending = useShellStore(
    useShallow((state) =>
      Object.values(state.outgoing)
        .filter((item) => item.sessionId === null)
        .sort((a, b) => a.createdAt - b.createdAt),
    ),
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
              <p className="text-base">有什么要 Ello 去做？</p>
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
        busy={sending || !shell}
        onSubmit={(text, attachments) => {
          if (!shell) return;
          void shell.sendNew(text, attachments).then(({ session }) => {
            if (session) navigate(session.id, true);
          });
        }}
      />
    </SessionFrame>
  );
}
