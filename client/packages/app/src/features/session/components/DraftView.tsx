import { useState, type ReactNode } from 'react';

import { Composer } from './composer/Composer';
import { PathPrompt } from './composer/PathPrompt';
import { SessionFrame } from './SessionFrame';
import { DraftHeader } from './SessionHeader';

import { Kbd } from '@/components/ui/kbd';
import { hostFor } from '@/features/commands';
import { useIsLocalDaemon, type ConnectionEntry } from '@/features/connection';
import { shortcutText } from '@/lib/keymap';
import { isDesktop } from '@/lib/platform';
import { pickFolder } from '@/lib/tauri';
import { useConnectionView } from '@/store/connections';
import { usePrefsStore } from '@/store/prefs';
import { getUiState, useUiStore } from '@/store/ui';
import { baseName } from '@/utils/path';

/** 新会话草稿：此时不向 Server 创建会话，首次发送时创建；列表里不出现空会话。 */
export function DraftView({
  entry,
  banner,
}: {
  entry: ConnectionEntry;
  banner?: ReactNode;
}) {
  const desktop = isDesktop();
  const host = hostFor(entry);
  const local = useIsLocalDaemon(entry);
  const [typing, setTyping] = useState(false);
  const chosen = useUiStore((state) => state.draftCwd[entry.id]);
  const lastCwd = usePrefsStore((state) => state.lastCwd);
  const serverCwd = useConnectionView(
    entry.id,
    (state) => state?.server?.default_cwd ?? null,
  );
  const items = useConnectionView(
    entry.id,
    (state) => state?.sessionList.items,
  );
  const cwd = local ? (chosen ?? lastCwd ?? serverCwd) : null;
  const recent = [
    ...new Set([
      ...(cwd ? [cwd] : []),
      ...(items ?? []).map((item) => item.cwd),
    ]),
  ].slice(0, 5);
  const location = cwd ? baseName(cwd) : entry.label;
  return (
    <SessionFrame
      header={<DraftHeader title="新会话" location={location} cwd={cwd} />}
      banner={banner}
    >
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center">
        <p className="text-xl text-muted-foreground">新会话 · {location}</p>
        <div className="flex flex-col gap-1.5 text-xs text-muted-foreground">
          <span className="flex items-center justify-center gap-1.5">
            <Kbd>/</Kbd> 查看命令
          </span>
          <span className="flex items-center justify-center gap-1.5">
            <Kbd>{shortcutText('app.palette')}</Kbd> 打开其他会话
          </span>
        </div>
      </div>
      <Composer
        connectionId={entry.id}
        host={host}
        session={null}
        draftCwd={cwd}
        localDraft={local}
        canPickFolder={desktop}
        recentCwds={recent}
        onDraftCwd={(path) => getUiState().setDraftCwd(entry.id, path)}
        onPickFolder={() => {
          if (!desktop) {
            setTyping(true);
            return;
          }
          void pickFolder().then(
            (path) => path && getUiState().setDraftCwd(entry.id, path),
          );
        }}
      />
      {typing && (
        <PathPrompt
          initial={cwd ?? ''}
          onDone={(path) => {
            setTyping(false);
            if (path) getUiState().setDraftCwd(entry.id, path);
          }}
        />
      )}
    </SessionFrame>
  );
}
