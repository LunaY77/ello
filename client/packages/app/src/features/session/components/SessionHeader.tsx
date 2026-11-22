import { BellRing, Menu, MessageCircle, PanelLeftOpen } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { toast } from 'sonner';

import { InlineEdit } from '@/components/inline-edit';
import { useShellChrome } from '@/components/layouts';
import { Breathing, StatusDot } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useShell } from '@/features/connection';
import type { Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { ariaShortcut, shortcutText } from '@/lib/keymap';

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

function HeaderFrame({ children }: { children: ReactNode }) {
  return (
    <header
      className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-3"
      data-tauri-drag-region
    >
      <LeadingButtons />
      <div
        className="flex min-w-0 flex-1 items-center gap-2 text-sm"
        data-tauri-drag-region
      >
        {children}
      </div>
    </header>
  );
}

/** 会话标题（点击原地改名）、它从哪来（日程、飞书当前会话）与运行状态。 */
export function SessionHeader({ session }: { session: Session }) {
  const shell = useShell();
  const [renaming, setRenaming] = useState(false);
  const title = session.title?.trim() || '新会话';
  const running = session.running_run_id !== null;
  return (
    <HeaderFrame>
      {renaming ? (
        <InlineEdit
          label="会话标题"
          initial={title}
          className="h-7 w-72"
          onDone={async (value) => {
            setRenaming(false);
            if (!value || value === title || !shell) return;
            try {
              await shell.rename(session.id, value);
            } catch (error) {
              toast.error(`改名失败：${describeError(error).text}`);
            }
          }}
        />
      ) : (
        <h1 className="min-w-0 truncate font-medium" title={title}>
          <button
            type="button"
            aria-label={`会话标题：${title}，点击改名`}
            onClick={() => setRenaming(true)}
            className="max-w-full truncate rounded-sm text-left hover:underline hover:underline-offset-4 focus-visible:outline-2 focus-visible:outline-ring"
          >
            {title}
          </button>
        </h1>
      )}
      {session.timer_name && (
        <Tag icon={<BellRing />} title="由日程产生">
          {session.timer_name}
        </Tag>
      )}
      {session.is_feishu_current && (
        <Tag icon={<MessageCircle />} title="飞书上发来的消息会进这个会话">
          飞书当前会话
        </Tag>
      )}
      <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground">
        {running ? (
          <>
            <Breathing label="运行中" />
            运行中
          </>
        ) : session.last_run_status === 'failed' ? (
          <>
            <StatusDot status="failed" />
            上次运行失败
          </>
        ) : session.last_run_status === 'interrupted' ? (
          <>
            <StatusDot status="interrupted" />
            上次运行被打断
          </>
        ) : null}
      </span>
    </HeaderFrame>
  );
}

function Tag({
  icon,
  title,
  children,
}: {
  icon: ReactNode;
  title: string;
  children: ReactNode;
}) {
  return (
    <span
      title={title}
      className="flex min-w-0 shrink items-center gap-1 rounded-sm border border-border px-1.5 text-2xs text-muted-foreground [&_svg]:size-3 [&_svg]:shrink-0"
    >
      {icon}
      <span className="truncate">{children}</span>
    </span>
  );
}

/** 新会话与加载中的 header：只有标题。 */
export function PlainHeader({ title }: { title: string }) {
  return (
    <HeaderFrame>
      <h1 className="font-medium">{title}</h1>
    </HeaderFrame>
  );
}
