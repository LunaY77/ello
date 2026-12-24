import { useSearchParams } from 'react-router';

import { NewSessionView } from '@/features/session';

/** 显式新建会话页（`/new`，支持 `?botId=` 强制绑定归属 Bot）。 */
export default function NewChatRoute() {
  const [searchParams] = useSearchParams();
  const botId = searchParams.get('botId')?.trim() || undefined;
  return (
    <NewSessionView
      key={botId ?? 'default'}
      lockedBotId={botId}
      sessionKind={botId ? 'project' : undefined}
    />
  );
}
