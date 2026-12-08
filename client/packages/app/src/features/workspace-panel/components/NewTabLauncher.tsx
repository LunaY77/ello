import {
  BookOpen,
  Brain,
  ChevronRight,
  Code2,
  FileCode2,
  GitCompareArrows,
  GitPullRequest,
  Globe,
  Search,
  Sparkles,
  Terminal,
  Workflow,
} from 'lucide-react';
import { useMemo, type KeyboardEvent, type ReactNode } from 'react';
import { useNavigate } from 'react-router';

import {
  baseName,
  isUrlLike,
  normalizeBrowserUrl,
} from '../model/panel-helpers';

import { paths } from '@/config/paths';
import {
  useBootstrap,
  useBootstrapWorktrees,
  useBotDetail,
  useBots,
  useWorkflows,
  useWorktreeGitDiff,
  useWorktreePrs,
  useWorktreeTree,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { TreeNode } from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

export interface NewTabLauncherProps {
  botId: string | null;
  worktreeId?: string | null;
  browserUrl: string;
  onOpenBrowserUrl: (url: string) => void;
}

interface LauncherRow {
  id: string;
  icon: ReactNode;
  label: string;
  sub?: string;
  monoLabel?: boolean;
  monoSub?: boolean;
  badge?: string;
  chevron?: boolean;
  onSelect: () => void;
}

function collectFiles(nodes: readonly TreeNode[], max = 40): string[] {
  const out: string[] = [];
  const walk = (items: readonly TreeNode[]) => {
    for (const node of items) {
      if (out.length >= max) return;
      if (node.kind === 'file') {
        out.push(node.path);
      } else if (node.children?.length) {
        walk(node.children);
      }
    }
  };
  walk(nodes);
  return out;
}

function LauncherSectionHeader({
  title,
  count,
}: {
  title: string;
  count: number;
}) {
  return (
    <div className="flex items-center gap-1.5 px-2 pt-1 pb-1.5 text-xs font-semibold text-muted-foreground">
      <span>{title}</span>
      <span className="inline-grid h-4 min-w-4.5 place-items-center rounded-full bg-muted px-1.5 font-mono text-2xs text-muted-foreground">
        {count}
      </span>
    </div>
  );
}

function LauncherRowButton({ row }: { row: LauncherRow }) {
  return (
    <button
      type="button"
      onClick={row.onSelect}
      className="group flex min-h-8.5 w-full min-w-0 items-center gap-2.5 overflow-hidden rounded-md px-2.5 py-1.5 text-left text-sm text-foreground transition-colors hover:bg-accent"
    >
      <span className="inline-flex shrink-0 text-muted-foreground transition-colors group-hover:text-foreground">
        {row.icon}
      </span>
      <span
        className={cn(
          'shrink-0 truncate font-medium',
          !row.sub && 'min-w-0 shrink',
          row.monoLabel && 'font-mono text-xs',
        )}
      >
        {row.label}
      </span>
      {row.sub ? (
        <span
          className={cn(
            'min-w-0 flex-1 truncate text-xs text-muted-foreground',
            row.monoSub && 'font-mono',
          )}
        >
          {row.sub}
        </span>
      ) : (
        <span className="flex-1" />
      )}
      {row.badge ? (
        <span className="shrink-0 text-2xs text-muted-foreground">
          {row.badge}
        </span>
      ) : null}
      {row.chevron ? (
        <ChevronRight
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
      ) : null}
    </button>
  );
}

export function NewTabLauncher({
  botId,
  worktreeId: worktreeIdProp,
  browserUrl,
  onOpenBrowserUrl,
}: NewTabLauncherProps) {
  const { t } = useI18n();
  const navigate = useNavigate();

  const { data: bootstrap } = useBootstrap();
  const bootstrapWorktrees = useBootstrapWorktrees();
  const effectiveWorktreeId = worktreeIdProp ?? null;

  const botDetailQuery = useBotDetail(botId);
  const { bots } = useBots({ include_paused: true });
  const { workflows } = useWorkflows();
  const treeQuery = useWorktreeTree(effectiveWorktreeId);
  const prsQuery = useWorktreePrs(effectiveWorktreeId);
  const diffQuery = useWorktreeGitDiff(effectiveWorktreeId, {
    include_hunks: false,
  });

  const rpTabs = useUiStore((s) => s.rpTabs);
  const launcherQuery = useUiStore((s) => s.launcherQuery);
  const setLauncherQuery = useUiStore((s) => s.setLauncherQuery);
  const openPanelTab = useUiStore((s) => s.openPanelTab);
  const openNewTerminalTab = useUiStore((s) => s.openNewTerminalTab);
  const setActiveTab = useUiStore((s) => s.setActiveTab);
  const setBotDrill = useUiStore((s) => s.setBotDrill);
  const setCodeTreeOpen = useUiStore((s) => s.setCodeTreeOpen);

  const query = launcherQuery.trim();
  const needle = query.toLowerCase();
  const matches = (haystack: string) =>
    !needle || haystack.toLowerCase().includes(needle);

  const openIds = new Set(rpTabs.map((tab) => tab.id));
  const openBadge = (id: string) =>
    openIds.has(id) ? t('panel.opened') : undefined;

  const filePaths = useMemo(
    () => collectFiles(treeQuery.data?.entries ?? []),
    [treeQuery.data],
  );
  const firstOpenCodeFile =
    rpTabs.find((tab) => tab.kind === 'code' && tab.file)?.file ??
    filePaths[0] ??
    'README.md';
  const boundWorktree = effectiveWorktreeId
    ? bootstrapWorktrees.find((wt) => wt.id === effectiveWorktreeId)
    : undefined;
  const defaultProjectPath =
    boundWorktree?.path ?? bootstrap?.projects[0]?.root_path ?? '~/code/ello';
  const diffsCount = diffQuery.data?.total_files ?? 0;

  const bot =
    botDetailQuery.data ??
    (botId ? (bots.find((b) => b.id === botId) ?? null) : null);
  const botById = useMemo(() => new Map(bots.map((b) => [b.id, b])), [bots]);

  const urlRow: LauncherRow | null = isUrlLike(query)
    ? {
        id: 'launcher-url',
        icon: <Globe aria-hidden className="size-4" />,
        label: t('panel.openUrl'),
        sub: query,
        monoSub: true,
        chevron: true,
        onSelect: () => {
          onOpenBrowserUrl(normalizeBrowserUrl(query));
        },
      }
    : null;

  const toolRows: LauncherRow[] = (
    [
      {
        id: 'tool-diff',
        icon: <GitCompareArrows aria-hidden className="size-4" />,
        label: t('panel.reviewChanges'),
        sub: `${diffsCount} ${t('diff.files')}`,
        badge: openBadge('diff'),
        onSelect: () => {
          openPanelTab({ id: 'diff', kind: 'diff' });
        },
      },
      {
        id: 'tool-open-file',
        icon: <FileCode2 aria-hidden className="size-4" />,
        label: t('panel.openFile'),
        sub: baseName(firstOpenCodeFile),
        onSelect: () => {
          setCodeTreeOpen(true);
          openPanelTab({
            id: `file:${firstOpenCodeFile}`,
            kind: 'code',
            file: firstOpenCodeFile,
          });
        },
      },
      {
        id: 'tool-terminal',
        icon: <Terminal aria-hidden className="size-4" />,
        label: t('panel.tabTerminal'),
        sub: defaultProjectPath,
        monoSub: true,
        onSelect: () => {
          openNewTerminalTab();
        },
      },
      {
        id: 'tool-browser',
        icon: <Globe aria-hidden className="size-4" />,
        label: t('panel.tabBrowser'),
        sub: browserUrl,
        monoSub: true,
        badge: openBadge('browser'),
        onSelect: () => {
          openPanelTab({ id: 'browser', kind: 'browser' });
        },
      },
    ] satisfies LauncherRow[]
  ).filter((row) => matches(`${row.label} ${row.sub}`));

  const prRows: LauncherRow[] = (prsQuery.data?.items ?? [])
    .map((pr) => {
      const tabId = `pr:${pr.number}`;
      const label = `#${pr.number} ${pr.title}`;
      const sub = `${pr.head_branch} → ${pr.base_branch}`;
      return {
        id: tabId,
        icon: <GitPullRequest aria-hidden className="size-4" />,
        label,
        sub,
        monoLabel: true,
        badge: openBadge(tabId),
        onSelect: () => {
          openPanelTab({ id: tabId, kind: 'pr', pr: String(pr.number) });
        },
      };
    })
    .filter((row) => matches(`${row.label} ${row.sub}`));

  const fileRows: LauncherRow[] = filePaths
    .map((filePath) => {
      const tabId = `file:${filePath}`;
      return {
        id: tabId,
        icon: <Code2 aria-hidden className="size-4" />,
        label: baseName(filePath),
        sub: filePath,
        monoLabel: true,
        monoSub: true,
        badge: openBadge(tabId),
        onSelect: () => {
          openPanelTab({ id: tabId, kind: 'code', file: filePath });
        },
      };
    })
    .filter((row) => matches(`${row.label} ${row.sub}`));

  const botHarnessLabel = bot ? harnessText(bot.default_harness_id) : '';
  const botMemoryCount = botDetailQuery.data?.memory_stats.topic_count ?? 0;

  const botRows: LauncherRow[] = bot
    ? (
        [
          {
            id: `soul:${bot.id}`,
            icon: <BookOpen aria-hidden className="size-4" />,
            label: 'SOUL.md',
            sub: `@${bot.handle}`,
            monoLabel: true,
            badge: openBadge(`soul:${bot.id}`),
            onSelect: () => {
              openPanelTab({
                id: `soul:${bot.id}`,
                kind: 'soul',
                botId: bot.id,
              });
            },
          },
          {
            id: `bot-memory:${bot.id}`,
            icon: <Brain aria-hidden className="size-4" />,
            label: t('bot.memory'),
            sub: `${botMemoryCount} ${t('bot.items')}`,
            onSelect: () => {
              setActiveTab('info');
              setBotDrill('memory');
            },
          },
          {
            id: `bot-agent:${bot.id}`,
            icon: <Sparkles aria-hidden className="size-4" />,
            label: t('bot.agentAndModel'),
            sub: `${botHarnessLabel} · ${bot.default_model ?? 'default'}`,
            onSelect: () => {
              setActiveTab('info');
              setBotDrill('agent');
            },
          },
        ] satisfies LauncherRow[]
      ).filter((row) => matches(`${row.label} ${row.sub}`))
    : [];

  const workflowRows: LauncherRow[] = workflows
    .map((wf) => {
      const wfBot = botById.get(wf.bot_id);
      return {
        id: `wf:${wf.id}`,
        icon: <Workflow aria-hidden className="size-4" />,
        label: wf.name,
        sub: wf.schedule_expr ?? wf.trigger_kind,
        badge: `@${wfBot?.handle ?? wf.bot_id}`,
        onSelect: () => {
          void navigate(paths.workflows.getHref());
        },
      };
    })
    .filter((row) => matches(`${row.label} ${row.sub} ${row.badge}`));

  const orderedRows: LauncherRow[] = [
    ...(urlRow ? [urlRow] : []),
    ...toolRows,
    ...prRows,
    ...fileRows,
    ...botRows,
    ...workflowRows,
  ];

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key !== 'Enter') return;
    event.preventDefault();
    if (isUrlLike(query)) {
      onOpenBrowserUrl(normalizeBrowserUrl(query));
      return;
    }
    orderedRows[0]?.onSelect();
  };

  return (
    <div className="h-full overflow-x-hidden overflow-y-auto overscroll-contain px-5 pt-6 pb-9">
      <div className="mx-auto flex w-full max-w-[440px] min-w-0 flex-col gap-4.5">
        <label className="flex h-9.5 w-full min-w-0 items-center gap-2.5 rounded-full border border-border bg-card px-3.5 text-muted-foreground shadow-sm transition-shadow focus-within:border-primary focus-within:text-foreground focus-within:ring-2 focus-within:ring-ring/30">
          <Search aria-hidden className="size-4 shrink-0" />
          <span className="sr-only">{t('panel.launcherPh')}</span>
          <input
            type="text"
            value={launcherQuery}
            onChange={(event) => {
              setLauncherQuery(event.target.value);
            }}
            onKeyDown={handleKeyDown}
            placeholder={t('panel.launcherPh')}
            autoComplete="off"
            spellCheck={false}
            className="min-w-0 flex-1 border-0 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
          />
        </label>

        {urlRow ? (
          <div className="flex min-w-0 flex-col gap-0.5">
            <LauncherRowButton row={urlRow} />
          </div>
        ) : null}

        {toolRows.length > 0 ? (
          <div className="flex min-w-0 flex-col gap-0.5">
            {toolRows.map((row) => (
              <LauncherRowButton key={row.id} row={row} />
            ))}
          </div>
        ) : null}

        {prRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={t('panel.pullRequests')}
              count={prRows.length}
            />
            {prRows.map((row) => (
              <LauncherRowButton key={row.id} row={row} />
            ))}
          </section>
        ) : null}

        {fileRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={t('panel.projectFiles')}
              count={fileRows.length}
            />
            {fileRows.map((row) => (
              <LauncherRowButton key={row.id} row={row} />
            ))}
          </section>
        ) : null}

        {botRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={t('panel.botResources')}
              count={botRows.length}
            />
            {botRows.map((row) => (
              <LauncherRowButton key={row.id} row={row} />
            ))}
          </section>
        ) : null}

        {workflowRows.length > 0 ? (
          <section className="flex min-w-0 flex-col gap-0.5">
            <LauncherSectionHeader
              title={t('nav.workflows')}
              count={workflowRows.length}
            />
            {workflowRows.map((row) => (
              <LauncherRowButton key={row.id} row={row} />
            ))}
          </section>
        ) : null}

        {orderedRows.length === 0 ? (
          <div className="flex flex-col items-center justify-center gap-2 py-10 text-muted-foreground">
            <Search aria-hidden className="size-5 opacity-60" />
            <span className="text-sm font-medium">{t('panel.noResults')}</span>
          </div>
        ) : null}
      </div>
    </div>
  );
}
