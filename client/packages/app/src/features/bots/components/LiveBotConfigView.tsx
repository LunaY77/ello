import { Loader2, Lock, RefreshCw, WifiOff } from 'lucide-react';
import { useEffect, useId, useState, type SyntheticEvent } from 'react';
import { useNavigate } from 'react-router';

import { validateMemoryTopicSlug } from '../model/bot-config-mappers';
import {
  useLiveBotConfig,
  type CreateTopicNoteInput,
} from '../model/use-live-bot-config';

import type {
  BotConfigDocMode,
  BotConfigHeaderTabId,
  BotConfigMemoryItemKey,
  BotConfigMemoryTab,
  BotConfigSectionId,
  BotConfigWorkspaceView,
} from './bot-config-types';
import { BotConfigView } from './BotConfigView';

import { useChromeI18n } from '@/components/layouts/chrome';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Skeleton } from '@/components/ui/skeleton';
import { Switch } from '@/components/ui/switch';
import { paths } from '@/config/paths';
import type { MemoryType } from '@/lib/api';
import { cn } from '@/utils/cn';

const MEMORY_TYPE_OPTIONS: readonly {
  readonly id: MemoryType;
  readonly label: { readonly zh: string; readonly en: string };
}[] = [
  { id: 'project', label: { zh: '项目', en: 'Project' } },
  { id: 'feedback', label: { zh: '反馈', en: 'Feedback' } },
  { id: 'user', label: { zh: '用户', en: 'User' } },
  { id: 'reference', label: { zh: '参考', en: 'Reference' } },
];

export interface LiveBotConfigViewProps {
  /** 目标 Bot ID。 */
  readonly botId: string;
  /** 顶层工作区模式：`config`（单栏 4 组配置）或 `memory`（扁平 2 栏人设与记忆）。 */
  readonly view?: BotConfigWorkspaceView;
  /** 可选锚点/深链分区标识。 */
  readonly section?: BotConfigSectionId;
  readonly defaultSection?: BotConfigSectionId;
  readonly onSectionChange?: (section: BotConfigSectionId) => void;
  /** 顶栏 4 Tab 状态（`hideHeader` 为 `false` 时展示）。 */
  readonly activeHeaderTab?: BotConfigHeaderTabId;
  readonly onHeaderTabChange?: (tab: BotConfigHeaderTabId) => void;
  /** 当外层路由（如 `BotOverviewPage`）已绘制 Bot 页头时隐藏内置页头。 */
  readonly hideHeader?: boolean;
  /** 深链直达人设与记忆时的初始选中文件与子模式。 */
  readonly initialMemoryItem?: BotConfigMemoryItemKey;
  readonly initialSoulMode?: BotConfigDocMode;
  readonly initialMemoryTab?: BotConfigMemoryTab;
  /** Bot 删除成功后的外部回调（如路由跳转回工作台首页）。 */
  readonly onDeleted?: (deletedBotId: string) => void;
  /** 点击「全局连接器 ↗」时的回调（缺省自动导航至 `/connectors`）。 */
  readonly onOpenGlobalConnectors?: () => void;
  readonly className?: string;
}

function LiveBotConfigSkeleton({ className }: { readonly className?: string }) {
  return (
    <div
      data-testid="live-bot-config-loading"
      aria-busy="true"
      className={cn(
        'flex h-full min-h-0 w-full flex-col overflow-hidden bg-floor p-2.5',
        className,
      )}
    >
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)]">
        <div className="flex items-center gap-2 border-b border-border-subtle px-8 py-2.5">
          <Skeleton className="h-6 w-14 rounded-[var(--radius-sm)]" />
          <Skeleton className="h-6 w-20 rounded-[var(--radius-sm)]" />
          <Skeleton className="h-6 w-20 rounded-[var(--radius-sm)]" />
          <Skeleton className="h-6 w-20 rounded-[var(--radius-sm)]" />
        </div>
        <div className="mx-auto flex w-full max-w-[680px] flex-1 flex-col gap-4 p-8">
          <Skeleton className="h-6 w-40 rounded-[var(--radius-xs)]" />
          <Skeleton className="h-12 w-full rounded-[var(--radius-md)]" />
          <Skeleton className="h-12 w-full rounded-[var(--radius-md)]" />
          <Skeleton className="h-12 w-full rounded-[var(--radius-md)]" />
        </div>
      </div>
    </div>
  );
}

interface NewTopicNoteDialogProps {
  readonly open: boolean;
  readonly writableProjects: readonly {
    readonly id: string;
    readonly name: string;
  }[];
  readonly onOpenChange: (open: boolean) => void;
  readonly onSubmit: (input: CreateTopicNoteInput) => Promise<void>;
}

function NewTopicNoteDialog({
  open,
  writableProjects,
  onOpenChange,
  onSubmit,
}: NewTopicNoteDialogProps) {
  const { pick } = useChromeI18n();
  const uid = useId();
  const [scope, setScope] = useState<'bot' | 'project'>('bot');
  const [projectId, setProjectId] = useState<string>(
    () => writableProjects[0]?.id ?? '',
  );
  const [slug, setSlug] = useState('');
  const [type, setType] = useState<MemoryType>('project');
  const [description, setDescription] = useState('');
  const [body, setBody] = useState('');
  const [locked, setLocked] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);

  const resetForm = () => {
    setScope('bot');
    setProjectId(writableProjects[0]?.id ?? '');
    setSlug('');
    setType('project');
    setDescription('');
    setBody('');
    setLocked(true);
    setErrorText(null);
  };

  const handleOpenChange = (nextOpen: boolean) => {
    if (submitting) return;
    if (!nextOpen) {
      resetForm();
    }
    onOpenChange(nextOpen);
  };

  const handleFormSubmit = (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;
    const slugCheck = validateMemoryTopicSlug(slug);
    if (!slugCheck.ok) {
      setErrorText(
        slugCheck.reason === 'reserved'
          ? pick({
              zh: '该主题名称为系统保留字，请更换其他文件名',
              en: 'This topic name is reserved; please choose another slug',
            })
          : pick({
              zh: '文件名需为 1–64 位小写字母、数字、连字符或下划线，且以字母或数字开头',
              en: 'Slug must be 1–64 lowercase ASCII characters ([a-z0-9_-]) starting with a letter or digit',
            }),
      );
      return;
    }
    if (!body.trim()) {
      setErrorText(
        pick({ zh: '请填写笔记正文内容', en: 'Note body is required' }),
      );
      return;
    }

    const targetProjectId =
      scope === 'project' ? projectId || writableProjects[0]?.id : undefined;

    setSubmitting(true);
    setErrorText(null);
    void onSubmit({
      scope,
      ...(targetProjectId ? { projectId: targetProjectId } : {}),
      slug: slugCheck.slug,
      type,
      description,
      body,
      locked,
    })
      .then(() => {
        resetForm();
        onOpenChange(false);
      })
      .catch((err: unknown) => {
        setErrorText(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        setSubmitting(false);
      });
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        data-testid="new-topic-note-dialog"
        className="sm:max-w-[480px]"
      >
        <DialogHeader>
          <DialogTitle>
            {pick({ zh: '新建主题笔记', en: 'New topic note' })}
          </DialogTitle>
        </DialogHeader>

        <form onSubmit={handleFormSubmit} className="grid gap-3">
          {writableProjects.length > 0 ? (
            <div className="grid grid-cols-[120px_minmax(0,1fr)] gap-2">
              <div className="grid gap-1">
                <label
                  htmlFor={`${uid}-scope`}
                  className="text-xs font-medium text-foreground"
                >
                  {pick({ zh: '作用域', en: 'Scope' })}
                </label>
                <select
                  id={`${uid}-scope`}
                  data-testid="new-topic-scope-select"
                  value={scope}
                  onChange={(event) => {
                    const nextScope =
                      event.target.value === 'project' ? 'project' : 'bot';
                    setScope(nextScope);
                    if (nextScope === 'project' && !projectId) {
                      setProjectId(writableProjects[0]?.id ?? '');
                    }
                  }}
                  className="h-8 rounded-[var(--radius-sm)] border border-border bg-background px-2 text-xs text-foreground outline-none focus:border-ring"
                >
                  <option value="bot">
                    {pick({ zh: 'Bot 记忆', en: 'Bot memory' })}
                  </option>
                  <option value="project">
                    {pick({ zh: '项目共享', en: 'Project shared' })}
                  </option>
                </select>
              </div>
              {scope === 'project' ? (
                <div className="grid gap-1">
                  <label
                    htmlFor={`${uid}-project`}
                    className="text-xs font-medium text-foreground"
                  >
                    {pick({ zh: '目标项目', en: 'Target project' })}
                  </label>
                  <select
                    id={`${uid}-project`}
                    data-testid="new-topic-project-select"
                    value={projectId || writableProjects[0]?.id || ''}
                    onChange={(event) => {
                      setProjectId(event.target.value);
                    }}
                    className="h-8 rounded-[var(--radius-sm)] border border-border bg-background px-2 text-xs text-foreground outline-none focus:border-ring"
                  >
                    {writableProjects.map((proj) => (
                      <option key={proj.id} value={proj.id}>
                        {proj.name}
                      </option>
                    ))}
                  </select>
                </div>
              ) : null}
            </div>
          ) : null}

          <div className="grid gap-1">
            <label
              htmlFor={`${uid}-slug`}
              className="text-xs font-medium text-foreground"
            >
              {pick({ zh: '主题文件名', en: 'Topic slug' })}
            </label>
            <input
              id={`${uid}-slug`}
              data-testid="new-topic-slug-input"
              type="text"
              value={slug}
              onChange={(event) => {
                setSlug(event.target.value);
                if (errorText) setErrorText(null);
              }}
              placeholder={pick({
                zh: '例如 release-gates',
                en: 'e.g. release-gates',
              })}
              autoComplete="off"
              spellCheck={false}
              className="h-8 rounded-[var(--radius-sm)] border border-border bg-background px-2.5 font-mono text-xs text-foreground outline-none focus:border-ring"
            />
          </div>

          <div className="grid grid-cols-[120px_minmax(0,1fr)] gap-2">
            <div className="grid gap-1">
              <label
                htmlFor={`${uid}-type`}
                className="text-xs font-medium text-foreground"
              >
                {pick({ zh: '分类', en: 'Category' })}
              </label>
              <select
                id={`${uid}-type`}
                data-testid="new-topic-type-select"
                value={type}
                onChange={(event) => {
                  const nextVal = event.target.value as MemoryType;
                  setType(nextVal);
                }}
                className="h-8 rounded-[var(--radius-sm)] border border-border bg-background px-2 text-xs text-foreground outline-none focus:border-ring"
              >
                {MEMORY_TYPE_OPTIONS.map((opt) => (
                  <option key={opt.id} value={opt.id}>
                    {pick(opt.label)}
                  </option>
                ))}
              </select>
            </div>

            <div className="grid gap-1">
              <label
                htmlFor={`${uid}-desc`}
                className="text-xs font-medium text-foreground"
              >
                {pick({ zh: '摘要说明', en: 'Summary' })}
              </label>
              <input
                id={`${uid}-desc`}
                data-testid="new-topic-desc-input"
                type="text"
                maxLength={120}
                value={description}
                onChange={(event) => {
                  setDescription(event.target.value);
                }}
                placeholder={pick({
                  zh: '一句话概括本篇笔记用途',
                  en: 'One-line summary for memory index',
                })}
                className="h-8 rounded-[var(--radius-sm)] border border-border bg-background px-2.5 text-xs text-foreground outline-none focus:border-ring"
              />
            </div>
          </div>

          <div className="grid gap-1">
            <label
              htmlFor={`${uid}-body`}
              className="text-xs font-medium text-foreground"
            >
              {pick({ zh: '正文（Markdown）', en: 'Body (Markdown)' })}
            </label>
            <textarea
              id={`${uid}-body`}
              data-testid="new-topic-body-input"
              rows={6}
              maxLength={8000}
              value={body}
              onChange={(event) => {
                setBody(event.target.value);
                if (errorText) setErrorText(null);
              }}
              placeholder={pick({
                zh: '# 主题标题\n\n记录需要长期保留的架构或协作约束…',
                en: '# Topic Title\n\nRecord durable architecture or team conventions…',
              })}
              className="min-h-[132px] w-full resize-y rounded-[var(--radius-sm)] border border-border bg-background px-2.5 py-2 font-mono text-xs leading-relaxed text-foreground outline-none focus:border-ring"
            />
          </div>

          <div className="flex min-h-9 items-center justify-between rounded-[var(--radius-sm)] border border-border bg-muted/35 px-2.5 py-1.5">
            <span className="inline-flex items-center gap-1.5 text-xs text-foreground">
              <Lock
                aria-hidden="true"
                className="size-3.5 text-muted-foreground"
              />
              <span>
                {pick({
                  zh: '手动保护（自动整理不覆盖）',
                  en: 'Manual protection (skip auto tidy)',
                })}
              </span>
            </span>
            <Switch
              checked={locked}
              aria-label={pick({ zh: '手动保护', en: 'Manual protection' })}
              onCheckedChange={setLocked}
            />
          </div>

          {errorText ? (
            <p role="alert" className="text-xs text-destructive">
              {errorText}
            </p>
          ) : null}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={submitting}
              onClick={() => {
                handleOpenChange(false);
              }}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
            <Button
              type="submit"
              size="sm"
              disabled={submitting}
              data-testid="new-topic-submit-btn"
            >
              {submitting ? (
                <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
              ) : null}
              <span>{pick({ zh: '创建笔记', en: 'Create note' })}</span>
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/**
 * 生产级 Bot 配置工作区容器：100% 对接真实 Go 控制面 API，零假数据、零占位。
 * 供 `/b/:botId?tab=memory` 与 `/b/:botId?tab=about` 直接嵌入复用。
 */
export function LiveBotConfigView({
  botId,
  view,
  section,
  defaultSection = 'general',
  onSectionChange,
  activeHeaderTab,
  onHeaderTabChange,
  hideHeader = false,
  initialMemoryItem,
  initialSoulMode = 'preview',
  initialMemoryTab,
  onDeleted,
  onOpenGlobalConnectors,
  className,
}: LiveBotConfigViewProps) {
  const { pick } = useChromeI18n();
  const navigate = useNavigate();
  const [newTopicOpen, setNewTopicOpen] = useState(false);

  // 切换 botId 时立即关闭并复位「新建主题笔记」弹窗，防止跨 Bot 误提交草稿
  useEffect(() => {
    setNewTopicOpen(false);
  }, [botId]);

  const live = useLiveBotConfig(botId, { onDeleted });

  const handleOpenGlobalConnectors = () => {
    if (onOpenGlobalConnectors) {
      onOpenGlobalConnectors();
      return;
    }
    void navigate(paths.connectors.getHref());
  };

  if (live.status === 'loading') {
    return <LiveBotConfigSkeleton className={className} />;
  }

  if (live.status === 'error' || !live.profile) {
    return (
      <div
        data-testid="live-bot-config-error"
        className={cn(
          'flex h-full min-h-0 w-full items-center justify-center bg-floor p-6',
          className,
        )}
      >
        <div className="flex max-w-sm flex-col items-center gap-3 rounded-[var(--radius-paper)] bg-paper px-6 py-7 text-center shadow-[var(--paper-lift)]">
          <WifiOff
            aria-hidden="true"
            className="size-6 text-muted-foreground"
          />
          <div className="text-sm font-semibold text-foreground">
            {pick({ zh: '加载 Bot 配置失败', en: 'Failed to load Bot config' })}
          </div>
          {live.errorMessage ? (
            <p className="text-xs text-muted-foreground">{live.errorMessage}</p>
          ) : null}
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={live.retry}
          >
            <RefreshCw aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '重试', en: 'Retry' })}</span>
          </Button>
        </div>
      </div>
    );
  }

  return (
    <>
      <BotConfigView
        profile={live.profile}
        folders={live.folders}
        harnesses={live.harnesses}
        models={live.models}
        projects={live.projects}
        connectors={live.connectors}
        skills={live.skills}
        soulContent={live.soulContent}
        memoryFacts={live.memoryFacts}
        memoryLastTidiedLabel={live.memoryLastTidiedLabel}
        memoryTidyReceipt={live.memoryTidyReceipt}
        memoryCandidates={live.memoryCandidates}
        topicNotes={live.topicNotes}
        projectMemories={live.projectMemories}
        transferTargets={live.transferTargets}
        view={view}
        section={section}
        defaultSection={defaultSection}
        onSectionChange={onSectionChange}
        activeHeaderTab={activeHeaderTab}
        onHeaderTabChange={onHeaderTabChange}
        hideHeader={hideHeader}
        initialMemoryItem={initialMemoryItem}
        initialSoulMode={initialSoulMode}
        initialMemoryTab={initialMemoryTab}
        onUpdateProfile={live.updateProfile}
        onUploadAvatar={live.uploadAvatar}
        onDeleteBot={live.deleteBot}
        onToggleProjectGrant={live.toggleProjectGrant}
        onChangeProjectAccessRole={live.changeProjectAccessRole}
        onToggleConnectorAcl={live.toggleConnectorAcl}
        onOpenGlobalConnectors={handleOpenGlobalConnectors}
        onToggleSkill={live.toggleSkill}
        onSaveSoul={live.saveSoul}
        onForgetMemoryFact={live.forgetMemoryFact}
        onRestoreMemoryFact={live.restoreMemoryFact}
        onTidyMemory={live.tidyMemory}
        onUndoTidyMemory={live.undoTidyMemory}
        onRebuildMemory={live.rebuildMemory}
        onCreateTopicNote={() => {
          setNewTopicOpen(true);
        }}
        onSaveTopicNote={live.saveTopicNote}
        onArchiveTopicNote={live.archiveTopicNote}
        onRestoreTopicNote={live.restoreTopicNote}
        onDeleteTopicNote={live.deleteTopicNote}
        onToggleTopicLock={live.toggleTopicLock}
        onSaveProjectMemory={live.saveProjectMemory}
        onArchiveProjectMemory={live.archiveProjectMemory}
        className={className}
      />

      <NewTopicNoteDialog
        key={botId}
        open={newTopicOpen}
        writableProjects={live.projects
          .filter((p) => p.linked && p.accessRole === 'member')
          .map((p) => ({ id: p.id, name: p.name }))}
        onOpenChange={setNewTopicOpen}
        onSubmit={live.createTopicNote}
      />
    </>
  );
}
