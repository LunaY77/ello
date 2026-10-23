import type { ConnectionEntry } from '../api/registry';
import { useConnectionEntries } from '../hooks/use-connections';
import { connectionLine } from '../model/connection-line';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { navigate } from '@/lib/navigation';
import { useConnectionView } from '@/store/connections';
import { getPrefsState } from '@/store/prefs';
import { cn } from '@/utils/cn';

/**
 * 侧栏底部的连接状态行。只有一个连接且已连接时是一行安静的文字；多个连接时点击切换；
 * 异常时变为 warning/destructive 文字并提供“重试”或“启动”。
 */
export function ConnectionStatus({ entry }: { entry: ConnectionEntry }) {
  const entries = useConnectionEntries();
  const connection = useConnectionView(entry.id, (value) => value?.connection);
  const line = connectionLine(entry.label, connection);
  const status = connection?.status;
  const content = (
    <>
      <span
        aria-hidden
        className={cn(
          'size-1.5 shrink-0 rounded-full',
          line.tone === 'ok' && 'bg-success',
          line.tone === 'warn' && 'bg-warning',
          line.tone === 'error' && 'bg-destructive',
          line.tone === 'idle' && 'animate-breathe bg-muted-foreground',
        )}
      />
      <span
        className={cn(
          'truncate',
          line.tone === 'warn' && 'text-warning',
          line.tone === 'error' && 'text-destructive',
        )}
      >
        {line.text}
      </span>
    </>
  );
  return (
    <div className="flex min-w-0 flex-1 items-center gap-1">
      {entries.length > 1 ? (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              className="flex h-7 min-w-0 flex-1 items-center gap-2 rounded-md px-2 text-2xs hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-ring"
            >
              {content}
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent side="top" align="start" className="w-56">
            <DropdownMenuRadioGroup
              value={entry.id}
              onValueChange={(id) =>
                navigate(id, getPrefsState().lastSession[id] ?? null)
              }
            >
              {entries.map((item) => (
                <DropdownMenuRadioItem key={item.id} value={item.id}>
                  {item.label}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : (
        <div
          className="flex h-7 min-w-0 flex-1 items-center gap-2 px-2 text-2xs"
          role="status"
        >
          {content}
        </div>
      )}
      {(status === 'unavailable' ||
        status === 'reconnecting' ||
        status === 'closed') && (
        <Button
          variant="ghost"
          size="xs"
          onClick={() => entry.client.retry().catch(() => undefined)}
        >
          {line.startable ? '启动' : '重试'}
        </Button>
      )}
    </div>
  );
}
