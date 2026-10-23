import type { CommandSpec, SessionState } from '@ello/client';
import { Menu, MoreHorizontal, PanelLeftOpen } from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';

import { InlineEdit } from '@/components/inline-edit';
import { useShellChrome } from '@/components/layouts';
import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  refreshSessions,
  registry,
  renameSession,
  text,
  type AppCommandHost,
} from '@/features/commands';
import { useNow } from '@/hooks/use-now';
import { describeError } from '@/lib/errors';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { clock } from '@/utils/format';

/** 侧栏收起时“展开侧栏”，窄屏时“打开会话列表”；来自外壳布局。 */
function LeadingButtons() {
  const chrome = useShellChrome();
  return (
    <>
      {chrome.onOpenDrawer && (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="打开会话列表"
          onClick={chrome.onOpenDrawer}
        >
          <Menu />
        </Button>
      )}
      {chrome.onExpandSidebar && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="展开侧栏"
              aria-keyshortcuts={ariaShortcut('app.sidebar')}
              onClick={chrome.onExpandSidebar}
            >
              <PanelLeftOpen />
            </Button>
          </TooltipTrigger>
          <TooltipContent>
            展开侧栏 {shortcutText('app.sidebar')}
          </TooltipContent>
        </Tooltip>
      )}
    </>
  );
}

/** 会话标题（点击原地重命名）、执行目录、运行计时与会话操作菜单。 */
export function SessionHeader({
  session,
  host,
  location,
}: {
  session: SessionState;
  host: AppCommandHost;
  location: string;
}) {
  const [renaming, setRenaming] = useState(false);
  const running = session.status.state !== 'idle';
  const now = useNow(running);
  const startedAt = session.run?.startedAt
    ? Date.parse(session.run.startedAt)
    : null;
  const title = session.params.title?.trim() || '新会话';
  const run = (id: string, arg?: string) => {
    const spec = registry.get(id) as CommandSpec<AppCommandHost> | undefined;
    if (!spec) return;
    const enabled = spec.enabled?.(host) ?? true;
    if (enabled !== true) {
      toast(text(enabled));
      return;
    }
    spec.run(host, arg).then(
      () =>
        ['session.fork', 'session.delete'].includes(id) &&
        refreshSessions(host.client),
      (error: unknown) =>
        toast.error(describeError(error).text, { duration: 6000 }),
    );
  };
  return (
    <header
      className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-3"
      data-tauri-drag-region
    >
      <LeadingButtons />
      <div
        className="flex min-w-0 flex-1 items-center gap-1.5 text-sm"
        data-tauri-drag-region
      >
        {renaming ? (
          <InlineEdit
            label="会话标题"
            initial={title}
            className="h-7 w-72"
            onDone={async (value) => {
              setRenaming(false);
              if (value && value !== title) {
                try {
                  await renameSession(host.client, session.sessionId, value);
                } catch (error) {
                  toast.error(`重命名失败：${describeError(error).text}`);
                }
              }
            }}
          />
        ) : (
          <h1 className="min-w-0 truncate font-medium" title={title}>
            <button
              type="button"
              onClick={() => setRenaming(true)}
              className="max-w-full truncate rounded-sm text-left hover:underline hover:underline-offset-4 focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span className="animate-in duration-160 fade-in-0" key={title}>
                {title}
              </span>
            </button>
          </h1>
        )}
        <span aria-hidden className="text-muted-foreground">
          ·
        </span>
        <span
          className="min-w-0 truncate text-muted-foreground"
          title={session.cwd}
        >
          {location}
        </span>
        {running && (
          <span className="ml-1 flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground">
            <Breathing label="运行中" />
            {startedAt !== null && (
              <span className="tabular-nums">{clock(now - startedAt)}</span>
            )}
          </span>
        )}
      </div>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon-sm" aria-label="会话操作">
            <MoreHorizontal />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-44">
          <DropdownMenuItem onSelect={() => setRenaming(true)}>
            重命名
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => run('session.fork')}>
            分叉
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => run('session.export', 'markdown')}>
            导出为 Markdown
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => run('session.export', 'jsonl')}>
            导出为 JSONL
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => run('session.compact')}>
            压缩上下文
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            variant="destructive"
            onSelect={() => run('session.delete')}
          >
            删除
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </header>
  );
}

/** 草稿与加载中的 header：标题与位置，没有会话菜单。 */
export function DraftHeader({
  title,
  location,
  cwd = null,
}: {
  title: string;
  location: string;
  cwd?: string | null;
}) {
  return (
    <header
      className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-3"
      data-tauri-drag-region
    >
      <LeadingButtons />
      <div
        className="flex min-w-0 flex-1 items-center gap-1.5 text-sm"
        data-tauri-drag-region
      >
        <h1 className="font-medium">{title}</h1>
        {location && (
          <>
            <span aria-hidden className="text-muted-foreground">
              ·
            </span>
            <span
              className="truncate text-muted-foreground"
              title={cwd ?? undefined}
            >
              {location}
            </span>
          </>
        )}
      </div>
    </header>
  );
}
