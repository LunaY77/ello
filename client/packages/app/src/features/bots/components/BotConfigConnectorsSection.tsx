import { ArrowUpRight, Check, Search } from 'lucide-react';
import { useMemo, useState } from 'react';

import { filterSkills, filterSupportedConnectors } from './bot-config-helpers';
import type {
  BotConfigConnectorItem,
  BotConfigSkillItem,
  BotConfigSkillSource,
  BotConfigSkillSourceFilter,
} from './bot-config-types';
import { BotConfigBrandIcon } from './BotConfigBrandIcons';

import { useRedesignI18n } from '@/components/layouts/redesign';
import { cn } from '@/utils/cn';

const SKILL_SOURCE_FILTERS: readonly {
  readonly id: BotConfigSkillSourceFilter;
  readonly label: { readonly zh: string; readonly en: string };
}[] = [
  { id: 'all', label: { zh: '全部', en: 'All' } },
  { id: 'project', label: { zh: '项目', en: 'Project' } },
  { id: 'personal', label: { zh: '个人', en: 'Personal' } },
  { id: 'builtin', label: { zh: '内置', en: 'Built-in' } },
];

export interface BotConfigConnectorsSectionProps {
  readonly connectors: readonly BotConfigConnectorItem[];
  readonly skills: readonly BotConfigSkillItem[];
  readonly savedVisible?: boolean;
  readonly onToggleConnectorAcl?: (
    connectorId: string,
    allowed: boolean,
  ) => void;
  readonly onOpenGlobalConnectors?: () => void;
  readonly onToggleSkill?: (skillId: string, enabled: boolean) => void;
}

/**
 * 4. `连接器与技能`（Connectors & Skills）单栏极简清单（`max-w-[680px]`）：
 * - 连接器授权严格仅实现 `GitHub` 与 `飞书 (Feishu)` 两项（零 Slack / Telegram / QQ / Webhook / 假 MCP 开关）；
 * - 装配技能支持 `全部 | 项目 | 个人 | 内置` 来源过滤 + 实时搜索 + 逐项开关，从容容纳数十个 Skill。
 */
export function BotConfigConnectorsSection({
  connectors,
  skills,
  savedVisible = false,
  onToggleConnectorAcl,
  onOpenGlobalConnectors,
  onToggleSkill,
}: BotConfigConnectorsSectionProps) {
  const { pick } = useRedesignI18n();
  const [sourceFilter, setSourceFilter] =
    useState<BotConfigSkillSourceFilter>('all');
  const [skillQuery, setSkillQuery] = useState('');

  // 防御性白名单过滤：确保视图中永远仅渲染 GitHub 与飞书两类受支持连接器
  const supportedConnectors = useMemo(
    () => filterSupportedConnectors(connectors),
    [connectors],
  );
  const connectorCountByKind = useMemo(() => {
    const counts = new Map<string, number>();
    for (const conn of supportedConnectors) {
      counts.set(conn.kind, (counts.get(conn.kind) ?? 0) + 1);
    }
    return counts;
  }, [supportedConnectors]);
  const allowedConnectorsCount = supportedConnectors.filter(
    (c) => c.allowed && c.connectionState === 'connected',
  ).length;

  const enabledSkillsCount = skills.filter((s) => s.enabled).length;
  const visibleSkills = useMemo(
    () => filterSkills(skills, sourceFilter, skillQuery),
    [skills, sourceFilter, skillQuery],
  );

  const formatSkillSource = (source: BotConfigSkillSource): string => {
    switch (source) {
      case 'project':
        return pick({ zh: '项目', en: 'Project' });
      case 'personal':
        return pick({ zh: '个人', en: 'Personal' });
      case 'plugin':
        return pick({ zh: '插件', en: 'Plugin' });
      case 'bot':
        return pick({ zh: '专属', en: 'Bot' });
      default:
        return pick({ zh: '内置', en: 'Built-in' });
    }
  };

  return (
    <div
      data-testid="bot-config-section-connectors"
      className="min-h-0 flex-1 overflow-y-auto px-5 pt-5 pb-10 @[840px]:px-9 @[840px]:pt-8 @[840px]:pb-14"
    >
      <div className="mx-auto w-full max-w-[680px]">
        <div className="flex items-center justify-between gap-3 border-b border-border-subtle pb-[18px]">
          <h1 className="text-lg font-semibold tracking-[-0.02em] text-foreground">
            {pick({ zh: '连接器与技能', en: 'Connectors & Skills' })}
          </h1>
          <span
            aria-live="polite"
            className={cn(
              'inline-flex items-center gap-1.5 text-2xs font-medium text-success transition-[opacity] duration-[160ms] ease-[var(--ease-out)]',
              savedVisible ? 'opacity-100' : 'opacity-0',
            )}
          >
            <Check aria-hidden="true" className="size-3.5 stroke-[2.2]" />
            <span>{pick({ zh: '已保存', en: 'Saved' })}</span>
          </span>
        </div>

        {/* 分区 1：连接器授权（严格仅 GitHub + 飞书） */}
        <div className="flex items-center justify-between gap-3 border-b border-border-subtle pt-[22px] pb-2.5">
          <div className="inline-flex items-center gap-2 text-sm font-semibold text-foreground">
            <span>{pick({ zh: '连接器授权', en: 'Connector Access' })}</span>
            <span
              data-testid="connectors-count-stat"
              className="font-mono text-2xs font-medium text-muted-foreground"
            >
              {allowedConnectorsCount} / {supportedConnectors.length}
            </span>
          </div>
          <button
            type="button"
            data-testid="open-global-connectors-btn"
            onClick={onOpenGlobalConnectors}
            className="ello-press inline-flex cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] px-[7px] py-[3px] text-xs font-medium whitespace-nowrap text-muted-foreground transition-[background-color,color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05] pointer-hover:hover:text-foreground"
          >
            <span>{pick({ zh: '全局连接器', en: 'Global connectors' })}</span>
            <ArrowUpRight aria-hidden="true" className="size-3" />
          </button>
        </div>

        <div data-testid="connectors-list">
          {supportedConnectors.length === 0 ? (
            <div className="py-6 text-center text-xs text-muted-foreground">
              {pick({
                zh: '暂未配置 GitHub 或飞书连接器',
                en: 'No GitHub or Feishu connectors configured',
              })}
            </div>
          ) : (
            supportedConnectors.map((conn) => {
              const isConnected = conn.connectionState === 'connected';
              const connName = pick(conn.name);
              const transport = pick(conn.transportSummary);
              const isChecked = isConnected && conn.allowed;
              // 多飞书实例时在 data-testid 上携带连接器 ID 唯一化，单实例保持简洁稳定键
              const hasMultipleOfKind =
                (connectorCountByKind.get(conn.kind) ?? 0) > 1;
              const rowTestId = hasMultipleOfKind
                ? `connector-row-${conn.kind}-${conn.id}`
                : `connector-row-${conn.kind}`;
              const switchTestId = hasMultipleOfKind
                ? `connector-switch-${conn.kind}-${conn.id}`
                : `connector-switch-${conn.kind}`;

              return (
                <div
                  key={conn.id}
                  data-testid={rowTestId}
                  data-connector-id={conn.id}
                  className="flex min-h-[52px] flex-wrap items-center justify-between gap-3 border-b border-border-subtle py-2"
                >
                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                    <span
                      className={cn(
                        'inline-grid size-7 shrink-0 place-items-center rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset text-foreground',
                        !isConnected && 'opacity-60',
                      )}
                    >
                      <BotConfigBrandIcon kind={conn.kind} size={16} />
                    </span>
                    <span className="text-sm font-medium whitespace-nowrap text-foreground">
                      {connName}
                    </span>
                    <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
                      {transport}
                    </span>
                  </div>

                  <div className="flex shrink-0 items-center gap-3.5">
                    <span className="inline-flex items-center gap-1.5 font-mono text-2xs font-medium whitespace-nowrap text-muted-foreground">
                      <span
                        aria-hidden="true"
                        className={cn(
                          'size-1.5 shrink-0 rounded-full',
                          isConnected
                            ? 'bg-success'
                            : 'border border-muted-foreground bg-transparent',
                        )}
                      />
                      <span>
                        {isConnected
                          ? pick({ zh: '已连接', en: 'Connected' })
                          : pick({ zh: '未连接', en: 'Disconnected' })}
                      </span>
                    </span>
                    <button
                      type="button"
                      role="switch"
                      data-testid={switchTestId}
                      aria-checked={isChecked}
                      aria-label={connName}
                      disabled={!isConnected}
                      onClick={() => {
                        if (!isConnected) return;
                        onToggleConnectorAcl?.(conn.id, !conn.allowed);
                      }}
                      className={cn(
                        'relative h-5 w-9 shrink-0 rounded-full transition-[background-color] duration-[160ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        isConnected
                          ? 'cursor-pointer'
                          : 'cursor-not-allowed opacity-38',
                        isChecked
                          ? 'bg-foreground'
                          : 'bg-[color-mix(in_srgb,var(--foreground)_16%,var(--paper))]',
                      )}
                    >
                      <span
                        className={cn(
                          'pointer-events-none absolute top-0.5 left-0.5 block size-4 rounded-full bg-paper shadow-[var(--shadow-sm)] transition-[transform] duration-[160ms] ease-[var(--ease-out)]',
                          isChecked && 'translate-x-4',
                        )}
                      />
                    </button>
                  </div>
                </div>
              );
            })
          )}
        </div>

        {/* 分区 2：装配技能（来源过滤 + 实时搜索 + 逐项开关） */}
        <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-border-subtle pt-7 pb-2.5">
          <div className="inline-flex items-center gap-2 text-sm font-semibold text-foreground">
            <span>{pick({ zh: '装配技能', en: 'Enabled Skills' })}</span>
            <span
              data-testid="skills-count-stat"
              className="font-mono text-2xs font-medium text-muted-foreground"
            >
              {enabledSkillsCount} / {skills.length}
            </span>
          </div>

          <div className="flex max-w-full flex-wrap items-center gap-2">
            <div
              role="radiogroup"
              aria-label={pick({
                zh: '按技能来源筛选',
                en: 'Filter skills by source',
              })}
              className="inline-flex items-center gap-0.5 rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset p-[2px]"
            >
              {SKILL_SOURCE_FILTERS.map((opt) => {
                const selected = sourceFilter === opt.id;
                return (
                  <button
                    key={opt.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    data-testid={`skill-source-${opt.id}`}
                    onClick={() => {
                      setSourceFilter(opt.id);
                    }}
                    className={cn(
                      'ello-press inline-flex h-[22px] cursor-pointer items-center rounded-[var(--radius-xs)] px-2 text-2xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      selected
                        ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                        : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                    )}
                  >
                    {pick(opt.label)}
                  </button>
                );
              })}
            </div>

            <div className="flex h-7 w-[168px] max-w-full items-center gap-1.5 rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset px-2 text-muted-foreground focus-within:border-ring focus-within:bg-paper">
              <Search aria-hidden="true" className="size-3 shrink-0" />
              <input
                type="text"
                data-testid="skill-search-input"
                value={skillQuery}
                onChange={(event) => {
                  setSkillQuery(event.target.value);
                }}
                placeholder={pick({ zh: '搜索技能…', en: 'Search skills…' })}
                aria-label={pick({ zh: '搜索技能', en: 'Search skills' })}
                className="min-w-0 flex-1 border-0 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
              />
            </div>
          </div>
        </div>

        <div data-testid="skills-list">
          {visibleSkills.length === 0 ? (
            <div className="py-8 text-center text-xs text-muted-foreground">
              {pick({ zh: '没有匹配的技能', en: 'No matching skills' })}
            </div>
          ) : (
            visibleSkills.map((skill) => (
              <div
                key={skill.id}
                data-testid={`skill-row-${skill.name}`}
                className="flex min-h-[44px] items-center justify-between gap-3 border-b border-border-subtle py-1.5"
              >
                <div className="flex min-w-0 flex-1 items-center gap-2">
                  <span className="truncate font-mono text-xs font-medium text-foreground">
                    {skill.name}
                  </span>
                  <span className="hidden truncate font-mono text-2xs text-muted-foreground sm:inline">
                    {skill.slashCommand}
                  </span>
                </div>

                <div className="flex shrink-0 items-center gap-3">
                  <span className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-[7px] text-2xs font-medium whitespace-nowrap text-muted-foreground">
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
            ))
          )}
        </div>
      </div>
    </div>
  );
}
