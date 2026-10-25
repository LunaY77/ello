import { ElloClient, websocketConnector } from '@ello/client';
import { useId, useState } from 'react';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { describeError } from '@/lib/errors';
import type { RemoteInput } from '@/lib/tauri';

const NAME = /^[a-z0-9-]{1,40}$/;

interface Props {
  /** 编辑已有远端时为它的当前值；新增为 null。 */
  initial: { name: string; url: string } | null;
  onSave(remote: RemoteInput): Promise<void>;
  onCancel(): void;
}

/** 试连一次：握手成功说明地址与 token 都对。只在填了 token 时试连（编辑时可以不改 token）。 */
async function probe(url: string, token: string): Promise<void> {
  const client = new ElloClient({
    connector: websocketConnector(url),
    token,
    reconnect: false,
  });
  try {
    await client.connect();
  } finally {
    await client.close();
  }
}

/** 远端连接表单：名称、地址（wss://）、token。保存前先试连，失败时表单保留并显示错误。 */
export function RemoteForm({ initial, onSave, onCancel }: Props) {
  const id = useId();
  const [name, setName] = useState(initial?.name ?? '');
  const [url, setUrl] = useState(initial?.url ?? 'wss://');
  const [token, setToken] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const editing = initial !== null;
  const loopback = /^ws:\/\/(127\.0\.0\.1|localhost|\[::1\])[:/]/.test(url);
  const valid =
    NAME.test(name) &&
    (url.startsWith('wss://') || loopback) &&
    url.length > 6 &&
    (editing || token.length > 0);
  return (
    <form
      className="flex flex-col gap-3 rounded-lg border border-border bg-card px-4 py-3"
      onSubmit={async (event) => {
        event.preventDefault();
        if (!valid || busy) return;
        setBusy(true);
        setError(null);
        try {
          if (token) await probe(url.trim(), token);
          await onSave({ name, url: url.trim(), token: token || null });
        } catch (failure) {
          setError(describeError(failure).text);
        } finally {
          setBusy(false);
        }
      }}
    >
      <div className="grid grid-cols-[calc(72rem/14)_1fr] items-center gap-x-3 gap-y-2">
        <Label htmlFor={`${id}-name`}>名称</Label>
        <Input
          id={`${id}-name`}
          value={name}
          disabled={editing}
          placeholder="claw"
          onChange={(event) => setName(event.target.value.toLowerCase())}
          aria-describedby={`${id}-name-hint`}
        />
        <span />
        <span id={`${id}-name-hint`} className="text-2xs text-muted-foreground">
          小写字母、数字与 -
        </span>
        <Label htmlFor={`${id}-url`}>地址</Label>
        <Input
          id={`${id}-url`}
          value={url}
          className="font-mono"
          placeholder="wss://claw.example.com/ws"
          onChange={(event) => setUrl(event.target.value)}
        />
        <Label htmlFor={`${id}-token`}>token</Label>
        <Input
          id={`${id}-token`}
          type="password"
          autoComplete="off"
          value={token}
          placeholder={editing ? '已保存，留空则不修改' : ''}
          onChange={(event) => setToken(event.target.value)}
        />
      </div>
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" size="sm" onClick={onCancel}>
          取消
        </Button>
        <Button type="submit" size="sm" disabled={!valid || busy}>
          {busy ? '正在连接…' : '保存'}
        </Button>
      </div>
    </form>
  );
}
