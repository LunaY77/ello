import {
  Check,
  Cloud,
  FilePenLine,
  Folder,
  Hand,
  Laptop,
  Plus,
  ShieldAlert,
  X,
} from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { getPrimaryPermissionSelection } from './bot-config-helpers';
import type {
  BotConfigComputerTarget,
  BotConfigPrimaryPermissionMode,
  BotConfigProfile,
  BotConfigProfilePatch,
  BotConfigProjectAccessRole,
  BotConfigProjectItem,
  BotConfigWhoCanAsk,
} from './bot-config-types';

import { useChromeI18n } from '@/components/layouts/chrome';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { useGlobalKeydown } from '@/lib/shortcuts/use-global-keydown';
import { cn } from '@/utils/cn';

const POPOVER_SURFACE_CLASS =
  'bg-popover dark:bg-[color-mix(in_srgb,var(--foreground)_4.5%,var(--popover))] ring-1 ring-foreground/[0.09] dark:ring-foreground/[0.11] shadow-[var(--shadow-lg)]';

export interface BotConfigPermissionsSectionProps {
  readonly profile: BotConfigProfile;
  readonly projects: readonly BotConfigProjectItem[];
  readonly savedVisible?: boolean;
  readonly embedded?: boolean;
  readonly sectionId?: string;
  readonly onUpdateProfile: (patch: BotConfigProfilePatch) => void;
  readonly onToggleProjectGrant?: (projectId: string, linked: boolean) => void;
  readonly onChangeProjectAccessRole?: (
    projectId: string,
    role: BotConfigProjectAccessRole,
  ) => void;
}

/**
 * 3. `权限与工作区`（Permissions & Workspace）单栏表单（`max-w-[680px]`）：
 * - 3 档精致结构化权限单选卡（`每次询问 / ask`、`自动编辑 / accept_edits`、`完全放行 / full_access`），
 *   零灰色解释小字、零 `> 20px` 琥珀色大块铺底、不暴露布尔工具开关；
 * - 真实 `computer_target`、`who_can_ask` 与 `projects: BotProjectGrant[]`（`读写 | 只读` + 添加/移除目录）。
 */
export function BotConfigPermissionsSection({
  profile,
  projects,
  savedVisible = false,
  embedded = false,
  sectionId,
  onUpdateProfile,
  onToggleProjectGrant,
  onChangeProjectAccessRole,
}: BotConfigPermissionsSectionProps) {
  const { pick } = useChromeI18n();
  const [wsPopOpen, setWsPopOpen] = useState(false);
  const wsAnchorRef = useRef<HTMLDivElement>(null);
  const wsTriggerRef = useRef<HTMLButtonElement>(null);

  useNativeBrowserOcclusion(wsPopOpen);

  useEffect(() => {
    if (!wsPopOpen) return;
    const onPointerDown = (event: MouseEvent) => {
      if (
        event.target instanceof Node &&
        !wsAnchorRef.current?.contains(event.target)
      ) {
        setWsPopOpen(false);
      }
    };
    document.addEventListener('mousedown', onPointerDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
    };
  }, [wsPopOpen]);

  useGlobalKeydown(
    (event) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        setWsPopOpen(false);
        wsTriggerRef.current?.focus();
      }
    },
    {
      enabled: wsPopOpen,
      target: 'document',
      scopeRef: wsAnchorRef,
      allowInEditable: true,
      allowWhenModalOpen: true,
    },
  );

  const primaryPerm = getPrimaryPermissionSelection(
    profile.defaultPermissionMode,
  );
  const boundProjects = projects.filter((p) => p.linked);

  const permissionTiles: readonly {
    readonly id: BotConfigPrimaryPermissionMode;
    readonly title: { readonly zh: string; readonly en: string };
    readonly keyword: { readonly zh: string; readonly en: string };
    readonly isDanger?: boolean;
  }[] = [
    {
      id: 'ask',
      title: { zh: '每次询问', en: 'Ask' },
      keyword: { zh: '审慎', en: 'Careful' },
    },
    {
      id: 'accept_edits',
      title: { zh: '自动编辑', en: 'Auto-edit' },
      keyword: { zh: '推荐', en: 'Default' },
    },
    {
      id: 'full_access',
      title: { zh: '完全放行', en: 'Full access' },
      keyword: { zh: '高权限', en: 'Elevated' },
      isDanger: true,
    },
  ];

  const hostOptions: readonly {
    readonly id: BotConfigComputerTarget;
    readonly label: { readonly zh: string; readonly en: string };
  }[] = [
    { id: 'local', label: { zh: '本机 Mac', en: 'Local Mac' } },
    { id: 'cloud', label: { zh: '云端沙箱', en: 'Cloud sandbox' } },
  ];

  const whoOptions: readonly {
    readonly id: BotConfigWhoCanAsk;
    readonly label: { readonly zh: string; readonly en: string };
  }[] = [
    { id: 'owner_only', label: { zh: '仅自己', en: 'Owner only' } },
    { id: 'whitelist', label: { zh: '白名单', en: 'Whitelist' } },
    {
      id: 'any_connector_peer',
      label: { zh: '已授权连接器', en: 'Authorized connectors' },
    },
  ];

  return (
    <div
      id={sectionId}
      data-testid="bot-config-section-permissions"
      className={
        embedded
          ? 'scroll-mt-14 border-b border-border-subtle py-8'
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
              {pick({ zh: '权限与工作区', en: 'Permissions & Workspace' })}
            </h2>
          ) : (
            <h1 className="text-lg font-semibold tracking-[-0.02em] text-foreground">
              {pick({ zh: '权限与工作区', en: 'Permissions & Workspace' })}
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

        {/* 权限模式 3 档单选块（零灰色解释小字、零 >20px 琥珀铺底） */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-start @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <div className="flex items-center gap-2 @[840px]:w-[156px] @[840px]:flex-none @[840px]:pt-2">
            <span className="text-sm font-medium whitespace-nowrap text-foreground">
              {pick({ zh: '权限模式', en: 'Permission Mode' })}
            </span>
            {primaryPerm === null ? (
              <span className="rounded-[var(--radius-xs)] bg-paper-inset px-1.5 py-px font-mono text-2xs text-muted-foreground">
                {profile.defaultPermissionMode}
              </span>
            ) : null}
          </div>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <div
              role="radiogroup"
              aria-label={pick({ zh: '权限模式', en: 'Permission Mode' })}
              className="grid w-full max-w-[460px] grid-cols-1 gap-2 sm:grid-cols-3"
            >
              {permissionTiles.map((tile) => {
                const selected = primaryPerm === tile.id;
                const warnSelected = selected && tile.isDanger;
                const neutralSelected = selected && !tile.isDanger;
                return (
                  <button
                    key={tile.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    data-testid={`perm-tile-${tile.id}`}
                    onClick={() => {
                      onUpdateProfile({ defaultPermissionMode: tile.id });
                    }}
                    className={cn(
                      'ello-press-subtle flex cursor-pointer flex-col gap-2.5 rounded-[var(--radius-lg)] border px-3 pt-3 pb-[11px] text-left transition-[border-color,background-color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      neutralSelected &&
                        'border-foreground bg-paper-inset shadow-[var(--shadow-sm)]',
                      // 高权限选中严格禁止 >20px 琥珀底色铺底：保持中性 bg-paper，仅用细暖边 + 7px 圆点 + <=18px 轻签
                      warnSelected &&
                        'border-[color-mix(in_srgb,var(--warning-dot)_62%,var(--border))] bg-paper shadow-[0_0_0_1px_color-mix(in_srgb,var(--warning-dot)_28%,transparent)]',
                      !selected &&
                        'border-border bg-paper pointer-hover:hover:border-input pointer-hover:hover:bg-[color-mix(in_srgb,var(--foreground)_1.8%,var(--paper))]',
                    )}
                  >
                    <div className="flex items-center justify-between gap-1.5">
                      <span
                        aria-hidden="true"
                        className={cn(
                          'inline-flex',
                          warnSelected
                            ? 'text-warning'
                            : neutralSelected
                              ? 'text-foreground'
                              : 'text-muted-foreground',
                        )}
                      >
                        {tile.id === 'ask' ? (
                          <Hand className="size-[15px]" />
                        ) : tile.id === 'accept_edits' ? (
                          <FilePenLine className="size-[15px]" />
                        ) : (
                          <ShieldAlert className="size-[15px]" />
                        )}
                      </span>
                      <span
                        aria-hidden="true"
                        className={cn(
                          'inline-grid size-[15px] shrink-0 place-items-center rounded-full border-[1.5px]',
                          warnSelected
                            ? 'border-warning-dot'
                            : neutralSelected
                              ? 'border-foreground'
                              : 'border-border',
                        )}
                      >
                        {selected ? (
                          <span
                            className={cn(
                              'size-[7px] rounded-full',
                              warnSelected ? 'bg-warning-dot' : 'bg-foreground',
                            )}
                          />
                        ) : null}
                      </span>
                    </div>

                    <div className="flex items-center justify-between gap-1.5">
                      <span
                        className={cn(
                          'text-sm font-semibold whitespace-nowrap',
                          warnSelected ? 'text-warning' : 'text-foreground',
                        )}
                      >
                        {pick(tile.title)}
                      </span>
                      <span
                        className={cn(
                          'inline-flex h-[18px] items-center rounded-[var(--radius-xs)] px-[5px] text-2xs font-medium whitespace-nowrap',
                          warnSelected
                            ? 'bg-warning-surface text-warning'
                            : neutralSelected
                              ? 'bg-paper text-muted-foreground'
                              : 'bg-foreground/[0.05] text-muted-foreground',
                        )}
                      >
                        {pick(tile.keyword)}
                      </span>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        </div>

        {/* 运行主机 */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '运行主机', en: 'Runtime Host' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <div
              role="radiogroup"
              aria-label={pick({ zh: '运行主机', en: 'Runtime Host' })}
              className="inline-flex items-center gap-0.5 rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset p-[3px]"
            >
              {hostOptions.map((opt) => {
                const selected = profile.computerTarget === opt.id;
                return (
                  <button
                    key={opt.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    data-testid={`computer-target-${opt.id}`}
                    onClick={() => {
                      onUpdateProfile({ computerTarget: opt.id });
                    }}
                    className={cn(
                      'ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-[11px] text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      selected
                        ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                        : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                    )}
                  >
                    {opt.id === 'local' ? (
                      <Laptop aria-hidden="true" className="size-3.5" />
                    ) : (
                      <Cloud aria-hidden="true" className="size-3.5" />
                    )}
                    <span>{pick(opt.label)}</span>
                  </button>
                );
              })}
            </div>
          </div>
        </div>

        {/* 谁能调用 */}
        <div className="flex flex-col gap-2.5 border-b border-border-subtle py-4 @[840px]:flex-row @[840px]:items-center @[840px]:justify-between @[840px]:gap-6 @[840px]:py-5">
          <span className="text-sm font-medium whitespace-nowrap text-foreground @[840px]:w-[156px] @[840px]:flex-none">
            {pick({ zh: '谁能调用', en: 'Who Can Ask' })}
          </span>
          <div className="flex min-w-0 flex-1 items-center @[840px]:justify-end">
            <div
              role="radiogroup"
              aria-label={pick({ zh: '谁能调用', en: 'Who Can Ask' })}
              className="inline-flex max-w-full flex-wrap items-center gap-0.5 rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset p-[3px]"
            >
              {whoOptions.map((opt) => {
                const selected = profile.whoCanAsk === opt.id;
                return (
                  <button
                    key={opt.id}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    data-testid={`who-can-ask-${opt.id}`}
                    onClick={() => {
                      onUpdateProfile({ whoCanAsk: opt.id });
                    }}
                    className={cn(
                      'ello-press inline-flex h-7 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] px-[11px] text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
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
          </div>
        </div>

        {/* 工作目录（BotProjectGrant[]） */}
        <div className="flex items-center justify-between gap-3 border-b border-border-subtle pt-7 pb-2.5">
          <div className="inline-flex items-center gap-2 text-sm font-semibold text-foreground">
            <span>{pick({ zh: '工作目录', en: 'Workspaces' })}</span>
            <span
              data-testid="bound-workspaces-count"
              className="font-mono text-2xs font-medium text-muted-foreground"
            >
              {boundProjects.length}
            </span>
          </div>
          <div ref={wsAnchorRef} className="relative inline-flex">
            <button
              ref={wsTriggerRef}
              type="button"
              data-testid="add-workspace-btn"
              aria-expanded={wsPopOpen}
              onClick={() => {
                setWsPopOpen((prev) => !prev);
              }}
              className="ello-press inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
            >
              <Plus aria-hidden="true" className="size-3" />
              <span>{pick({ zh: '添加目录', en: 'Add directory' })}</span>
            </button>

            {wsPopOpen ? (
              <div
                role="dialog"
                aria-label={pick({
                  zh: '管理工作目录授权',
                  en: 'Manage workspace grants',
                })}
                data-testid="workspace-grants-popover"
                data-placement="bottom"
                className={cn(
                  'ello-enter-popover absolute top-[calc(100%+6px)] right-0 z-50 flex w-[280px] max-w-[calc(100vw-40px)] flex-col gap-0.5 rounded-[var(--radius-lg)] p-1.5',
                  POPOVER_SURFACE_CLASS,
                )}
              >
                {projects.map((proj) => (
                  <button
                    key={proj.id}
                    type="button"
                    data-testid={`workspace-grant-opt-${proj.id}`}
                    title={proj.rootPath}
                    onClick={() => {
                      onToggleProjectGrant?.(proj.id, !proj.linked);
                    }}
                    className="flex h-[34px] w-full cursor-pointer items-center justify-between gap-2 rounded-[var(--radius-sm)] px-2 text-left font-mono text-xs text-foreground transition-[background-color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05]"
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <Folder
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-muted-foreground"
                      />
                      <span className="truncate">{proj.name}</span>
                    </span>
                    {proj.linked ? (
                      <Check
                        aria-hidden="true"
                        className="size-3.5 shrink-0 stroke-[2.4] text-foreground"
                      />
                    ) : null}
                  </button>
                ))}
              </div>
            ) : null}
          </div>
        </div>

        <div data-testid="bound-workspaces-list">
          {boundProjects.length === 0 ? (
            <div className="py-6 text-center text-xs text-muted-foreground">
              {pick({
                zh: '尚未绑定工作目录',
                en: 'No bound workspaces yet',
              })}
            </div>
          ) : (
            boundProjects.map((proj) => (
              <div
                key={proj.id}
                data-testid={`workspace-row-${proj.id}`}
                className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle py-3"
              >
                <div className="flex min-w-0 flex-1 items-center gap-2.5">
                  <span className="inline-grid size-7 shrink-0 place-items-center rounded-[var(--radius-md)] border border-foreground/[0.07] bg-paper-inset text-foreground">
                    <Folder aria-hidden="true" className="size-3.5" />
                  </span>
                  <div className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
                    <span className="font-mono text-sm font-semibold whitespace-nowrap text-foreground">
                      {proj.name}
                    </span>
                    <span
                      title={proj.rootPath}
                      className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground"
                    >
                      {proj.rootPath}
                    </span>
                  </div>
                </div>

                <div className="flex shrink-0 items-center gap-2">
                  <div
                    role="radiogroup"
                    aria-label={`${proj.name} ${pick({ zh: '访问权限', en: 'access role' })}`}
                    className="inline-flex items-center gap-0.5 rounded-[var(--radius-sm)] border border-foreground/[0.07] bg-paper-inset p-[2px]"
                  >
                    <button
                      type="button"
                      role="radio"
                      aria-checked={proj.accessRole === 'member'}
                      data-testid={`workspace-role-${proj.id}-member`}
                      onClick={() => {
                        onChangeProjectAccessRole?.(proj.id, 'member');
                      }}
                      className={cn(
                        'ello-press inline-flex h-[22px] cursor-pointer items-center rounded-[var(--radius-xs)] px-2 text-2xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        proj.accessRole === 'member'
                          ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                          : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                      )}
                    >
                      {pick({ zh: '读写', en: 'Read/Write' })}
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={proj.accessRole === 'readonly'}
                      data-testid={`workspace-role-${proj.id}-readonly`}
                      onClick={() => {
                        onChangeProjectAccessRole?.(proj.id, 'readonly');
                      }}
                      className={cn(
                        'ello-press inline-flex h-[22px] cursor-pointer items-center rounded-[var(--radius-xs)] px-2 text-2xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        proj.accessRole === 'readonly'
                          ? 'bg-paper font-semibold text-foreground shadow-[var(--shadow-sm)]'
                          : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                      )}
                    >
                      {pick({ zh: '只读', en: 'Read-only' })}
                    </button>
                  </div>
                  <button
                    type="button"
                    data-testid={`workspace-remove-${proj.id}`}
                    aria-label={pick({
                      zh: `移除工作目录 ${proj.name}`,
                      en: `Unbind workspace ${proj.name}`,
                    })}
                    onClick={() => {
                      onToggleProjectGrant?.(proj.id, false);
                    }}
                    className="ello-press inline-grid size-6 cursor-pointer place-items-center rounded-[var(--radius-sm)] text-muted-foreground transition-[background-color,color] duration-[140ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-hover:hover:bg-foreground/[0.05] pointer-hover:hover:text-destructive"
                  >
                    <X aria-hidden="true" className="size-3.5" />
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
