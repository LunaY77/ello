import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';

import { RemoteForm } from './RemoteForm';

import { confirm } from '@/components/confirm';
import { Button } from '@/components/ui/button';
import { useConnectionEntries, useConnectionEnv } from '@/features/connection';
import { connectFailureText, describeError } from '@/lib/errors';
import { isDesktop } from '@/lib/platform';
import {
  localInfo,
  remoteDelete,
  remoteSave,
  remotesList,
  type LocalInfo,
  type RemoteInput,
  type RemoteSummary,
} from '@/lib/tauri';
import { useConnectionView } from '@/store/connections';
import { cn } from '@/utils/cn';

/** 设置的“连接”分区：桌面版为本机与远端（可新增、编辑、删除），Web 版为当前 Server 与“退出”。 */
export function ConnectionsTab() {
  const desktop = isDesktop();
  const { logout, reloadRemotes } = useConnectionEnv();
  const entries = useConnectionEntries();
  const [info, setInfo] = useState<LocalInfo | null>(null);
  const [remotes, setRemotes] = useState<RemoteSummary[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [editing, setEditing] = useState<
    { name: string; url: string } | 'new' | null
  >(null);

  const refresh = useCallback(async () => {
    try {
      setRemotes(await remotesList());
      setError(null);
    } catch (failure) {
      setError(describeError(failure).text);
    }
  }, []);

  useEffect(() => {
    if (!desktop) return;
    localInfo().then(setInfo, () => undefined);
    void refresh();
  }, [desktop, refresh]);

  const save = async (remote: RemoteInput) => {
    await remoteSave(remote);
    setEditing(null);
    await refresh();
    await reloadRemotes?.();
  };

  const remove = async (name: string) => {
    const ok = await confirm({
      title: `删除远端“${name}”`,
      body: '删除后这个远端的地址与 token 从本机移除，已打开的会话连接随之关闭。',
      confirmLabel: '删除',
      destructive: true,
    });
    if (!ok) return;
    try {
      await remoteDelete(name);
      await refresh();
      await reloadRemotes?.();
    } catch (failure) {
      setError(describeError(failure).text);
    }
  };

  const local = entries.find((entry) => entry.kind === 'local');
  const origin = entries.find((entry) => entry.kind === 'origin');
  return (
    <div className="flex flex-col gap-3 text-sm">
      {local && (
        <ConnectionCard
          id={local.id}
          label={local.label}
          address={info ? `ELLO_HOME ${info.ello_home}` : ''}
          onRetry={() => local.client.retry().catch(() => undefined)}
        />
      )}
      {origin && (
        <ConnectionCard
          id={origin.id}
          label={`当前 Server · ${origin.label}`}
          address={location.origin}
          onRetry={() => origin.client.retry().catch(() => undefined)}
        />
      )}
      {desktop &&
        remotes.map((remote) =>
          editing !== 'new' && editing?.name === remote.name ? (
            <RemoteForm
              key={remote.name}
              initial={editing}
              onSave={save}
              onCancel={() => setEditing(null)}
            />
          ) : (
            <ConnectionCard
              key={remote.name}
              id={`remote:${remote.name}`}
              label={remote.name}
              address={remote.url}
              onRetry={() =>
                entries
                  .find((entry) => entry.id === `remote:${remote.name}`)
                  ?.client.retry()
                  .catch(() => undefined)
              }
              actions={
                <>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={`编辑 ${remote.name}`}
                    onClick={() =>
                      setEditing({ name: remote.name, url: remote.url })
                    }
                  >
                    <Pencil />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={`删除 ${remote.name}`}
                    onClick={() => void remove(remote.name)}
                  >
                    <Trash2 />
                  </Button>
                </>
              }
            />
          ),
        )}
      {desktop &&
        (editing === 'new' ? (
          <RemoteForm
            initial={null}
            onSave={save}
            onCancel={() => setEditing(null)}
          />
        ) : (
          <div>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setEditing('new')}
            >
              <Plus />
              新增远端
            </Button>
          </div>
        ))}
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
      {!desktop && logout && (
        <div>
          <Button variant="outline" size="sm" onClick={logout}>
            退出
          </Button>
        </div>
      )}
    </div>
  );
}

function ConnectionCard({
  id,
  label,
  address,
  onRetry,
  actions,
}: {
  id: string;
  label: string;
  address: string;
  onRetry(): void;
  actions?: React.ReactNode;
}) {
  const connection = useConnectionView(id, (state) => state?.connection);
  const status = connection?.status;
  const text =
    status === 'connected'
      ? '已连接'
      : status === 'reconnecting'
        ? '正在重连'
        : status === 'unavailable'
          ? connectFailureText(connection!.failure).text
          : status === 'connecting'
            ? '正在连接'
            : '未连接';
  return (
    <div className="group/card flex items-center gap-3 rounded-lg border border-border bg-card px-4 py-3">
      <span
        aria-hidden
        className={cn(
          'size-2 shrink-0 rounded-full',
          status === 'connected'
            ? 'bg-success'
            : status === 'unavailable'
              ? 'bg-destructive'
              : 'bg-warning',
        )}
      />
      <div className="min-w-0 flex-1">
        <div className="font-medium">{label}</div>
        {address && (
          <div className="truncate font-mono text-2xs text-muted-foreground">
            {address}
          </div>
        )}
      </div>
      <span className="shrink-0 text-xs text-muted-foreground">{text}</span>
      {status !== 'connected' &&
        status !== 'connecting' &&
        status !== undefined && (
          <Button size="sm" variant="outline" onClick={onRetry}>
            {text === '本机服务未运行' ? '启动' : '重试'}
          </Button>
        )}
      {actions && (
        <div className="flex shrink-0 gap-0.5 opacity-0 transition-opacity group-focus-within/card:opacity-100 group-hover/card:opacity-100">
          {actions}
        </div>
      )}
    </div>
  );
}
