import { BellRing, MessageCircle, PanelRight } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { toast } from 'sonner';

import { resolveSessionContext } from '../model/session-meta';

import { BotAvatar } from '@/components/bot-avatar';
import { InlineEdit } from '@/components/inline-edit';
import { PageHeader } from '@/components/layouts';
import { Breathing, StatusDot } from '@/components/status';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  useShell,
  useSystemTimerIds,
  useWorkbench,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigateBot } from '@/lib/navigation';
import { usePrefsStore } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
import { timerDisplayName } from '@/utils/timer-name';

/** 会话顶栏：面包屑、负责 Bot 胶囊、运行状态，以及右侧栏收起时的唯一展开入口。 */
export function SessionHeader({ session }: { session: Session }) {
  const shell = useShell();
  const { t, pick } = useI18n();
  const { data: workbench } = useWorkbench();
  const rightPanelOpen = usePrefsStore((state) => state.rightPanel.open);
  const setRightPanelOpen = usePrefsStore((state) => state.setRightPanelOpen);
  const setActiveTab = useUiStore((state) => state.setActiveTab);

  const [renaming, setRenaming] = useState(false);
  const title = session.title?.trim() || '新会话';
  const running = session.running_run_id !== null;
  const systemTimers = useSystemTimerIds();
  const timerName = timerDisplayName(
    session.timer_name,
    session.is_system_timer ||
      (session.timer_id !== null && systemTimers.has(session.timer_id)),
  );
  const ctx = useMemo(
    () => resolveSessionContext(workbench, session.id),
    [workbench, session.id],
  );

  const handleOpenBot = (botId: string) => {
    setActiveTab('info');
    setRightPanelOpen(true);
    navigateBot(botId);
  };

  return (
    <PageHeader>
      {ctx.isHome && ctx.bot ? (
        <div className="flex min-w-0 items-center gap-2">
          <BotAvatar
            icon={ctx.bot.icon}
            color={ctx.bot.color}
            avatar={ctx.bot.avatar}
            size="sm"
          />
          <h1 className="shrink-0 font-medium text-foreground">
            @{ctx.bot.id}
          </h1>
          <span className="min-w-0 truncate text-xs text-muted-foreground">
            {pick(ctx.bot.role)}
          </span>
        </div>
      ) : (
        <nav
          aria-label="breadcrumb"
          className="flex min-w-0 items-center gap-1.5"
        >
          {ctx.project && (
            <>
              <span className="shrink-0 text-muted-foreground">
                {ctx.project.name}
              </span>
              <span aria-hidden className="shrink-0 text-muted-foreground/60">
                /
              </span>
            </>
          )}
          {renaming ? (
            <InlineEdit
              label="会话标题"
              initial={title}
              className="h-7 w-72"
              onDone={(value) => {
                setRenaming(false);
                if (!value || value === title || !shell) return;
                void shell
                  .renameSession(session.id, value)
                  .catch((error: unknown) => {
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
          {ctx.bot && (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={`${t('session.owner')} @${ctx.bot.id}`}
                  onClick={() => {
                    if (ctx.bot) handleOpenBot(ctx.bot.id);
                  }}
                  className="ml-1 inline-flex h-6 shrink-0 items-center gap-1 rounded-full border border-border bg-secondary/70 px-1.5 pr-2 text-xs text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <BotAvatar
                    icon={ctx.bot.icon}
                    color={ctx.bot.color}
                    avatar={ctx.bot.avatar}
                    size="xs"
                  />
                  <span className="font-medium">@{ctx.bot.id}</span>
                </button>
              </TooltipTrigger>
              <TooltipContent>
                {t('session.owner')} @{ctx.bot.id}
              </TooltipContent>
            </Tooltip>
          )}
        </nav>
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

      <div className="ml-auto flex shrink-0 items-center gap-2">
        <span className="flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground">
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

        {!rightPanelOpen && (
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label={t('panel.open')}
                aria-keyshortcuts={ariaShortcut('app.right-panel')}
                onClick={() => {
                  setRightPanelOpen(true);
                }}
                className="relative z-10 flex size-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <PanelRight aria-hidden className="size-4" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {t('panel.open')} {shortcutText('app.right-panel')}
            </TooltipContent>
          </Tooltip>
        )}
      </div>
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

/** 新会话与加载中的 header：标题 + 右侧栏收起时的展开入口。 */
export function PlainHeader({ title }: { title: string }) {
  const { t } = useI18n();
  const rightPanelOpen = usePrefsStore((state) => state.rightPanel.open);
  const setRightPanelOpen = usePrefsStore((state) => state.setRightPanelOpen);

  return (
    <PageHeader>
      <h1 className="font-medium">{title}</h1>
      {!rightPanelOpen && (
        <div className="ml-auto flex shrink-0 items-center">
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label={t('panel.open')}
                aria-keyshortcuts={ariaShortcut('app.right-panel')}
                onClick={() => {
                  setRightPanelOpen(true);
                }}
                className="relative z-10 flex size-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <PanelRight aria-hidden className="size-4" />
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" align="end">
              {t('panel.open')} {shortcutText('app.right-panel')}
            </TooltipContent>
          </Tooltip>
        </div>
      )}
    </PageHeader>
  );
}
