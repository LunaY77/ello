import { useEffect } from 'react';

import { isBotsWorkspaceRoute, paths, type RouteKind } from '@/config/paths';
import { translate } from '@/lib/i18n';
import { isImeComposingKeyEvent, matches, type ShortcutId } from '@/lib/keymap';
import {
  navigate,
  navigateBot,
  navigateTo,
  navigateWithViewTransition,
} from '@/lib/navigation';
import { isDesktop, isMac } from '@/lib/platform';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { FONT_SIZE, getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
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

const LANDMARK_ORDER = ['sidebar', 'main'] as const;

const OPEN_OVERLAY_DOM_SELECTOR =
  '[role="dialog"]:not([data-state="closed"]), [role="alertdialog"]:not([data-state="closed"]), [role="menu"]:not([data-state="closed"]), [role="listbox"]:not([data-state="closed"]), [aria-modal="true"]:not([data-state="closed"])';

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

function safeDecodeSegment(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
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
  if (pathname === '/automations') return 'automations';
  if (pathname === '/connectors') return 'connectors';
  if (pathname === '/settings' || pathname.startsWith('/settings/')) {
    return 'settings';
  }
  return 'home';
}

function parseRouteEntityIds(rawPath = readCurrentAppPath()): {
  kind: RouteKind;
  botId: string | null;
  sessionId: string | null;
} {
  const pathname = (rawPath.split(/[?#]/)[0] || '/').replace(/\/+$/, '') || '/';
  const kind = resolveActiveShortcutRouteKind(pathname);
  if (kind === 'bot') {
    const seg = pathname.slice('/b/'.length).split('/')[0] ?? '';
    return {
      kind,
      botId: seg ? safeDecodeSegment(seg) : null,
      sessionId: null,
    };
  }
  if (kind === 'session') {
    const seg = pathname.slice('/s/'.length).split('/')[0] ?? '';
    return {
      kind,
      botId: null,
      sessionId: seg ? safeDecodeSegment(seg) : null,
    };
  }
  return { kind, botId: null, sessionId: null };
}

function isSessionViewActive(rawPath = readCurrentAppPath()): boolean {
  return resolveActiveShortcutRouteKind(rawPath) === 'session';
}

function isBotOrSessionRouteActive(rawPath = readCurrentAppPath()): boolean {
  const kind = resolveActiveShortcutRouteKind(rawPath);
  return kind === 'bot' || kind === 'session';
}

function isEditableOrTerminalElement(el: HTMLElement | null): boolean {
  if (!el) return false;
  if (
    el.tagName === 'INPUT' ||
    el.tagName === 'TEXTAREA' ||
    el.tagName === 'SELECT'
  ) {
    return true;
  }
  if (
    el.isContentEditable ||
    el.closest(
      '[contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"]',
    )
  ) {
    return true;
  }
  const role = el.getAttribute('role');
  if (role === 'textbox' || role === 'combobox' || role === 'searchbox') {
    return true;
  }
  if (el.closest('[role="textbox"], [role="combobox"], [role="searchbox"]')) {
    return true;
  }
  if (el.classList.contains('xterm-helper-textarea') || el.closest('.xterm')) {
    return true;
  }
  return false;
}

function isTerminalElement(el: HTMLElement | null): boolean {
  if (!el) return false;
  return (
    el.classList.contains('xterm-helper-textarea') ||
    Boolean(el.closest('.xterm'))
  );
}

function isTerminalTarget(target: EventTarget | null): boolean {
  if (target instanceof HTMLElement && isTerminalElement(target)) {
    return true;
  }
  if (
    typeof document !== 'undefined' &&
    document.activeElement instanceof HTMLElement &&
    isTerminalElement(document.activeElement)
  ) {
    return true;
  }
  return false;
}

function isEditableOrTerminalTarget(target: EventTarget | null): boolean {
  if (target instanceof HTMLElement && isEditableOrTerminalElement(target)) {
    return true;
  }
  if (
    typeof document !== 'undefined' &&
    document.activeElement instanceof HTMLElement &&
    isEditableOrTerminalElement(document.activeElement)
  ) {
    return true;
  }
  return false;
}

function hasOpenDomOverlay(): boolean {
  if (typeof document === 'undefined') return false;
  return Boolean(document.querySelector(OPEN_OVERLAY_DOM_SELECTOR));
}

/**
 * 将主分屏标签切换同步至当前路由 URL（供点击顶栏 Bot 身份按钮、`⌃1–9` / `Alt+1–9` 切标签共用）。
 */
export function syncRouteToTab(spaceKey: SpaceKey, tab: SpaceTab): void {
  const parsed = parseSpaceKey(spaceKey);
  if (tab.kind === 'home') {
    navigateBot(parsed.id, { viewTransition: true });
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

function getCanvasBotIds(): {
  focusedBotId: string | null;
  firstVisibleBotId: string | null;
} {
  if (typeof document === 'undefined') {
    return { focusedBotId: null, firstVisibleBotId: null };
  }
  const focusedEl = document.querySelector<HTMLElement>(
    '[data-testid^="bot-swimlane-"][data-focused="true"][data-bot-id]',
  );
  const focusedBotId = focusedEl?.getAttribute('data-bot-id')?.trim() || null;

  const firstLane = document.querySelector<HTMLElement>(
    '[data-testid^="bot-swimlane-"][data-bot-id]',
  );
  const firstVisibleBotId =
    firstLane?.getAttribute('data-bot-id')?.trim() || null;
  return { focusedBotId, firstVisibleBotId };
}

function getFirstOverviewSessionIdFromDom(): string | null {
  if (typeof document === 'undefined') return null;
  const overview = document.querySelector<HTMLElement>(
    '[data-testid="bot-overview-page"]',
  );
  if (!overview || overview.closest('[inert]')) return null;

  const homeCard = overview.querySelector<HTMLElement>(
    '[data-testid="bot-overview-home-card"]',
  );
  if (homeCard) {
    const sid = homeCard.getAttribute('data-session-id')?.trim();
    if (sid) return sid;
  }

  const firstRow = overview.querySelector<HTMLElement>(
    '[data-testid^="bot-overview-session-row-"]',
  );
  if (firstRow) {
    const sid =
      firstRow.getAttribute('data-session-id')?.trim() ||
      firstRow
        .getAttribute('data-testid')
        ?.replace(/^bot-overview-session-row-/, '')
        .trim();
    if (sid) return sid;
  }

  const firstCard = overview.querySelector<HTMLElement>(
    '[data-testid^="session-thumbnail-card-"]',
  );
  if (firstCard) {
    const sid = firstCard
      .getAttribute('data-testid')
      ?.replace(/^session-thumbnail-card-/, '')
      .trim();
    if (sid) return sid;
  }
  return null;
}

function resolveOwnerBotIdForSession(sessionId: string): string | null {
  const wb = getWorkbenchState();
  for (const [key, space] of Object.entries(wb.spacesV3ByKey)) {
    if (
      space.activeSessionId === sessionId ||
      Object.hasOwn(space.layoutsBySessionId, sessionId)
    ) {
      return parseSpaceKey(key as SpaceKey).id;
    }
  }
  for (const [key, layout] of Object.entries(wb.spacesByKey)) {
    const allTabs = [...layout.primary.tabs, ...(layout.secondary?.tabs ?? [])];
    if (allTabs.some((tab) => tab.sessionId === sessionId)) {
      return parseSpaceKey(key as SpaceKey).id;
    }
  }
  for (const [botId, homeSid] of Object.entries(wb.homeSessionIdByBotId)) {
    if (homeSid === sessionId) return botId;
  }
  const fallbackSpaceKey = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
  return fallbackSpaceKey ? parseSpaceKey(fallbackSpaceKey).id : null;
}

/** 解析当前上下文归属 Bot ID（供全局 `⌘⇧L` 与三层变焦复用）。 */
export function resolveCurrentContextBotId(
  rawPath = readCurrentAppPath(),
): string | null {
  const parsed = parseRouteEntityIds(rawPath);
  if (parsed.kind === 'bot' && parsed.botId) {
    return parsed.botId;
  }
  if (parsed.kind === 'session' && parsed.sessionId) {
    const owner = resolveOwnerBotIdForSession(parsed.sessionId);
    if (owner) return owner;
  }
  const wb = getWorkbenchState();
  const activeOrLast = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
  if (activeOrLast) {
    return parseSpaceKey(activeOrLast).id;
  }
  const { focusedBotId, firstVisibleBotId } = getCanvasBotIds();
  if (focusedBotId) return focusedBotId;
  if (firstVisibleBotId) return firstVisibleBotId;
  return getVisibleSidebarBotIds()[0] ?? null;
}

/** 计算三层向上变焦（`⌘↑` / `Alt+↑`）目标 href：`/s/:sessionId` → `/b/:botId` → `/`。 */
export function resolveZoomOutHref(
  rawPath = readCurrentAppPath(),
): string | null {
  const parsed = parseRouteEntityIds(rawPath);
  if (parsed.kind === 'session' && parsed.sessionId) {
    const botId = resolveOwnerBotIdForSession(parsed.sessionId);
    return botId ? paths.bot.getHref(botId) : paths.root.getHref();
  }
  if (parsed.kind === 'bot' && parsed.botId) {
    return paths.root.getHref();
  }
  return null;
}

function isMaterializedSessionId(
  candidate: string | null | undefined,
): candidate is string {
  return Boolean(
    candidate &&
    !candidate.startsWith('home:') &&
    !candidate.startsWith('draft:'),
  );
}

/** 计算三层向下变焦（`⌘↓` / `Alt+↓`）目标 href：`/` → `/b/:botId` → `/s/:sessionId`。 */
export function resolveZoomInHref(
  rawPath = readCurrentAppPath(),
): string | null {
  const parsed = parseRouteEntityIds(rawPath);
  const wb = getWorkbenchState();

  if (parsed.kind === 'home') {
    const { focusedBotId, firstVisibleBotId } = getCanvasBotIds();
    const activeOrLastKey = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
    const storedBotId = activeOrLastKey
      ? parseSpaceKey(activeOrLastKey).id
      : null;
    const targetBotId =
      focusedBotId ??
      storedBotId ??
      firstVisibleBotId ??
      getVisibleSidebarBotIds()[0] ??
      null;
    return targetBotId ? paths.bot.getHref(targetBotId) : null;
  }

  if (parsed.kind === 'bot' && parsed.botId) {
    const spaceKey = botSpaceKey(parsed.botId);
    const spaceV3 = wb.spacesV3ByKey[spaceKey];
    if (isMaterializedSessionId(spaceV3?.activeSessionId)) {
      return paths.session.getHref(spaceV3.activeSessionId);
    }
    const layout = wb.spacesByKey[spaceKey];
    const activePrimary = layout?.primary.tabs.find(
      (t) => t.id === layout.primary.activeTabId,
    );
    if (
      activePrimary?.kind === 'session' &&
      isMaterializedSessionId(activePrimary.sessionId)
    ) {
      return paths.session.getHref(activePrimary.sessionId);
    }
    const homeSid = wb.homeSessionIdByBotId[parsed.botId];
    if (isMaterializedSessionId(homeSid)) {
      return paths.session.getHref(homeSid);
    }
    const firstDomSessionId = getFirstOverviewSessionIdFromDom();
    if (firstDomSessionId) {
      return paths.session.getHref(firstDomSessionId);
    }
  }

  return null;
}

/**
 * 全局快捷键：
 * - 每个命令处理器返回 `boolean`（是否认领该按键），仅在认领时调用 `preventDefault()`；
 * - 浏览态 `⌘↑` / `⌘↓`（Win/Linux 为 `Alt+↑` / `Alt+↓`）在 `/s/:sessionId` ↔ `/b/:botId` ↔ `/` 三层之间逐级上下变焦，
 *   严格守卫输入焦点、打开中的弹窗/菜单/一叠、IME 合成与 `repeat`；
 * - 全局始终可用的 `⌘⇧L`（Win/Linux `Ctrl+Shift+L`）直达当前 Bot 的 `/b/:botId`，
 *   `⌘⇧H`（Win/Linux `Ctrl+Shift+H`）直达 `/` 所有 Bot 画布，均通过渐进式 `document.startViewTransition` 切换；
 * - 严格按前台可见路由隔离工作台分屏/终端命令，绝不在非会话页暗改隐藏工作区或误吞 `⌘W`。
 */
export function useGlobalShortcuts(): void {
  useEffect(() => {
    const desktop = isDesktop();
    const newSession = (): boolean => {
      const targetBotId = resolveCurrentContextBotId();
      navigateTo(paths.newChat.getHref(targetBotId), false, {
        explicitNew: true,
      });
      return true;
    };
    const handlers: [ShortcutId, (event: KeyboardEvent) => boolean][] = [
      ['app.new-session', newSession],
      ['app.new-session-desktop', newSession],
      [
        'app.sidebar',
        () => {
          if (resolveActiveShortcutRouteKind() === 'settings') {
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
        'app.zoom-all-bots',
        () => {
          const overlays = getOverlaysState();
          if (overlays.dialog !== null) return false;
          if (overlays.deck !== null) {
            getOverlaysActions().closeDeck();
          }
          navigateWithViewTransition(paths.root.getHref());
          return true;
        },
      ],
      [
        'app.zoom-bot-overview',
        () => {
          const overlays = getOverlaysState();
          if (overlays.dialog !== null) return false;
          const targetBotId = resolveCurrentContextBotId();
          if (!targetBotId) return false;
          if (overlays.deck !== null) {
            getOverlaysActions().closeDeck();
          }
          navigateBot(targetBotId, { viewTransition: true });
          return true;
        },
      ],
      [
        'app.split-pane',
        () => {
          const overlays = getOverlaysState();
          if (!isSessionViewActive() || overlays.dialog || overlays.deck) {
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
          if (!isSessionViewActive() || overlays.dialog || overlays.deck) {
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
          getOverlaysActions().openSettings('usage');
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

      const mac = isMac();
      const mod = mac
        ? event.metaKey && !event.ctrlKey
        : event.ctrlKey && !event.metaKey;
      const tabDigitMod = mac
        ? event.ctrlKey && !event.metaKey && !event.altKey
        : event.altKey && !event.ctrlKey && !event.metaKey;
      const zoomMod = mac
        ? event.metaKey && !event.ctrlKey && !event.altKey
        : event.altKey && !event.ctrlKey && !event.metaKey;
      const overlays = getOverlaysState();
      const routeKind = resolveActiveShortcutRouteKind();

      // 浏览态三层变焦快捷键：⌘↑ / ⌘↓（Win/Linux 为 Alt+↑ / Alt+↓）
      if (
        zoomMod &&
        !event.shiftKey &&
        (event.key === 'ArrowUp' || event.key === 'ArrowDown') &&
        !event.repeat &&
        !isImeComposingKeyEvent(event) &&
        !event.defaultPrevented &&
        overlays.dialog === null &&
        overlays.deck === null &&
        overlays.nativeBrowserOccludedCount === 0 &&
        !hasOpenDomOverlay() &&
        !isEditableOrTerminalTarget(event.target)
      ) {
        const targetHref =
          event.key === 'ArrowUp' ? resolveZoomOutHref() : resolveZoomInHref();
        if (targetHref) {
          event.preventDefault();
          navigateWithViewTransition(targetHref);
          return;
        }
        // 已处变焦边界（顶层 `/` 按向上变焦，或底层 `/s/:sid` 按向下变焦）时显式消费，避免穿透误触发页面内监听
        if (
          (event.key === 'ArrowUp' && routeKind === 'home') ||
          (event.key === 'ArrowDown' && routeKind === 'session')
        ) {
          event.preventDefault();
          return;
        }
      }

      if (
        !event.shiftKey &&
        !isImeComposingKeyEvent(event) &&
        !event.repeat &&
        !event.defaultPrevented &&
        !overlays.dialog &&
        !overlays.deck
      ) {
        const digitIndex = parseDigitShortcutIndex(event);

        // 1. workspace.selectByIndex: ⌘1–9 / Ctrl+1–9 切换左侧栏第 1–9 个可见 Bot 概览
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
            navigateBot(targetBotId, { viewTransition: true });
            return;
          }
        }

        // 2. tab.selectByIndex: ⌃1–9 (macOS) / Alt+1–9 (Win/Linux) 切换当前分屏第 1–9 个标签页并同步 URL
        if (digitIndex !== null && tabDigitMod && isSessionViewActive()) {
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

        // 3. ⌘T / Ctrl+T 统一等价顶栏 `+`（会话页在当前聚焦分屏打开 NewTabLauncher，非会话页锁定归属 Bot 新建）；
        //    ⌘W 关闭当前会话聚焦分屏的非主会话标签
        if (mod && !event.altKey) {
          const lower = event.key.toLowerCase();
          const isKeyT = lower === 't' || event.code === 'KeyT';
          if (isKeyT && isBotsWorkspaceRoute(routeKind)) {
            // 非 macOS 下 Ctrl+T 为终端原生 ^T 字符交换键，焦点在内置终端内时让渡
            if (!mac && isTerminalTarget(event.target)) {
              return;
            }
            const parsedRoute = parseRouteEntityIds();
            if (parsedRoute.kind === 'session' && parsedRoute.sessionId) {
              const wb = getWorkbenchState();
              const activeKey = wb.activeSpaceKey;
              // 优先按当前路由 sessionId 解析归属 Bot 与会话键，与 SessionWorkbench 保持一致，避免切会话瞬态误开到旧会话
              const ownerBotId = resolveOwnerBotIdForSession(
                parsedRoute.sessionId,
              );
              const botId =
                ownerBotId ?? (activeKey ? parseSpaceKey(activeKey).id : null);
              if (botId) {
                event.preventDefault();
                const targetSpaceKey = botSpaceKey(botId);
                const compatLayout = wb.spacesByKey[targetSpaceKey];
                const primaryActive = compatLayout?.primary.tabs.find(
                  (tab) => tab.id === compatLayout.primary.activeTabId,
                );
                const sessionKey =
                  primaryActive?.kind === 'draft'
                    ? primaryActive.id
                    : parsedRoute.sessionId;
                getWorkbenchActions().openSessionLauncherTab(
                  botId,
                  sessionKey,
                  {
                    title: translate(getPrefsState().locale, 'launcher.newTab'),
                  },
                );
                return;
              }
            }
            if (parsedRoute.kind === 'bot' && parsedRoute.botId) {
              event.preventDefault();
              navigateTo(paths.newChat.getHref(parsedRoute.botId), false, {
                explicitNew: true,
              });
              return;
            }
            if (parsedRoute.kind === 'home') {
              event.preventDefault();
              const targetBotId = resolveCurrentContextBotId();
              navigateTo(paths.newChat.getHref(targetBotId), false, {
                explicitNew: true,
              });
              return;
            }
          }

          if (lower === 'w' && isBotOrSessionRouteActive()) {
            const wb = getWorkbenchState();
            const activeKey = wb.activeSpaceKey;
            const parsed = activeKey ? parseSpaceKey(activeKey) : null;
            if (activeKey && parsed && isSessionViewActive()) {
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
                // 聚焦主会话受保护叶节点时不回退，确保 ⌘W 绝不误关主会话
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
