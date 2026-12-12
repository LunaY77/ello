import { useSyncExternalStore } from 'react';

import type { SpacePaneKey, SpaceTabKind } from '@/store/workbench';

/** Pointer-drag activation threshold in CSS pixels (prevents accidental drags on clicks). */
export const TAB_DRAG_THRESHOLD_PX = 10;

export type TabDropTarget =
  | {
      kind: 'strip';
      pane: SpacePaneKey;
      /** Target insertion index inside the pane's full `tabs` array (primary >= 1). */
      insertIndex: number;
      /** Horizontal pixel offset relative to the strip's left border for the 2px vertical line. */
      indicatorX: number;
    }
  | {
      kind: 'split-right';
    }
  | {
      kind: 'pane-body';
      pane: SpacePaneKey;
    };

export interface ActiveTabDragState {
  tabId: string;
  tabTitle: string;
  tabKind: SpaceTabKind;
  fromPane: SpacePaneKey;
  pointerX: number;
  pointerY: number;
  dropTarget: TabDropTarget | null;
}

export interface StartTabPointerDragInput {
  pointerId: number;
  startX: number;
  startY: number;
  tabId: string;
  tabTitle: string;
  tabKind: SpaceTabKind;
  fromPane: SpacePaneKey;
  fromIndex: number;
  onDragActiveChange?: (
    payload: { tabId: string; fromPane: SpacePaneKey } | null,
  ) => void;
  onCommitDrop: (target: TabDropTarget, fromIndex: number) => void;
}

let activeDrag: ActiveTabDragState | null = null;
const listeners = new Set<() => void>();

function notify(): void {
  for (const listener of listeners) {
    listener();
  }
}

function setActiveDrag(next: ActiveTabDragState | null): void {
  activeDrag = next;
  notify();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function getSnapshot(): ActiveTabDragState | null {
  return activeDrag;
}

/**
 * Subscribe to the global pointer-based tab drag state.
 * Shared between `SpaceTabBar` (header strip + ghost capsule) and `BotSpaceWorkspace`
 * (translucent drop zones + iframe/WebContentsView occlusion) without prop drilling through `Root`.
 */
export function useActiveTabDrag(): ActiveTabDragState | null {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}

/** Read current pointer drag state imperatively (for tests and cleanup). */
export function getActiveTabDrag(): ActiveTabDragState | null {
  return activeDrag;
}

/**
 * Compute the active drop target from current viewport pointer coordinates by inspecting
 * the live bounding rects of tab strips and workspace panes (zero HTML5 DnD / zero `onDragLeave` jitter).
 */
export function resolveTabDropTarget(
  clientX: number,
  clientY: number,
  fromPane: SpacePaneKey,
): TabDropTarget | null {
  if (typeof document === 'undefined') return null;

  // 1. Check both primary and secondary SpaceTabBar strips (with vertical tolerance [-8px, +24px]).
  const panes: SpacePaneKey[] = ['primary', 'secondary'];
  for (const pane of panes) {
    const strip = document.querySelector<HTMLElement>(
      `[data-testid="space-tab-strip-${pane}"]`,
    );
    if (!strip) continue;
    const stripRect = strip.getBoundingClientRect();
    if (stripRect.width <= 0 || stripRect.height <= 0) continue;
    if (
      clientX >= stripRect.left &&
      clientX <= stripRect.right &&
      clientY >= stripRect.top - 8 &&
      clientY <= stripRect.bottom + 24
    ) {
      const slotNodes = Array.from(
        strip.querySelectorAll<HTMLElement>(`[data-tab-slot-pane="${pane}"]`),
      );
      const minIndex = pane === 'primary' ? 1 : 0;

      if (slotNodes.length === 0) {
        const pinnedNode = strip.querySelector<HTMLElement>(
          '[data-testid="space-tab-pinned-home"]',
        );
        const indicatorX = pinnedNode
          ? Math.max(
              8,
              pinnedNode.getBoundingClientRect().right - stripRect.left + 8,
            )
          : 10;
        return {
          kind: 'strip',
          pane,
          insertIndex: minIndex,
          indicatorX,
        };
      }

      for (let i = 0; i < slotNodes.length; i += 1) {
        const node = slotNodes[i];
        if (!node) continue;
        const rect = node.getBoundingClientRect();
        const midX = rect.left + rect.width / 2;
        if (clientX < midX) {
          const parsedIdx = Number(node.dataset.tabSlotIndex ?? minIndex + i);
          const insertIndex = Math.max(
            minIndex,
            Number.isFinite(parsedIdx) ? parsedIdx : minIndex + i,
          );
          return {
            kind: 'strip',
            pane,
            insertIndex,
            indicatorX: Math.max(4, rect.left - stripRect.left - 2),
          };
        }
      }

      const lastNode = slotNodes[slotNodes.length - 1];
      if (!lastNode) return null;
      const lastRect = lastNode.getBoundingClientRect();
      const lastParsedIdx = Number(
        lastNode.dataset.tabSlotIndex ?? minIndex + slotNodes.length - 1,
      );
      const endIndex = Math.max(
        minIndex,
        (Number.isFinite(lastParsedIdx)
          ? lastParsedIdx
          : minIndex + slotNodes.length - 1) + 1,
      );
      return {
        kind: 'strip',
        pane,
        insertIndex: endIndex,
        indicatorX: Math.min(
          stripRect.width - 6,
          Math.max(4, lastRect.right - stripRect.left + 2),
        ),
      };
    }
  }

  // 2. Check workspace body drop zones (single-pane right 35% split or split-pane cross-pane move).
  const workspace = document.querySelector<HTMLElement>(
    '[data-testid="bot-space-workspace"]',
  );
  if (!workspace) return null;
  const wsRect = workspace.getBoundingClientRect();
  if (
    wsRect.width <= 0 ||
    wsRect.height <= 0 ||
    clientX < wsRect.left ||
    clientX > wsRect.right ||
    clientY < wsRect.top ||
    clientY > wsRect.bottom
  ) {
    return null;
  }

  const isSplit = workspace.dataset.split === 'true';
  if (!isSplit) {
    if (
      fromPane === 'primary' &&
      clientX >= wsRect.left + wsRect.width * 0.65
    ) {
      return { kind: 'split-right' };
    }
    return null;
  }

  const targetPane: SpacePaneKey =
    fromPane === 'primary' ? 'secondary' : 'primary';
  const targetPaneEl = workspace.querySelector<HTMLElement>(
    `[data-testid="space-pane-${targetPane}"]`,
  );
  if (!targetPaneEl) return null;
  const paneRect = targetPaneEl.getBoundingClientRect();
  if (
    clientX >= paneRect.left &&
    clientX <= paneRect.right &&
    clientY >= paneRect.top &&
    clientY <= paneRect.bottom
  ) {
    return { kind: 'pane-body', pane: targetPane };
  }

  return null;
}

let activeCancelFn: (() => void) | null = null;

/** Cancel any in-flight pointer tab drag immediately (e.g. on Escape, blur, or unmount). */
export function cancelActiveTabPointerDrag(): void {
  activeCancelFn?.();
}

/**
 * Start a pointer-based tab drag session on `pointerdown`.
 * - Waits for `TAB_DRAG_THRESHOLD_PX` (`10px`) movement before entering drag state so clicks remain crisp.
 * - Attaches `document` `pointermove` / `pointerup` / `pointercancel` and `window` `keydown` (`Escape`) / `blur`.
 * - Restores `document.body.style.cursor` and `userSelect` deterministically on finish or cancel.
 * - Returns a synchronous `wasDragged()` predicate so click handlers can suppress click after a real drag.
 */
export function startTabPointerDrag(input: StartTabPointerDragInput): {
  wasDragged: () => boolean;
} {
  activeCancelFn?.();

  let activated = false;
  let finished = false;
  let prevCursor = '';
  let prevUserSelect = '';
  let latestDropTarget: TabDropTarget | null = null;

  const cleanup = () => {
    if (finished) return;
    finished = true;
    document.removeEventListener('pointermove', onPointerMove);
    document.removeEventListener('pointerup', onPointerUp);
    document.removeEventListener('pointercancel', onCancel);
    window.removeEventListener('keydown', onKeyDown);
    window.removeEventListener('blur', onCancel);
    if (activated) {
      document.body.style.cursor = prevCursor;
      document.body.style.userSelect = prevUserSelect;
      setActiveDrag(null);
      input.onDragActiveChange?.(null);
    }
    if (activeCancelFn === onCancel) {
      activeCancelFn = null;
    }
  };

  const onCancel = () => {
    cleanup();
  };

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      cleanup();
    }
  };

  const onPointerMove = (event: PointerEvent) => {
    if (finished || event.pointerId !== input.pointerId) return;
    const dx = event.clientX - input.startX;
    const dy = event.clientY - input.startY;
    if (!activated) {
      if (Math.hypot(dx, dy) < TAB_DRAG_THRESHOLD_PX) return;
      activated = true;
      prevCursor = document.body.style.cursor;
      prevUserSelect = document.body.style.userSelect;
      document.body.style.cursor = 'grabbing';
      document.body.style.userSelect = 'none';
      input.onDragActiveChange?.({
        tabId: input.tabId,
        fromPane: input.fromPane,
      });
    }

    latestDropTarget = resolveTabDropTarget(
      event.clientX,
      event.clientY,
      input.fromPane,
    );
    setActiveDrag({
      tabId: input.tabId,
      tabTitle: input.tabTitle,
      tabKind: input.tabKind,
      fromPane: input.fromPane,
      pointerX: event.clientX,
      pointerY: event.clientY,
      dropTarget: latestDropTarget,
    });
  };

  const onPointerUp = (event: PointerEvent) => {
    if (finished || event.pointerId !== input.pointerId) return;
    const committedTarget = activated
      ? (resolveTabDropTarget(event.clientX, event.clientY, input.fromPane) ??
        latestDropTarget)
      : null;
    cleanup();
    if (committedTarget) {
      input.onCommitDrop(committedTarget, input.fromIndex);
    }
  };

  activeCancelFn = onCancel;
  document.addEventListener('pointermove', onPointerMove);
  document.addEventListener('pointerup', onPointerUp);
  document.addEventListener('pointercancel', onCancel);
  window.addEventListener('keydown', onKeyDown);
  window.addEventListener('blur', onCancel);

  return {
    wasDragged: () => activated,
  };
}
