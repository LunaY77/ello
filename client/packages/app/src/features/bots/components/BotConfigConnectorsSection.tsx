import { ArrowUpRight, Check } from 'lucide-react';
import { useMemo } from 'react';

import { filterSupportedConnectors } from './bot-config-helpers';
import type {
  BotConfigConnectorItem,
  BotConfigSkillItem,
} from './bot-config-types';
import { BotConfigBrandIcon } from './BotConfigBrandIcons';
import { BotConfigSkillsPanel } from './BotConfigSkillsPanel';

import { useChromeI18n } from '@/components/layouts/chrome';
import { cn } from '@/utils/cn';

export interface BotConfigConnectorsSectionProps {
  readonly connectors: readonly BotConfigConnectorItem[];
  readonly skills: readonly BotConfigSkillItem[];
  readonly hideSkills?: boolean;
  readonly savedVisible?: boolean;
  readonly embedded?: boolean;
  readonly sectionId?: string;
  readonly onToggleConnectorAcl?: (
    connectorId: string,
    allowed: boolean,
  ) => void;
  readonly onOpenGlobalConnectors?: () => void;
  readonly onToggleSkill?: (skillId: string, enabled: boolean) => void;
}

/**
 * 连接器授权与技能装配分区（单栏 `max-w-[680px]`）：
 * - 连接器授权严格仅实现 `GitHub` 与 `飞书 (Feishu)` 两项；
 * - 装配技能内嵌 `BotConfigSkillsPanel`（已启用置顶展开 + 全局技能库按来源默认折叠 + 实时搜索）。
 */
export function BotConfigConnectorsSection({
  connectors,
  skills,
  hideSkills = false,
  savedVisible = false,
  embedded = false,
  sectionId,
  onToggleConnectorAcl,
  onOpenGlobalConnectors,
  onToggleSkill,
}: BotConfigConnectorsSectionProps) {
  const { pick } = useChromeI18n();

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

  const sectionHeading = hideSkills
    ? pick({ zh: '连接器绑定', en: 'Connector Bindings' })
    : pick({ zh: '连接器与技能', en: 'Connectors & Skills' });

  return (
    <div
      id={sectionId}
      data-testid="bot-config-section-connectors"
      className={
        embedded
          ? 'scroll-mt-14 pt-8 pb-4'
          : 'min-h-0 flex-1 overflow-y-auto px-5 pt-5 pb-10 @[840px]:px-9 @[840px]:pt-8 @[840px]:pb-14'
      }
    >
      <div className={embedded ? 'w-full' : 'mx-auto w-full max-w-[680px]'}>
        <div
          className={cn(
            'flex items-center justify-between gap-3 border-b border-border-subtle',
            embedded ? 'pb-3' : 'pb-[18px]',
          )}
        >
          {embedded ? (
            <h2 className="text-base font-semibold tracking-[-0.015em] text-foreground">
              {sectionHeading}
            </h2>
          ) : (
            <h1 className="text-lg font-semibold tracking-[-0.02em] text-foreground">
              {sectionHeading}
            </h1>
          )}
          {embedded ? null : (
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
          )}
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
                  className="flex min-h-[44px] items-center justify-between gap-3 border-b border-border-subtle py-1.5"
                >
                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                    <span
                      className={cn(
                        'inline-grid size-6 shrink-0 place-items-center rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset text-foreground',
                        !isConnected && 'opacity-60',
                      )}
                    >
                      <BotConfigBrandIcon kind={conn.kind} size={14} />
                    </span>
                    <span className="truncate text-sm font-medium text-foreground">
                      {connName}
                    </span>
                  </div>

                  <div className="flex shrink-0 items-center gap-3">
                    {!isConnected ? (
                      <span className="text-2xs font-medium whitespace-nowrap text-muted-foreground">
                        {pick({ zh: '未连接', en: 'Disconnected' })}
                      </span>
                    ) : null}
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

        {/* 分区 2：装配技能（按需内嵌展示） */}
        {!hideSkills ? (
          <BotConfigSkillsPanel
            embedded
            skills={skills}
            onToggleSkill={onToggleSkill}
          />
        ) : null}
      </div>
    </div>
  );
}
