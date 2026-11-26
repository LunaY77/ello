import { BellRing, MessageCircle } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import { toast } from 'sonner';

import { InlineEdit } from '@/components/inline-edit';
import { PageHeader } from '@/components/layouts';
import { Breathing, StatusDot } from '@/components/status';
import { useShell } from '@/features/connection';
import { useSystemTimerIds } from '@/hooks/use-system-timer-ids';
import type { Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { timerDisplayName } from '@/utils/timer-name';

/** 会话标题（点击原地改名）、它从哪来（日程、飞书当前会话）与运行状态。 */
export function SessionHeader({ session }: { session: Session }) {
  const shell = useShell();
  const [renaming, setRenaming] = useState(false);
  const title = session.title?.trim() || '新会话';
  const running = session.running_run_id !== null;
  const systemTimers = useSystemTimerIds();
  const scheduled = session.timer_id !== null;
  // 会话对象不带日程是不是系统建的，要读定时器列表才知道。
  useEffect(
    () => (scheduled ? shell?.watchPanel('timers') : undefined),
    [shell, scheduled],
  );
  const timerName = timerDisplayName(
    session.timer_name,
    session.timer_id !== null && systemTimers.has(session.timer_id),
  );
  return (
    <PageHeader>
      {renaming ? (
        <InlineEdit
          label="会话标题"
          initial={title}
          className="h-7 w-72"
          onDone={(value) => {
            setRenaming(false);
            if (!value || value === title || !shell) return;
            void shell.rename(session.id, value).catch((error: unknown) => {
              toast.error(`改名失败：${describeError(error).text}`);
            });
          }}
        />
      ) : (
        <h1 className="min-w-0 truncate font-medium" title={title}>
          <button
            type="button"
            aria-label={`会话标题：${title}，点击改名`}
            onClick={() => {
              setRenaming(true);
            }}
            className="max-w-full truncate rounded-sm text-left hover:underline hover:underline-offset-4 focus-visible:outline-2 focus-visible:outline-ring"
          >
            {title}
          </button>
        </h1>
      )}
      {timerName && (
        <Tag icon={<BellRing />} title="由日程产生">
          {timerName}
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
    </PageHeader>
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
    <PageHeader>
      <h1 className="font-medium">{title}</h1>
    </PageHeader>
  );
}
