import { useEffect } from 'react';

import { isBotsWorkspaceRoute, paths, type RouteKind } from '@/config/paths';
import { matches, type ShortcutId } from '@/lib/keymap';
import { navigate, navigateBot, navigateTo } from '@/lib/navigation';
import { isDesktop, isMac } from '@/lib/platform';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { FONT_SIZE, getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  getWorkbenchActions,
  getWorkbenchState,
  parseSpaceKey,
  type SpaceKey,
  type SpacePaneKey,
  type SpaceTab,
} from '@/store/workbench';
import {
  findGroupByTab,
  listGroups,
  setActiveTabInGroup,
} from '@/store/workbench-layout';
import { protectedMainTabIdForSessionKey } from '@/store/workbench-space-sync';

const LANDMARK_ORDER = [
  'app-rail',
  'sidebar',
  'main',
  'right-panel',
  'status-bar',
] as const;

function focusFirstInLandmark(el: HTMLElement): boolean {
  const focusable = el.querySelector<HTMLElement>(
    'button:not([disabled]):not([tabindex="-1"]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
  );
  if (focusable) {
    focusable.focus();
    return true;
  }
  el.setAttribute('tabindex', '-1');
  el.focus();
  return true;
}

function cycleLandmarkFocus(backwards: boolean): void {
  const visibleLandmarks: HTMLElement[] = [];
  for (const name of LANDMARK_ORDER) {
    const candidates = document.querySelectorAll<HTMLElement>(
      `[data-landmark="${name}"]`,
    );
    for (const el of candidates) {
      if (el.closest('[inert]') || el.offsetParent === null) continue;
      visibleLandmarks.push(el);
      break;
    }
  }
  if (visibleLandmarks.length === 0) return;

  const active = document.activeElement as HTMLElement | null;
  const currentIdx = active
    ? visibleLandmarks.findIndex((el) => el.contains(active))
    : -1;
  const step = backwards ? -1 : 1;
  const nextIdx =
    currentIdx < 0
      ? backwards
        ? visibleLandmarks.length - 1
        : 0
      : (currentIdx + step + visibleLandmarks.length) % visibleLandmarks.length;
  const target = visibleLandmarks[nextIdx];
  if (target) focusFirstInLandmark(target);
}

function readCurrentAppPath(): string {
  if (typeof window === 'undefined') return '/';
  const fromHash = window.location.hash.replace(/^#/, '').trim();
  if (fromHash.startsWith('/')) return fromHash;
  return window.location.pathname || '/';
}

/** 解析当前 URL 所属的一级路由种类，用于严格隔离后台保活（w-0 inert）工作区与前台全页视图。 */
export function resolveActiveShortcutRouteKind(
  rawPath = readCurrentAppPath(),
): RouteKind {
  const pathname = (rawPath.split(/[?#]/)[0] || '/').replace(/\/+$/, '') || '/';
  if (pathname === '/') return 'home';
  if (pathname === '/new') return 'new';
  if (pathname.startsWith('/b/')) return 'bot';
  if (pathname.startsWith('/s/')) return 'session';
  if (pathname === '/mission-control') return 'mission-control';
  if (pathname === '/workflows') return 'workflows';
  if (pathname === '/connectors') return 'connectors';
  if (pathname === '/settings' || pathname.startsWith('/settings/')) {
    return 'settings';
  }
  return 'home';
}

function isBotSpaceViewActive(rawPath = readCurrentAppPath()): boolean {
  const kind = resolveActiveShortcutRouteKind(rawPath);
  return kind === 'bot' || kind === 'session';
}

function isTerminalTarget(target: EventTarget | null): boolean {
  if (!target || typeof target !== 'object') return false;
  const el = target as {
    classList?: { contains?: (cls: string) => boolean };
    closest?: (sel: string) => unknown;
  };
  if (el.classList?.contains?.('xterm-helper-textarea')) return true;
  if (typeof el.closest === 'function' && el.closest('.xterm')) return true;
  return false;
}

/**
 * 将主分屏标签切换同步至当前路由 URL（供点击标签、`⌃1–9` / `Alt+1–9` 切标签与 `⌘J` 终端对称开关共用）。
 */
export function syncRouteToTab(spaceKey: SpaceKey, tab: SpaceTab): void {
  const parsed = parseSpaceKey(spaceKey);
  if (tab.kind === 'home') {
    navigateBot(parsed.id);
  } else if (tab.kind === 'session' && tab.sessionId) {
    navigate(tab.sessionId);
  }
}

function parseDigitShortcutIndex(event: KeyboardEvent): number | null {
  if (/^[1-9]$/.test(event.key)) {
    return Number(event.key) - 1;
  }
  const codeMatch = /^Digit([1-9])$/.exec(event.code);
  if (codeMatch) {
    return Number(codeMatch[1]) - 1;
  }
  return null;
}

function getVisibleSidebarBotIds(): string[] {
  if (typeof document === 'undefined') return [];
  const sidebar = document.querySelector<HTMLElement>(
    '[data-landmark="sidebar"]',
  );
  if (!sidebar) return [];
  // 仅当侧栏外层祖先（如非 Bots 路由保活容器或全局遮罩）被置 inert 时拦截；
  // 允许侧栏自身处于收起态（inert）时仍按序命中目标 Bot，以便 ⌘1–9 / Ctrl+1–9 自动展开侧栏并切换。
  if (sidebar.parentElement?.closest('[inert]')) return [];

  const rows = sidebar.querySelectorAll<HTMLElement>('[data-bot-id]');
  const ids: string[] = [];
  const seen = new Set<string>();
  for (const row of rows) {
    const inertHost = row.closest('[inert]');
    if (inertHost && inertHost !== sidebar) continue;
    const botId = row.getAttribute('data-bot-id')?.trim();
    if (botId && !seen.has(botId)) {
      seen.add(botId);
      ids.push(botId);
    }
  }
  return ids;
}

/**
 * 全局快捷键（对齐 Orca `app-commands` 注册表与 `workspace-shortcut-ipc-bridge` 作用域隔离）：
 * - 每个命令处理器返回 `boolean`（是否认领该按键），仅在认领时调用 `preventDefault()`；
 * - 严格按前台可见路由隔离工作区标签/分屏/右侧栏命令，绝不在 `/mission-control`、`/workflows`、`/connectors`、`/settings` 暗改隐藏的 `w-0 inert` 工作区或误吞 `⌘W`。
 */
export function useGlobalShortcuts(): void {
  useEffect(() => {
    const desktop = isDesktop();
    const newSession = (): boolean => {
      navigateTo(paths.newChat.getHref(), false, { explicitNew: true });
      return true;
    };
    const handlers: [ShortcutId, (event: KeyboardEvent) => boolean][] = [
      ['app.new-session', newSession],
      ['app.new-session-desktop', newSession],
      [
        'app.sidebar',
        () => {
          if (!isBotsWorkspaceRoute(resolveActiveShortcutRouteKind())) {
            return false;
          }
          getPrefsActions().toggleSidebar();
          return true;
        },
      ],
      [
        'app.palette',
        () => {
          const dialog = getOverlaysState().dialog;
          getOverlaysActions().openDialog(
            dialog === 'palette' ? null : 'palette',
          );
          return true;
        },
      ],
      [
        'app.right-panel',
        (event) => {
          // 非 macOS 终端内保留 Ctrl+L 清屏；非 Bot Space 页面不暗改隐藏右侧栏
          if (!isMac() && isTerminalTarget(event.target)) return false;
          const overlays = getOverlaysState();
          if (!isBotSpaceViewActive() || overlays.dialog || overlays.deck) {
            return false;
          }
          getPrefsActions().toggleRightPanel();
          return true;
        },
      ],
      [
        'app.right-panel-max',
        () => {
          const overlays = getOverlaysState();
          if (!isBotSpaceViewActive() || overlays.dialog || overlays.deck) {
            return false;
          }
          const prefs = getPrefsState();
          const wb = getWorkbenchState();
          if (!wb.rpMax && !prefs.rightPanel.open) {
            getPrefsActions().setRightPanelOpen(true);
          }
          getWorkbenchActions().toggleRpMax();
          return true;
        },
      ],
      [
        'app.split-pane',
        () => {
          const overlays = getOverlaysState();
          if (!isBotSpaceViewActive() || overlays.dialog || overlays.deck) {
            return false;
          }
          const wb = getWorkbenchState();
          const activeKey = wb.activeSpaceKey;
          if (!activeKey) return false;
          getWorkbenchActions().toggleSplit(activeKey);
          return true;
        },
      ],
      [
        'app.terminal',
        () => {
          const overlays = getOverlaysState();
          if (!isBotSpaceViewActive() || overlays.dialog || overlays.deck) {
            return false;
          }
          const wb = getWorkbenchState();
          const activeKey = wb.activeSpaceKey;
          if (!activeKey) return false;
          const parsed = parseSpaceKey(activeKey);
          const layout = wb.spacesByKey[activeKey];
          const spaceV3 = wb.spacesV3ByKey[activeKey];
          const actions = getWorkbenchActions();

          // 每会话二叉树分屏布局优先：聚焦或切回当前会话自己的终端分屏
          const activeSessionKey = spaceV3?.activeSessionId ?? null;
          const v3Layout = activeSessionKey
            ? spaceV3?.layoutsBySessionId[activeSessionKey]
            : undefined;
          if (spaceV3 && activeSessionKey && v3Layout) {
            const focusedGroupId =
              spaceV3.focusedGroupIdBySessionId[activeSessionKey] ?? 'g-1';
            const groups = listGroups(v3Layout);
            const focusedGroup =
              groups.find((g) => g.id === focusedGroupId) ?? groups[0];
            const focusedTab = focusedGroup
              ? spaceV3.tabsById[focusedGroup.active]
              : undefined;
            const mainTabId = protectedMainTabIdForSessionKey(activeSessionKey);
            if (focusedTab?.kind === 'terminal') {
              const mainGroup = findGroupByTab(v3Layout, mainTabId);
              if (mainGroup) {
                const next = setActiveTabInGroup(
                  v3Layout,
                  mainGroup.id,
                  mainTabId,
                );
                if (next !== v3Layout) {
                  actions.setSessionLayout(activeKey, activeSessionKey, next);
                }
                actions.setSessionFocusedGroup(
                  activeKey,
                  activeSessionKey,
                  mainGroup.id,
                );
              }
              return true;
            }
            const existingTermTab = groups
              .flatMap((g) => g.tabs)
              .map((tid) => spaceV3.tabsById[tid])
              .find((tab) => tab?.kind === 'terminal');
            if (existingTermTab) {
              const termGroup = findGroupByTab(v3Layout, existingTermTab.id);
              if (termGroup) {
                const next = setActiveTabInGroup(
                  v3Layout,
                  termGroup.id,
                  existingTermTab.id,
                );
                if (next !== v3Layout) {
                  actions.setSessionLayout(activeKey, activeSessionKey, next);
                }
                actions.setSessionFocusedGroup(
                  activeKey,
                  activeSessionKey,
                  termGroup.id,
                );
                return true;
              }
            }
            actions.openToolTab(
              parsed.id,
              {
                kind: 'terminal',
                title: 'Terminal',
                sessionId:
                  !activeSessionKey.startsWith('home:') &&
                  !activeSessionKey.startsWith('draft:')
                    ? activeSessionKey
                    : undefined,
              },
              'secondary',
            );
            return true;
          }

          const focusedPane: SpacePaneKey =
            layout?.focusedPane === 'secondary' && layout.secondary
              ? 'secondary'
              : 'primary';
          const focusedState =
            focusedPane === 'primary' ? layout?.primary : layout?.secondary;
          const focusedActiveTab = focusedState?.tabs.find(
            (t) => t.id === focusedState.activeTabId,
          );

          // 对称开关：当前焦点标签已是终端时，优先回到 returnTabId 原标签，否则切回同分屏（或主分屏）的非终端会话标签并同步 URL
          if (focusedActiveTab?.kind === 'terminal' && layout) {
            const explicitReturn = focusedActiveTab.returnTabId
              ? focusedState?.tabs.find(
                  (t) =>
                    t.id === focusedActiveTab.returnTabId &&
                    t.kind !== 'terminal',
                )
              : undefined;
            const fallbackInFocused =
              explicitReturn ??
              [...(focusedState?.tabs ?? [])]
                .reverse()
                .find((t) => t.kind !== 'terminal');
            if (fallbackInFocused) {
              actions.selectSpaceTab(
                activeKey,
                focusedPane,
                fallbackInFocused.id,
              );
              if (focusedPane === 'primary') {
                syncRouteToTab(activeKey, fallbackInFocused);
              }
              return true;
            }
            if (focusedPane === 'secondary') {
              actions.setFocusedPane(activeKey, 'primary');
              const primaryActive =
                layout.primary.tabs.find(
                  (t) => t.id === layout.primary.activeTabId,
                ) ?? layout.primary.tabs[0];
              if (primaryActive?.kind === 'terminal') {
                const primaryNonTerm = [...layout.primary.tabs]
                  .reverse()
                  .find((t) => t.kind !== 'terminal');
                if (primaryNonTerm) {
                  actions.selectSpaceTab(
                    activeKey,
                    'primary',
                    primaryNonTerm.id,
                  );
                  syncRouteToTab(activeKey, primaryNonTerm);
                }
              } else if (primaryActive) {
                syncRouteToTab(activeKey, primaryActive);
              }
              return true;
            }
          }

          const existingInFocused = focusedState?.tabs.find(
            (t) => t.kind === 'terminal',
          );
          if (existingInFocused) {
            if (
              focusedActiveTab &&
              focusedActiveTab.kind !== 'terminal' &&
              existingInFocused.returnTabId !== focusedActiveTab.id
            ) {
              actions.updateSpaceTab(activeKey, existingInFocused.id, {
                returnTabId: focusedActiveTab.id,
              });
            }
            actions.selectSpaceTab(
              activeKey,
              focusedPane,
              existingInFocused.id,
            );
            return true;
          }
          const existing =
            layout?.primary.tabs.find((t) => t.kind === 'terminal') ??
            layout?.secondary?.tabs.find((t) => t.kind === 'terminal');
          if (existing && layout) {
            const targetPane: SpacePaneKey = layout.primary.tabs.some(
              (t) => t.id === existing.id,
            )
              ? 'primary'
              : 'secondary';
            actions.setFocusedPane(activeKey, targetPane);
            actions.selectSpaceTab(activeKey, targetPane, existing.id);
            return true;
          }
          const createdTab = actions.openToolTab(
            parsed.id,
            {
              kind: 'terminal',
              title: 'Terminal',
            },
            focusedPane,
          );
          if (focusedActiveTab && focusedActiveTab.kind !== 'terminal') {
            actions.updateSpaceTab(activeKey, createdTab.id, {
              returnTabId: focusedActiveTab.id,
            });
          }
          return true;
        },
      ],
      [
        'app.usage',
        () => {
          const dialog = getOverlaysState().dialog;
          getOverlaysActions().openDialog(dialog === 'usage' ? null : 'usage');
          return true;
        },
      ],
      [
        'app.mission-control-urgent',
        () => {
          getWorkbenchActions().requestMcUrgentJump();
          navigateTo(paths.missionControl.getHref());
          return true;
        },
      ],
      [
        'app.settings',
        () => {
          getOverlaysActions().openSettings();
          return true;
        },
      ],
      [
        'app.shortcuts',
        () => {
          const dialog = getOverlaysState().dialog;
          getOverlaysActions().openDialog(
            dialog === 'shortcuts' ? null : 'shortcuts',
          );
          return true;
        },
      ],
      [
        'app.zoom-in',
        () => {
          getPrefsActions().setFontSize(getPrefsState().fontSize + 1);
          return true;
        },
      ],
      [
        'app.zoom-out',
        () => {
          getPrefsActions().setFontSize(getPrefsState().fontSize - 1);
          return true;
        },
      ],
      [
        'app.zoom-reset',
        () => {
          getPrefsActions().setFontSize(FONT_SIZE.default);
          return true;
        },
      ],
    ];
    const onKey = (event: KeyboardEvent) => {
      if (
        event.key === 'F6' &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey
      ) {
        event.preventDefault();
        cycleLandmarkFocus(event.shiftKey);
        return;
      }

      // 对齐 Orca 数字与工作区快捷键分工（definitions-core-1/2）：
      // - ⌘1–9 (macOS) / Ctrl+1–9 (Win/Linux) -> workspace.selectByIndex（切换侧栏第 1–9 个可见 Bot 工作区）
      // - ⌃1–9 (macOS) / Alt+1–9 (Win/Linux) -> tab.selectByIndex（切换当前分屏第 1–9 个标签页，并同步 URL）
      const mac = isMac();
      const mod = mac
        ? event.metaKey && !event.ctrlKey
        : event.ctrlKey && !event.metaKey;
      const tabDigitMod = mac
        ? event.ctrlKey && !event.metaKey && !event.altKey
        : event.altKey && !event.ctrlKey && !event.metaKey;
      const overlays = getOverlaysState();
      const routeKind = resolveActiveShortcutRouteKind();

      if (
        !event.shiftKey &&
        !event.isComposing &&
        !event.repeat &&
        !event.defaultPrevented &&
        !overlays.dialog &&
        !overlays.deck
      ) {
        const digitIndex = parseDigitShortcutIndex(event);

        // 1. workspace.selectByIndex: ⌘1–9 / Ctrl+1–9 切换左侧栏第 1–9 个可见 Bot Space
        if (
          digitIndex !== null &&
          mod &&
          !event.altKey &&
          isBotsWorkspaceRoute(routeKind)
        ) {
          const targetBotId = getVisibleSidebarBotIds()[digitIndex];
          if (targetBotId) {
            event.preventDefault();
            if (getPrefsState().sidebar.collapsed) {
              getPrefsActions().setSidebarCollapsed(false);
            }
            navigateBot(targetBotId);
            return;
          }
        }

        // 2. tab.selectByIndex: ⌃1–9 (macOS) / Alt+1–9 (Win/Linux) 切换当前分屏第 1–9 个标签页并同步 URL
        if (digitIndex !== null && tabDigitMod && isBotSpaceViewActive()) {
          const wb = getWorkbenchState();
          const activeKey = wb.activeSpaceKey;
          const layout = activeKey ? wb.spacesByKey[activeKey] : undefined;
          if (activeKey && layout) {
            const pane: SpacePaneKey =
              layout.focusedPane === 'secondary' && layout.secondary
                ? 'secondary'
                : 'primary';
            const paneState =
              pane === 'primary' ? layout.primary : layout.secondary;
            const target = paneState?.tabs[digitIndex];
            if (target) {
              event.preventDefault();
              getWorkbenchActions().selectSpaceTab(activeKey, pane, target.id);
              if (pane === 'primary') {
                syncRouteToTab(activeKey, target);
              }
              return;
            }
          }
        }

        // 3. ⌘T 直接新建并进入会话；⌘W 关闭当前聚焦分屏的非主会话标签（严格仅在前台可见 Bot Space 生效）
        if (mod && !event.altKey && isBotSpaceViewActive()) {
          const wb = getWorkbenchState();
          const activeKey = wb.activeSpaceKey;
          const parsed = activeKey ? parseSpaceKey(activeKey) : null;
          if (activeKey && parsed) {
            const lower = event.key.toLowerCase();
            if (lower === 't') {
              event.preventDefault();
              navigateTo(paths.newChat.getHref(), false, { explicitNew: true });
              return;
            }
            if (lower === 'w') {
              const spaceV3 = wb.spacesV3ByKey[activeKey];
              const activeSessionKey = spaceV3?.activeSessionId ?? null;
              const v3Layout = activeSessionKey
                ? spaceV3?.layoutsBySessionId[activeSessionKey]
                : undefined;
              if (spaceV3 && activeSessionKey && v3Layout) {
                const mainTabId =
                  protectedMainTabIdForSessionKey(activeSessionKey);
                const focusedGroupId =
                  spaceV3.focusedGroupIdBySessionId[activeSessionKey] ?? 'g-1';
                const groups = listGroups(v3Layout);
                const focusedGroup =
                  groups.find((g) => g.id === focusedGroupId) ?? groups[0];
                const activeTabId = focusedGroup?.active;
                if (activeTabId && activeTabId !== mainTabId) {
                  event.preventDefault();
                  getWorkbenchActions().requestCloseSplitTab(
                    activeKey,
                    activeSessionKey,
                    activeTabId,
                  );
                }
                // 聚焦主会话受保护叶节点时不回退到兼容分支，确保 ⌘W 绝不误关主会话跳回 Home
                return;
              }
              const layout = wb.spacesByKey[activeKey];
              const pane: SpacePaneKey =
                layout?.focusedPane === 'secondary' && layout.secondary
                  ? 'secondary'
                  : 'primary';
              const paneState =
                pane === 'primary' ? layout?.primary : layout?.secondary;
              const activeTab = paneState?.tabs.find(
                (item) => item.id === paneState.activeTabId,
              );
              // 仅当当前焦点分屏存在可关闭的非钉死标签时才认领并 preventDefault，否则放行系统关窗
              if (activeTab && !activeTab.pinned) {
                event.preventDefault();
                getOverlaysActions().requestCloseActiveTab();
                return;
              }
            }
          }
        }
      }

      for (const [id, run] of handlers) {
        if (matches(event, id, { desktop })) {
          if (run(event)) {
            event.preventDefault();
            return;
          }
        }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('keydown', onKey);
    };
  }, []);
}
