import { ChevronDown, Plus } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useLocation } from 'react-router';

import { consumeBootRestoreGuard } from '../model/boot-restore';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  useBootstrap,
  useBootstrapWorktrees,
  useBots,
  useProjects,
  useShell,
} from '@/features/connection';
import { Composer, resolveDefaultSessionWorkspace } from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import { navigate, navigateTo } from '@/lib/navigation';
import { getOverlaysActions } from '@/store/overlays';
import { getPrefsState } from '@/store/prefs';

export interface HomeViewProps {
  /** 显式新建意图（`/new` 路由），跳过冷启动自动恢复重定向。 */
  explicitNew?: boolean;
  /** 供 Storybook 覆盖水合加载态。 */
  loadingOverride?: boolean;
  /** 供 Storybook 覆盖 Bot 数量为空的冷启动态。 */
  emptyBotsOverride?: boolean;
  /** 供 Storybook 覆盖项目数量为空的冷启动态。 */
  emptyProjectsOverride?: boolean;
}

/**
 * C08 · 极净首屏起始画布：
 * - 零审批流瀑布、零插画、零入场编排动画
 * - 一次性 didBootRestore 防 `+` 死循环
 * - 水合未就绪时纯 bg-background 空画布防闪 CTA
 * - 仅 2 个核心元素（目标 @Bot 行 / 创建第一个 Bot + 真实 Composer）+ 1 个 0 项目冷启动单行轻条
 */
export function HomeView({
  explicitNew = false,
  loadingOverride = false,
  emptyBotsOverride = false,
  emptyProjectsOverride = false,
}: HomeViewProps = {}) {
  const location = useLocation();
  const shell = useShell();
  const { pick } = useI18n();
  const bootstrapQuery = useBootstrap();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const botsQuery = useBots();
  const projectsQuery = useProjects();

  const bots = useMemo(
    () => (emptyBotsOverride ? [] : botsQuery.bots),
    [emptyBotsOverride, botsQuery.bots],
  );
  const projects = useMemo(
    () => (emptyProjectsOverride ? [] : projectsQuery.projects),
    [emptyProjectsOverride, projectsQuery.projects],
  );

  const [selectedBotId, setSelectedBotId] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const locationState = location.state as { explicitNew?: boolean } | null;
  const isExplicitNew = explicitNew || locationState?.explicitNew === true;

  // 一次性冷启动恢复守卫：仅允许恢复 Bots 工作区路径（/b/*、/s/*），绝不被历史 /connectors 等外围路径劫持
  useEffect(() => {
    if (isExplicitNew || !consumeBootRestoreGuard()) return;
    const saved = getPrefsState().lastActiveRoute;
    if (saved && /^\/(b|s)\/[^/?#]+/.test(saved)) {
      navigateTo(saved, true);
    }
  }, [isExplicitNew]);

  const activeBot = useMemo(() => {
    if (bots.length === 0) return null;
    if (selectedBotId) {
      const found = bots.find((bot) => bot.id === selectedBotId);
      if (found) return found;
    }
    return bots[0] ?? null;
  }, [bots, selectedBotId]);

  const defaultWorkspace = useMemo(
    () =>
      emptyProjectsOverride
        ? { projectId: null, worktreeId: null }
        : resolveDefaultSessionWorkspace({
            bot: activeBot,
            worktrees: bootstrapWorktrees,
          }),
    [activeBot, bootstrapWorktrees, emptyProjectsOverride],
  );

  const isHydrating =
    loadingOverride ||
    shell === null ||
    ((bootstrapQuery.isPending ||
      botsQuery.isPending ||
      projectsQuery.isPending) &&
      !bootstrapQuery.data &&
      bots.length === 0 &&
      projects.length === 0);

  // 水合未就绪：纯 bg-background 安静画布，绝不闪现空态 CTA
  if (isHydrating) {
    return (
      <div
        data-testid="home-hydrating"
        className="flex h-full min-h-0 flex-1 bg-background"
      />
    );
  }

  const zeroBots = bots.length === 0;

  return (
    <div
      data-testid="home-canvas"
      className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-background"
    >
      <div className="mx-auto flex w-full max-w-[680px] flex-1 flex-col justify-center gap-3.5 px-5 pb-14">
        {/* 1. Target Bot row */}
        <div className="flex items-center justify-between gap-2">
          {zeroBots ? (
            <Button
              type="button"
              variant="outline"
              size="xs"
              data-testid="home-create-first-bot"
              onClick={() => {
                getOverlaysActions().openDialog('new-bot');
              }}
            >
              <Plus aria-hidden className="size-3.5" />
              <span>
                {pick({ zh: '创建第一个 Bot', en: 'Create first Bot' })}
              </span>
            </Button>
          ) : activeBot ? (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  data-testid="home-bot-picker"
                  className="inline-flex h-7 items-center gap-1.5 rounded-[6px] px-1.5 text-[13px] font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <BotAvatar
                    botId={activeBot.id}
                    icon={activeBot.icon}
                    color={activeBot.color}
                    avatar={activeBot.avatar_ref}
                    name={activeBot.name}
                    size="sm"
                  />
                  <span>{activeBot.name}</span>
                  <ChevronDown
                    aria-hidden
                    className="size-3.5 text-muted-foreground"
                  />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="min-w-48">
                {bots.map((bot) => (
                  <DropdownMenuItem
                    key={bot.id}
                    onSelect={() => {
                      setSelectedBotId(bot.id);
                    }}
                  >
                    <BotAvatar
                      botId={bot.id}
                      icon={bot.icon}
                      color={bot.color}
                      avatar={bot.avatar_ref}
                      name={bot.name}
                      size="sm"
                    />
                    <span className="truncate font-medium">{bot.name}</span>
                    {bot.role && (
                      <span className="ml-auto truncate text-2xs text-muted-foreground">
                        {bot.role}
                      </span>
                    )}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          ) : null}
        </div>

        {/* 2. Real Tiptap Composer（含 C13 统一收口的底部工作目录/冷启动条） */}
        <Composer
          sessionId={null}
          botId={activeBot?.id ?? null}
          defaultProjectId={defaultWorkspace.projectId}
          defaultWorktreeId={defaultWorkspace.worktreeId}
          flush
          disabled={zeroBots}
          busy={submitting || !activeBot}
          emptyProjectsOverride={emptyProjectsOverride}
          placeholder={
            zeroBots || !activeBot
              ? pick({
                  zh: '先创建一个 Bot 即可开始对话',
                  en: 'Create a Bot first to start chatting',
                })
              : pick({
                  zh: `向 ${activeBot.name} 发送消息…`,
                  en: `Message ${activeBot.name}…`,
                })
          }
          onSubmit={(text, attachments, meta) => {
            if (!activeBot || submitting) return;
            setSubmitting(true);
            const targetProjectId =
              meta?.projectId !== undefined
                ? meta.projectId
                : defaultWorkspace.projectId;
            const targetWorktreeId =
              meta?.worktreeId !== undefined
                ? meta.worktreeId
                : targetProjectId === defaultWorkspace.projectId
                  ? defaultWorkspace.worktreeId
                  : null;
            void shell
              .sendNew(
                {
                  bot_id: activeBot.id,
                  project_id: targetProjectId,
                  worktree_id: targetWorktreeId,
                  session_kind: targetProjectId ? 'project' : 'home',
                  title: '',
                  model_override: meta?.modelOverride?.model ?? null,
                  effort_override: meta?.modelOverride?.effort ?? null,
                  fast_override: meta?.modelOverride?.fast ?? null,
                  permission_mode_override: meta?.permissionMode ?? null,
                },
                text,
                attachments,
                {
                  segments: meta?.apiSegments,
                },
              )
              .then(({ session }) => {
                if (session) {
                  navigate(session.id, true);
                }
              })
              .finally(() => {
                setSubmitting(false);
              });
          }}
        />
      </div>
    </div>
  );
}
