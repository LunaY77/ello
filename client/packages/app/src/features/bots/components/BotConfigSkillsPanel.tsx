import { ChevronRight, Search, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import { groupBotSkills } from './bot-config-helpers';
import type {
  BotConfigSkillGroupId,
  BotConfigSkillItem,
  BotConfigSkillSource,
} from './bot-config-types';

import { useChromeI18n } from '@/components/layouts/chrome';
import { cn } from '@/utils/cn';

const SKILL_GROUP_LABELS: Readonly<
  Record<BotConfigSkillGroupId, { readonly zh: string; readonly en: string }>
> = {
  builtin: { zh: '官方内建', en: 'Built-in' },
  workspace: { zh: '工作区', en: 'Workspace' },
  personal: { zh: '个人', en: 'Personal' },
  plugin: { zh: '插件', en: 'Plugins' },
  bot: { zh: '专属', en: 'Bot' },
};

export interface BotConfigSkillsPanelProps {
  readonly skills: readonly BotConfigSkillItem[];
  readonly embedded?: boolean;
  readonly onToggleSkill?: (skillId: string, enabled: boolean) => void;
  readonly className?: string;
}

/**
 * Bot 技能装配面板（面向 40+ 技能降噪）：
 * - 顶部实时搜索框支持按名称与斜杠指令即时筛选；
 * - 「已启用技能」固定置顶且默认展开，一眼掌握当前生效能力；
 * - 「全局可用技能库」按来源（官方内建 / 工作区 / 个人）分组并默认折叠，搜索时自动展开命中分组。
 */
export function BotConfigSkillsPanel({
  skills,
  embedded = false,
  onToggleSkill,
  className,
}: BotConfigSkillsPanelProps) {
  const { pick } = useChromeI18n();
  const [skillQuery, setSkillQuery] = useState('');
  const [expandedGroups, setExpandedGroups] = useState<
    ReadonlySet<BotConfigSkillGroupId>
  >(() => new Set());

  const grouped = useMemo(
    () => groupBotSkills(skills, skillQuery),
    [skills, skillQuery],
  );
  const isSearching = skillQuery.trim().length > 0;

  const toggleGroup = (groupId: BotConfigSkillGroupId) => {
    if (isSearching) return;
    setExpandedGroups((prev) => {
      const next = new Set(prev);
      if (next.has(groupId)) {
        next.delete(groupId);
      } else {
        next.add(groupId);
      }
      return next;
    });
  };

  const formatSkillSource = (source: BotConfigSkillSource): string => {
    switch (source) {
      case 'project':
        return pick({ zh: '工作区', en: 'Workspace' });
      case 'personal':
        return pick({ zh: '个人', en: 'Personal' });
      case 'plugin':
        return pick({ zh: '插件', en: 'Plugin' });
      case 'bot':
        return pick({ zh: '专属', en: 'Bot' });
      default:
        return pick({ zh: '官方内建', en: 'Built-in' });
    }
  };

  const renderSkillRow = (skill: BotConfigSkillItem) => (
    <div
      key={skill.id}
      data-testid={`skill-row-${skill.name}`}
      className="flex min-h-[40px] items-center justify-between gap-3 rounded-[var(--radius-sm)] border border-border-subtle bg-paper px-3 py-1.5"
    >
      <div className="flex min-w-0 flex-1 items-center gap-2">
        <span
          title={skill.name}
          className="truncate font-mono text-xs font-medium text-foreground"
        >
          {skill.name}
        </span>
        {skill.slashCommand ? (
          <span className="hidden truncate font-mono text-2xs text-muted-foreground sm:inline">
            {skill.slashCommand}
          </span>
        ) : null}
      </div>

      <div className="flex shrink-0 items-center gap-2.5">
        <span className="inline-flex h-5 items-center rounded-[var(--radius-sm)] border border-border-subtle bg-paper-inset px-1.5 text-2xs font-medium whitespace-nowrap text-muted-foreground">
          {formatSkillSource(skill.source)}
        </span>
        <button
          type="button"
          role="switch"
          data-testid={`skill-switch-${skill.name}`}
          aria-checked={skill.enabled}
          aria-label={skill.name}
          onClick={() => {
            onToggleSkill?.(skill.id, !skill.enabled);
          }}
          className={cn(
            'relative h-5 w-9 shrink-0 cursor-pointer rounded-full transition-[background-color] duration-[160ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
            skill.enabled
              ? 'bg-foreground'
              : 'bg-[color-mix(in_srgb,var(--foreground)_16%,var(--paper))]',
          )}
        >
          <span
            className={cn(
              'pointer-events-none absolute top-0.5 left-0.5 block size-4 rounded-full bg-paper shadow-[var(--shadow-sm)] transition-[transform] duration-[160ms] ease-[var(--ease-out)]',
              skill.enabled && 'translate-x-4',
            )}
          />
        </button>
      </div>
    </div>
  );

  const libraryMatchedCount = grouped.libraryGroups.reduce(
    (sum, bucket) => sum + bucket.items.length,
    0,
  );

  return (
    <section
      aria-label={pick({ zh: '技能装配', en: 'Skills' })}
      data-testid="bot-skills-panel"
      className={cn(
        embedded
          ? 'flex flex-col gap-3 pt-7'
          : 'flex min-h-0 flex-col gap-3 rounded-[var(--radius-md)] border border-border bg-card p-4',
        className,
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex items-center gap-2">
          <h2 className="text-sm font-semibold text-foreground">
            {pick({ zh: '技能装配', en: 'Skills' })}
          </h2>
          <span
            data-testid="skills-count-stat"
            className="font-mono text-2xs font-medium text-muted-foreground tabular-nums"
          >
            {pick({
              zh: `已启用 ${grouped.totalEnabledCount} / 共 ${grouped.totalCount}`,
              en: `${grouped.totalEnabledCount} enabled / ${grouped.totalCount} total`,
            })}
          </span>
        </div>
      </div>

      {/* 实时搜索过滤框 */}
      <div className="flex h-8 w-full items-center gap-2 rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-muted-foreground focus-within:border-ring">
        <Search aria-hidden="true" className="size-3.5 shrink-0" />
        <input
          type="text"
          data-testid="skill-search-input"
          value={skillQuery}
          onChange={(event) => {
            setSkillQuery(event.target.value);
          }}
          placeholder={pick({
            zh: `筛选 ${grouped.totalCount} 项技能…`,
            en: `Filter ${grouped.totalCount} skills…`,
          })}
          aria-label={pick({ zh: '搜索技能', en: 'Search skills' })}
          className="min-w-0 flex-1 border-0 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
        />
        {isSearching ? (
          <button
            type="button"
            data-testid="skill-search-clear"
            aria-label={pick({ zh: '清空搜索', en: 'Clear search' })}
            onClick={() => {
              setSkillQuery('');
            }}
            className="inline-flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground hover:bg-foreground/[0.06] hover:text-foreground"
          >
            <X aria-hidden="true" className="size-3" />
          </button>
        ) : null}
      </div>

      <div
        data-testid="skills-list"
        className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto"
      >
        {grouped.matchedCount === 0 ? (
          <div className="py-8 text-center text-xs text-muted-foreground">
            {pick({ zh: '没有匹配的技能', en: 'No matching skills' })}
          </div>
        ) : (
          <>
            {/* 分区 1：已启用技能（置顶默认展开） */}
            <div
              data-testid="skills-enabled-section"
              className="flex flex-col gap-1.5"
            >
              <div className="flex items-center justify-between text-2xs font-medium text-muted-foreground">
                <span>
                  {pick({
                    zh: `已启用技能 (${grouped.enabled.length})`,
                    en: `Enabled skills (${grouped.enabled.length})`,
                  })}
                </span>
              </div>
              {grouped.enabled.length === 0 ? (
                <div className="rounded-[var(--radius-sm)] border border-dashed border-border-subtle px-3 py-3 text-center text-2xs text-muted-foreground">
                  {pick({
                    zh: '暂未启用匹配技能，可从下方全局技能库开启',
                    en: 'No enabled skills match; enable one from the library below',
                  })}
                </div>
              ) : (
                <div className="flex flex-col gap-1.5">
                  {grouped.enabled.map(renderSkillRow)}
                </div>
              )}
            </div>

            {/* 分区 2：全局可用技能库（按来源分组默认折叠，点击或搜索展开） */}
            {libraryMatchedCount > 0 ? (
              <div
                data-testid="skills-library-section"
                className="flex flex-col gap-1.5"
              >
                <div className="flex items-center justify-between text-2xs font-medium text-muted-foreground">
                  <span>
                    {pick({
                      zh: `全局技能库 (${libraryMatchedCount})`,
                      en: `Global skill library (${libraryMatchedCount})`,
                    })}
                  </span>
                </div>
                <div className="flex flex-col gap-1.5">
                  {grouped.libraryGroups.map((bucket) => {
                    const expanded =
                      isSearching || expandedGroups.has(bucket.id);
                    return (
                      <div
                        key={bucket.id}
                        data-testid={`skill-group-${bucket.id}`}
                        className="overflow-hidden rounded-[var(--radius-sm)] border border-border-subtle bg-paper-inset/70"
                      >
                        <button
                          type="button"
                          data-testid={`skill-group-toggle-${bucket.id}`}
                          aria-expanded={expanded}
                          onClick={() => {
                            toggleGroup(bucket.id);
                          }}
                          className="ello-press flex h-9 w-full cursor-pointer items-center justify-between gap-2 px-3 text-left transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset pointer-hover:hover:bg-foreground/[0.04]"
                        >
                          <span className="inline-flex min-w-0 items-center gap-1.5 text-xs font-medium text-foreground">
                            <ChevronRight
                              aria-hidden="true"
                              className={cn(
                                'size-3.5 shrink-0 text-muted-foreground transition-transform duration-[140ms] ease-[var(--ease-out)]',
                                expanded && 'rotate-90',
                              )}
                            />
                            <span className="truncate">
                              {pick(SKILL_GROUP_LABELS[bucket.id])}
                            </span>
                          </span>
                          <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                            {pick({
                              zh: `${bucket.items.length} 项`,
                              en: `${bucket.items.length}`,
                            })}
                          </span>
                        </button>
                        {expanded ? (
                          <div
                            data-testid={`skill-group-items-${bucket.id}`}
                            className="flex flex-col gap-1.5 border-t border-border-subtle p-2"
                          >
                            {bucket.items.map(renderSkillRow)}
                          </div>
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              </div>
            ) : null}
          </>
        )}
      </div>
    </section>
  );
}
