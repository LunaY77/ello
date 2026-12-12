import {
  Check,
  ChevronDown,
  Folder,
  Globe,
  Lock,
  PanelTop,
  Plug,
  Search,
  Shield,
  Terminal,
  Wrench,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';

import {
  NEW_BOT_COPY,
  NEW_BOT_EFFORT_OPTIONS,
  NEW_BOT_HARNESS_NAMES,
  NEW_BOT_HARNESS_SHORT,
  NEW_BOT_PERM_OPTIONS,
  normalizeSegmentedEffort,
  type NewBotPopoverId,
  type SegmentedEffortId,
} from './new-bot-copy';

import { HarnessIcon } from '@/components/bot-avatar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { Switch } from '@/components/ui/switch';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type {
  BotPermissionMode,
  Connector,
  HarnessId,
  Project,
  ReasoningEffort,
} from '@/lib/api';
import type { buildHarnessCapabilityCatalog } from '@/lib/composer';
import { cn } from '@/utils/cn';

type HarnessCapabilityCatalog = ReturnType<
  typeof buildHarnessCapabilityCatalog
>;

export interface NewBotPropertyGridProps {
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: BotPermissionMode;
  projectIds: readonly string[];
  tools: { web: boolean; browser: boolean; terminal: boolean };
  connectorIds: readonly string[];
  orderedHarnessIds: readonly HarnessId[];
  harnessCatalog: HarnessCapabilityCatalog;
  projects: readonly Project[];
  connectors: readonly Connector[];
  openPopover: NewBotPopoverId | null;
  onPopoverOpenChange: (popover: NewBotPopoverId, open: boolean) => void;
  onSelectEngineModel: (engine: HarnessId, model: string) => void;
  onToggleFast: (fast: boolean) => void;
  onSelectEffort: (effort: SegmentedEffortId) => void;
  onSelectPerm: (perm: BotPermissionMode) => void;
  onToggleProject: (projectId: string) => void;
  onToggleTool: (tool: 'web' | 'browser' | 'terminal') => void;
  onToggleConnector: (connectorId: string) => void;
}

const POPOVER_CONTENT_CLASS =
  'origin-(--radix-popover-content-transform-origin) rounded-[10px] border-border bg-popover p-[5px] shadow-lg data-[state=open]:duration-150 data-[state=open]:ease-[var(--ease-out)] data-[state=open]:zoom-in-[0.96] data-[state=closed]:duration-110 data-[state=closed]:ease-[var(--ease-out)] data-[state=closed]:zoom-out-[0.96]';

/**
 * `NewBotDialog v2.1` Zone 4 自解释三行无框键值属性表（Property Grid）：
 * - Row 1：`模型`（全宽 `[<HarnessIcon /> 引擎 · 模型 ⌄]`，浮层内 4 引擎分段切换 + 模型列表 + 单行 `快速模式` Switch）
 * - Row 2：`思考强度`（4 档直点分段器 `[ 低 | 中 | 高 | 极高 ]`，零下拉框）+ `执行权限`（纯单行下拉）
 * - Row 3：`能力范围`（`[关联项目]` · `[工具 · N/3]` · `[连接器 · N]`，无连接器时隐藏第三枚）
 * - 全局严格零第二行灰色解释文字；Antigravity 下 `联网搜索` 仅以 `12px` 锁图标 + 置灰开启 Switch + 悬停 Tooltip 表达。
 */
export function NewBotPropertyGrid({
  engine,
  model,
  effort,
  fast,
  perm,
  projectIds,
  tools,
  connectorIds,
  orderedHarnessIds,
  harnessCatalog,
  projects,
  connectors,
  openPopover,
  onPopoverOpenChange,
  onSelectEngineModel,
  onToggleFast,
  onSelectEffort,
  onSelectPerm,
  onToggleProject,
  onToggleTool,
  onToggleConnector,
}: NewBotPropertyGridProps) {
  const { pick } = useI18n();
  const [engineTab, setEngineTab] = useState<HarnessId>(engine);
  const [modelSearch, setModelSearch] = useState('');

  // 当模板或外部草稿切换默认引擎时，同步模型浮层的当前引擎分页。
  useEffect(() => {
    setEngineTab(engine);
  }, [engine]);

  const isAgy = engine === 'agy';
  const effectiveWeb = isAgy ? true : tools.web;
  const toolCount = [effectiveWeb, tools.browser, tools.terminal].filter(
    Boolean,
  ).length;
  const activeEffort = normalizeSegmentedEffort(effort);
  const activePermOption =
    NEW_BOT_PERM_OPTIONS.find((item) => item.id === perm) ??
    NEW_BOT_PERM_OPTIONS[2] ??
    NEW_BOT_PERM_OPTIONS[0];

  const activeTabModels = harnessCatalog[engineTab].models;
  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase();
    if (!q) return activeTabModels;
    return activeTabModels.filter((m) => m.id.toLowerCase().includes(q));
  }, [activeTabModels, modelSearch]);

  const selectedProjects = useMemo(
    () => projects.filter((p) => projectIds.includes(p.id)),
    [projects, projectIds],
  );
  const firstProjectLabel =
    selectedProjects[0]?.name ?? projectIds[0] ?? pick(NEW_BOT_COPY.projects);

  const enginePopoverOpen = openPopover === 'engine';
  const permPopoverOpen = openPopover === 'perm';
  const projectsPopoverOpen = openPopover === 'projects';
  const toolsPopoverOpen = openPopover === 'tools';
  const connectorsPopoverOpen = openPopover === 'connectors';

  const agyTip = pick(NEW_BOT_COPY.toolWebAgyTip);

  return (
    <div
      data-testid="new-bot-property-grid"
      className="flex flex-col border-t border-border/75"
    >
      {/* Row 1: 模型 */}
      <div className="flex min-h-[44px] items-center gap-3 border-b border-border/75 py-1.5">
        <span className="w-[66px] shrink-0 text-xs font-medium whitespace-nowrap text-muted-foreground select-none">
          {pick(NEW_BOT_COPY.keyModel)}
        </span>
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <Popover
            open={enginePopoverOpen}
            onOpenChange={(next) => {
              if (next) {
                setEngineTab(engine);
                setModelSearch('');
              }
              onPopoverOpenChange('engine', next);
            }}
          >
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="new-bot-model-trigger"
                aria-expanded={enginePopoverOpen}
                className={cn(
                  'inline-flex h-[30px] w-full items-center justify-between gap-2 rounded-[7px] border border-border bg-popover px-2.5 text-[12.5px] font-medium whitespace-nowrap text-foreground transition-[background-color,border-color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.98] pointer-hover:border-foreground/20 pointer-hover:bg-accent/60',
                  enginePopoverOpen && 'border-foreground/20 bg-accent/80',
                )}
              >
                <span className="inline-flex min-w-0 flex-1 items-center gap-[7px]">
                  <HarnessIcon engine={engine} size={14} />
                  <span className="shrink-0 font-medium text-foreground">
                    {NEW_BOT_HARNESS_NAMES[engine]}
                  </span>
                  <span
                    aria-hidden="true"
                    className="shrink-0 text-muted-foreground/60"
                  >
                    ·
                  </span>
                  <span className="min-w-0 truncate font-normal text-muted-foreground">
                    {model || pick(NEW_BOT_COPY.modelDefault)}
                  </span>
                  {fast && (
                    <span className="inline-flex h-[18px] shrink-0 items-center rounded-[4px] bg-secondary px-[5px] text-[10.5px] font-medium text-muted-foreground">
                      {pick(NEW_BOT_COPY.fastBadge)}
                    </span>
                  )}
                </span>
                <ChevronDown
                  aria-hidden="true"
                  className="size-3 shrink-0 text-muted-foreground opacity-80"
                />
              </button>
            </PopoverTrigger>
            <PopoverContent
              align="start"
              sideOffset={6}
              data-testid="new-bot-engine-popover"
              className={cn(POPOVER_CONTENT_CLASS, 'w-[356px] p-[7px]')}
            >
              <div
                role="tablist"
                aria-label={pick(NEW_BOT_COPY.keyModel)}
                className="mb-1.5 grid grid-cols-4 gap-[3px] rounded-lg border border-border/75 bg-muted p-[3px]"
              >
                {orderedHarnessIds.map((hid) => {
                  const active = engineTab === hid;
                  return (
                    <button
                      key={hid}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      data-engine-tab={hid}
                      onClick={() => {
                        setEngineTab(hid);
                        setModelSearch('');
                      }}
                      className={cn(
                        'inline-flex h-[27px] items-center justify-center gap-1 rounded-[5px] px-1 text-[11.5px] font-medium transition-[background-color,color] duration-[90ms] outline-none focus-visible:ring-1 focus-visible:ring-ring',
                        active
                          ? 'bg-popover text-foreground shadow-xs ring-1 ring-foreground/[0.06] dark:bg-accent'
                          : 'text-muted-foreground pointer-hover:text-foreground',
                      )}
                    >
                      <HarnessIcon engine={hid} size={13} />
                      <span>{NEW_BOT_HARNESS_SHORT[hid]}</span>
                    </button>
                  );
                })}
              </div>

              {activeTabModels.length > 8 && (
                <div className="relative mb-1.5">
                  <Search
                    aria-hidden="true"
                    className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
                  />
                  <input
                    type="text"
                    value={modelSearch}
                    onChange={(event) => {
                      setModelSearch(event.target.value);
                    }}
                    placeholder={pick(NEW_BOT_COPY.modelSearchPlaceholder)}
                    aria-label={pick(NEW_BOT_COPY.modelSearchPlaceholder)}
                    className="h-7 w-full rounded-[6px] border border-border bg-muted/50 pr-2.5 pl-7 text-xs text-foreground outline-none placeholder:text-muted-foreground/75 focus:border-foreground/25 focus:bg-background"
                  />
                </div>
              )}

              <div
                role="listbox"
                className="flex max-h-[210px] flex-col gap-0.5 overflow-y-auto"
              >
                {filteredModels.length === 0 ? (
                  <div className="px-2.5 py-2 text-xs text-muted-foreground">
                    {activeTabModels.length === 0
                      ? pick(NEW_BOT_COPY.modelDefault)
                      : pick(NEW_BOT_COPY.modelEmpty)}
                  </div>
                ) : (
                  filteredModels.map((item) => {
                    const selected = engine === engineTab && model === item.id;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        data-model-id={`${engineTab}:${item.id}`}
                        onClick={() => {
                          onSelectEngineModel(engineTab, item.id);
                          onPopoverOpenChange('engine', false);
                        }}
                        className="flex h-[31px] w-full shrink-0 items-center justify-between gap-2.5 rounded-[6px] px-2.5 text-left text-[12.5px] text-foreground transition-colors duration-[90ms] outline-none focus-visible:bg-accent pointer-hover:bg-accent"
                      >
                        <span
                          className={cn(
                            'min-w-0 truncate',
                            selected ? 'font-medium' : 'font-normal',
                          )}
                        >
                          {item.id}
                        </span>
                        {selected && (
                          <Check
                            aria-hidden="true"
                            className="size-3.5 shrink-0 text-foreground"
                          />
                        )}
                      </button>
                    );
                  })
                )}
              </div>

              <div role="separator" className="mx-1 my-1 h-px bg-border/75" />

              <div
                onClick={() => {
                  onToggleFast(!fast);
                }}
                className="flex h-[31px] cursor-pointer items-center justify-between gap-2.5 rounded-[6px] px-2.5 transition-colors duration-[90ms] pointer-hover:bg-accent"
              >
                <span className="text-[12.5px] font-medium text-foreground">
                  {pick(NEW_BOT_COPY.fastMode)}
                </span>
                <Switch
                  checked={fast}
                  onCheckedChange={onToggleFast}
                  onClick={(event) => {
                    event.stopPropagation();
                  }}
                  aria-label={pick(NEW_BOT_COPY.fastMode)}
                />
              </div>
            </PopoverContent>
          </Popover>
        </div>
      </div>

      {/* Row 2: 思考强度（1 步直点分段器） + 执行权限（纯单行下拉） */}
      <div className="flex min-h-[44px] items-center justify-between gap-4 border-b border-border/75 py-1.5">
        <div className="flex min-w-0 items-center gap-3">
          <span className="w-[66px] shrink-0 text-xs font-medium whitespace-nowrap text-muted-foreground select-none">
            {pick(NEW_BOT_COPY.keyEffort)}
          </span>
          <div
            role="radiogroup"
            aria-label={pick(NEW_BOT_COPY.keyEffort)}
            data-testid="new-bot-effort-segmented"
            className="inline-flex h-[30px] items-center gap-0.5 rounded-[7px] border border-border/75 bg-muted p-0.5"
          >
            {NEW_BOT_EFFORT_OPTIONS.map((opt) => {
              const active = activeEffort === opt.id;
              return (
                <button
                  key={opt.id}
                  type="button"
                  role="radio"
                  aria-checked={active}
                  data-effort-id={opt.id}
                  onClick={() => {
                    onSelectEffort(opt.id);
                  }}
                  className={cn(
                    'h-6 min-w-[42px] cursor-pointer rounded-[5px] px-2 text-xs font-medium whitespace-nowrap transition-[color,background-color] duration-[90ms] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                    active
                      ? 'bg-popover text-foreground shadow-xs ring-1 ring-foreground/[0.06] dark:bg-accent'
                      : 'text-muted-foreground pointer-hover:text-foreground',
                  )}
                >
                  {pick(opt.label)}
                </button>
              );
            })}
          </div>
        </div>

        <div className="flex min-w-0 items-center gap-3">
          <span className="shrink-0 text-xs font-medium whitespace-nowrap text-muted-foreground select-none">
            {pick(NEW_BOT_COPY.keyPerm)}
          </span>
          <Popover
            open={permPopoverOpen}
            onOpenChange={(next) => {
              onPopoverOpenChange('perm', next);
            }}
          >
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="new-bot-perm-trigger"
                aria-haspopup="listbox"
                aria-expanded={permPopoverOpen}
                className={cn(
                  'inline-flex h-[30px] items-center gap-[7px] rounded-[7px] border border-border bg-popover px-2.5 text-[12.5px] font-medium whitespace-nowrap text-foreground transition-[background-color,border-color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.98] pointer-hover:border-foreground/20 pointer-hover:bg-accent/60',
                  permPopoverOpen && 'border-foreground/20 bg-accent/80',
                )}
              >
                <Shield
                  aria-hidden="true"
                  className="size-[13px] shrink-0 text-muted-foreground"
                />
                <span>
                  {activePermOption ? pick(activePermOption.label) : ''}
                </span>
                <ChevronDown
                  aria-hidden="true"
                  className="size-3 shrink-0 text-muted-foreground opacity-80"
                />
              </button>
            </PopoverTrigger>
            <PopoverContent
              align="end"
              sideOffset={6}
              data-testid="new-bot-perm-popover"
              className={cn(POPOVER_CONTENT_CLASS, 'w-[174px]')}
            >
              <div
                role="listbox"
                aria-label={pick(NEW_BOT_COPY.keyPerm)}
                className="flex flex-col gap-0.5"
              >
                {NEW_BOT_PERM_OPTIONS.map((opt) => {
                  const selected = perm === opt.id;
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      role="option"
                      aria-selected={selected}
                      data-perm-id={opt.id}
                      onClick={() => {
                        onSelectPerm(opt.id);
                        onPopoverOpenChange('perm', false);
                      }}
                      className="flex h-[31px] w-full items-center justify-between gap-2.5 rounded-[6px] px-2.5 text-left text-[12.5px] text-foreground transition-colors duration-[90ms] outline-none focus-visible:bg-accent pointer-hover:bg-accent"
                    >
                      <span
                        className={selected ? 'font-medium' : 'font-normal'}
                      >
                        {pick(opt.label)}
                      </span>
                      {selected && (
                        <Check
                          aria-hidden="true"
                          className="size-3.5 shrink-0 text-foreground"
                        />
                      )}
                    </button>
                  );
                })}
              </div>
            </PopoverContent>
          </Popover>
        </div>
      </div>

      {/* Row 3: 能力范围（关联项目 / 工具 · N/3 / 连接器 · N） */}
      <div className="flex min-h-[44px] items-center gap-3 pt-1.5">
        <span className="w-[66px] shrink-0 text-xs font-medium whitespace-nowrap text-muted-foreground select-none">
          {pick(NEW_BOT_COPY.keyScope)}
        </span>
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
          {/* Projects */}
          <Popover
            open={projectsPopoverOpen}
            onOpenChange={(next) => {
              onPopoverOpenChange('projects', next);
            }}
          >
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="new-bot-projects-trigger"
                aria-expanded={projectsPopoverOpen}
                className={cn(
                  'inline-flex h-[29px] items-center gap-1.5 rounded-[7px] border border-border px-[9px] text-xs font-medium whitespace-nowrap transition-[background-color,border-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.975]',
                  projectIds.length > 0 || projectsPopoverOpen
                    ? 'border-foreground/20 bg-accent/80 text-foreground'
                    : 'bg-transparent text-muted-foreground pointer-hover:bg-accent/60 pointer-hover:text-foreground',
                )}
              >
                <Folder aria-hidden="true" className="size-[12.5px] shrink-0" />
                {projectIds.length === 0 ? (
                  <span>{pick(NEW_BOT_COPY.projects)}</span>
                ) : (
                  <>
                    <span className="font-mono text-[11.5px]">
                      {firstProjectLabel}
                    </span>
                    {projectIds.length > 1 && (
                      <span className="text-[11px] text-foreground/70 tabular-nums">
                        +{projectIds.length - 1}
                      </span>
                    )}
                  </>
                )}
              </button>
            </PopoverTrigger>
            <PopoverContent
              align="start"
              sideOffset={6}
              data-testid="new-bot-projects-popover"
              className={cn(POPOVER_CONTENT_CLASS, 'w-[204px]')}
            >
              <div className="flex max-h-[200px] flex-col gap-0.5 overflow-y-auto">
                {projects.length === 0 ? (
                  <div className="px-2.5 py-2 text-xs text-muted-foreground">
                    {pick(NEW_BOT_COPY.noProjects)}
                  </div>
                ) : (
                  projects.map((project) => {
                    const checked = projectIds.includes(project.id);
                    return (
                      <button
                        key={project.id}
                        type="button"
                        role="checkbox"
                        aria-checked={checked}
                        onClick={() => {
                          onToggleProject(project.id);
                        }}
                        className="flex h-[31px] w-full shrink-0 items-center justify-between gap-2.5 rounded-[6px] px-2.5 text-left text-[12.5px] text-foreground transition-colors duration-[90ms] outline-none focus-visible:bg-accent pointer-hover:bg-accent"
                      >
                        <span className="min-w-0 truncate font-mono text-[11.5px]">
                          {project.name}
                        </span>
                        <span
                          aria-hidden="true"
                          className={cn(
                            'grid size-[15px] shrink-0 place-items-center rounded-[4px] border transition-colors duration-[110ms]',
                            checked
                              ? 'border-primary bg-primary text-primary-foreground'
                              : 'border-foreground/25 bg-transparent',
                          )}
                        >
                          {checked && (
                            <Check className="size-2.5 stroke-[2.8]" />
                          )}
                        </span>
                      </button>
                    );
                  })
                )}
              </div>
            </PopoverContent>
          </Popover>

          {/* Tools */}
          <Popover
            open={toolsPopoverOpen}
            onOpenChange={(next) => {
              onPopoverOpenChange('tools', next);
            }}
          >
            <PopoverTrigger asChild>
              <button
                type="button"
                data-testid="new-bot-tools-trigger"
                aria-expanded={toolsPopoverOpen}
                className={cn(
                  'inline-flex h-[29px] items-center gap-1.5 rounded-[7px] border border-border px-[9px] text-xs font-medium whitespace-nowrap transition-[background-color,border-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.975]',
                  toolCount > 0 || toolsPopoverOpen
                    ? 'border-foreground/20 bg-accent/80 text-foreground'
                    : 'bg-transparent text-muted-foreground pointer-hover:bg-accent/60 pointer-hover:text-foreground',
                )}
              >
                <Wrench aria-hidden="true" className="size-[12.5px] shrink-0" />
                <span>{pick(NEW_BOT_COPY.tools)}</span>
                {toolCount > 0 && (
                  <span className="text-[11px] text-foreground/70 tabular-nums">
                    · {toolCount}/3
                  </span>
                )}
              </button>
            </PopoverTrigger>
            <PopoverContent
              align="start"
              sideOffset={6}
              data-testid="new-bot-tools-popover"
              className={cn(POPOVER_CONTENT_CLASS, 'w-[222px]')}
            >
              <div className="flex flex-col gap-0.5">
                {isAgy ? (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <div
                        data-testid="new-bot-tool-web-agy-locked"
                        title={agyTip}
                        className="flex h-[34px] cursor-default items-center justify-between gap-2.5 rounded-[6px] px-2.5"
                      >
                        <span className="inline-flex min-w-0 items-center gap-2 text-[12.5px] font-medium text-foreground">
                          <Globe
                            aria-hidden="true"
                            className="size-[13.5px] shrink-0 text-muted-foreground"
                          />
                          <span>{pick(NEW_BOT_COPY.toolWeb)}</span>
                        </span>
                        <span className="inline-flex shrink-0 items-center gap-1.5">
                          <Lock
                            aria-label={agyTip}
                            className="size-3 text-muted-foreground opacity-80"
                          />
                          <Switch
                            checked={true}
                            disabled={true}
                            aria-label={pick(NEW_BOT_COPY.toolWeb)}
                          />
                        </span>
                      </div>
                    </TooltipTrigger>
                    <TooltipContent side="right" sideOffset={8}>
                      {agyTip}
                    </TooltipContent>
                  </Tooltip>
                ) : (
                  <div
                    onClick={() => {
                      onToggleTool('web');
                    }}
                    className="flex h-[34px] cursor-pointer items-center justify-between gap-2.5 rounded-[6px] px-2.5 transition-colors duration-[90ms] pointer-hover:bg-accent"
                  >
                    <span className="inline-flex min-w-0 items-center gap-2 text-[12.5px] font-medium text-foreground">
                      <Globe
                        aria-hidden="true"
                        className="size-[13.5px] shrink-0 text-muted-foreground"
                      />
                      <span>{pick(NEW_BOT_COPY.toolWeb)}</span>
                    </span>
                    <Switch
                      checked={effectiveWeb}
                      onCheckedChange={() => {
                        onToggleTool('web');
                      }}
                      onClick={(event) => {
                        event.stopPropagation();
                      }}
                      aria-label={pick(NEW_BOT_COPY.toolWeb)}
                    />
                  </div>
                )}

                <div
                  onClick={() => {
                    onToggleTool('browser');
                  }}
                  className="flex h-[34px] cursor-pointer items-center justify-between gap-2.5 rounded-[6px] px-2.5 transition-colors duration-[90ms] pointer-hover:bg-accent"
                >
                  <span className="inline-flex min-w-0 items-center gap-2 text-[12.5px] font-medium text-foreground">
                    <PanelTop
                      aria-hidden="true"
                      className="size-[13.5px] shrink-0 text-muted-foreground"
                    />
                    <span>{pick(NEW_BOT_COPY.toolBrowser)}</span>
                  </span>
                  <Switch
                    checked={tools.browser}
                    onCheckedChange={() => {
                      onToggleTool('browser');
                    }}
                    onClick={(event) => {
                      event.stopPropagation();
                    }}
                    aria-label={pick(NEW_BOT_COPY.toolBrowser)}
                  />
                </div>

                <div
                  onClick={() => {
                    onToggleTool('terminal');
                  }}
                  className="flex h-[34px] cursor-pointer items-center justify-between gap-2.5 rounded-[6px] px-2.5 transition-colors duration-[90ms] pointer-hover:bg-accent"
                >
                  <span className="inline-flex min-w-0 items-center gap-2 text-[12.5px] font-medium text-foreground">
                    <Terminal
                      aria-hidden="true"
                      className="size-[13.5px] shrink-0 text-muted-foreground"
                    />
                    <span>{pick(NEW_BOT_COPY.toolTerminal)}</span>
                  </span>
                  <Switch
                    checked={tools.terminal}
                    onCheckedChange={() => {
                      onToggleTool('terminal');
                    }}
                    onClick={(event) => {
                      event.stopPropagation();
                    }}
                    aria-label={pick(NEW_BOT_COPY.toolTerminal)}
                  />
                </div>
              </div>
            </PopoverContent>
          </Popover>

          {/* Connectors (hidden when none available, per v2.1 spec §1.2) */}
          {connectors.length > 0 && (
            <Popover
              open={connectorsPopoverOpen}
              onOpenChange={(next) => {
                onPopoverOpenChange('connectors', next);
              }}
            >
              <PopoverTrigger asChild>
                <button
                  type="button"
                  data-testid="new-bot-connectors-trigger"
                  aria-expanded={connectorsPopoverOpen}
                  className={cn(
                    'inline-flex h-[29px] items-center gap-1.5 rounded-[7px] border border-border px-[9px] text-xs font-medium whitespace-nowrap transition-[background-color,border-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.975]',
                    connectorIds.length > 0 || connectorsPopoverOpen
                      ? 'border-foreground/20 bg-accent/80 text-foreground'
                      : 'bg-transparent text-muted-foreground pointer-hover:bg-accent/60 pointer-hover:text-foreground',
                  )}
                >
                  <Plug aria-hidden="true" className="size-[12.5px] shrink-0" />
                  <span>{pick(NEW_BOT_COPY.connectors)}</span>
                  {connectorIds.length > 0 && (
                    <span className="text-[11px] text-foreground/70 tabular-nums">
                      · {connectorIds.length}
                    </span>
                  )}
                </button>
              </PopoverTrigger>
              <PopoverContent
                align="start"
                sideOffset={6}
                data-testid="new-bot-connectors-popover"
                className={cn(POPOVER_CONTENT_CLASS, 'w-[184px]')}
              >
                <div className="flex max-h-[200px] flex-col gap-0.5 overflow-y-auto">
                  {connectors.map((connector) => {
                    const checked = connectorIds.includes(connector.id);
                    const connected =
                      connector.connection_state === 'connected';
                    return (
                      <button
                        key={connector.id}
                        type="button"
                        role="checkbox"
                        aria-checked={checked}
                        onClick={() => {
                          onToggleConnector(connector.id);
                        }}
                        className="flex h-[31px] w-full shrink-0 items-center justify-between gap-2.5 rounded-[6px] px-2.5 text-left text-[12.5px] text-foreground transition-colors duration-[90ms] outline-none focus-visible:bg-accent pointer-hover:bg-accent"
                      >
                        <span className="inline-flex min-w-0 items-center gap-2">
                          <span
                            aria-hidden="true"
                            className={cn(
                              'size-1.5 shrink-0 rounded-full',
                              connected
                                ? 'bg-success'
                                : 'bg-muted-foreground/50',
                            )}
                          />
                          <span className="truncate">{connector.name}</span>
                        </span>
                        <span
                          aria-hidden="true"
                          className={cn(
                            'grid size-[15px] shrink-0 place-items-center rounded-[4px] border transition-colors duration-[110ms]',
                            checked
                              ? 'border-primary bg-primary text-primary-foreground'
                              : 'border-foreground/25 bg-transparent',
                          )}
                        >
                          {checked && (
                            <Check className="size-2.5 stroke-[2.8]" />
                          )}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </PopoverContent>
            </Popover>
          )}
        </div>
      </div>
    </div>
  );
}
