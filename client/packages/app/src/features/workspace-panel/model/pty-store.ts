import { create } from 'zustand';

export type PtySplitDirection = 'none' | 'horizontal' | 'vertical';

export interface PtyPaneState {
  id: string;
  title: string;
  hasActiveProcess: boolean;
  processLabel?: string;
}

export interface PtySessionGroup {
  id: string;
  name: string;
  split: PtySplitDirection;
  panes: PtyPaneState[];
  activePaneId: string;
}

export const MAX_PANES_PER_TAB = 4;

export interface PtyStore {
  sessions: PtySessionGroup[];
  activeSessionId: string | null;
  ensureSession: (sessionId: string, name?: string) => PtySessionGroup;
  addSession: () => string;
  selectSession: (sessionId: string) => void;
  setActivePane: (sessionId: string, paneId: string) => void;
  splitSession: (
    sessionId: string,
    direction: 'horizontal' | 'vertical',
  ) => void;
  splitActiveSession: (direction: 'horizontal' | 'vertical') => void;
  closePane: (sessionId: string, paneId: string) => void;
  closeSession: (sessionId: string) => void;
  setPaneActiveProcess: (
    sessionId: string,
    paneId: string,
    active: boolean,
    processLabel?: string,
  ) => void;
  hasActiveProcessInSession: (sessionId: string) => boolean;
  reset: (options?: {
    empty?: boolean;
    activeProcess?: boolean;
    sessionId?: string;
    panes?: number;
    split?: PtySplitDirection;
  }) => void;
}

let sessionSeq = 1;
let paneSeq = 1;

function makeSession(
  id: string,
  name: string,
  options?: {
    activeProcess?: boolean;
    panes?: number;
    split?: PtySplitDirection;
  },
): PtySessionGroup {
  const count = Math.max(1, Math.min(MAX_PANES_PER_TAB, options?.panes ?? 1));
  const panes: PtyPaneState[] = [];
  for (let i = 0; i < count; i += 1) {
    const pid = i === 0 && id === 'terminal:1' ? 'pane-1' : `pane-${++paneSeq}`;
    panes.push({
      id: pid,
      title: 'zsh',
      hasActiveProcess: i === 0 && Boolean(options?.activeProcess),
      processLabel: i === 0 && options?.activeProcess ? 'pnpm dev' : undefined,
    });
  }
  const split: PtySplitDirection =
    count > 1
      ? options?.split && options.split !== 'none'
        ? options.split
        : 'horizontal'
      : 'none';
  return {
    id,
    name,
    split,
    activePaneId: panes[0]?.id ?? 'pane-1',
    panes,
  };
}

/** 管理外层 Terminal Tab 对应的分屏窗格树（1–4 Pane）与活跃进程状态。 */
export const usePtyStore = create<PtyStore>((set, get) => ({
  sessions: [makeSession('terminal:1', 'Terminal 1')],
  activeSessionId: 'terminal:1',

  ensureSession: (sessionId, name) => {
    const existing = get().sessions.find((s) => s.id === sessionId);
    if (existing) return existing;
    const created = makeSession(
      sessionId,
      name || `Terminal ${String(get().sessions.length + 1)}`,
    );
    set((state) => ({
      sessions: [...state.sessions, created],
      activeSessionId: sessionId,
    }));
    return created;
  },

  addSession: () => {
    sessionSeq += 1;
    const id = `terminal:${String(sessionSeq)}`;
    const next = makeSession(id, `Terminal ${String(sessionSeq)}`);
    set((state) => ({
      sessions: [...state.sessions, next],
      activeSessionId: id,
    }));
    return id;
  },

  selectSession: (sessionId) => {
    set({ activeSessionId: sessionId });
  },

  setActivePane: (sessionId, paneId) => {
    set((state) => ({
      sessions: state.sessions.map((s) =>
        s.id === sessionId ? { ...s, activePaneId: paneId } : s,
      ),
    }));
  },

  splitSession: (sessionId, direction) => {
    set((state) => {
      const target = state.sessions.find((s) => s.id === sessionId);
      if (!target) {
        const created = makeSession(sessionId, 'Terminal 1', {
          panes: 2,
          split: direction,
        });
        return {
          sessions: [...state.sessions, created],
          activeSessionId: sessionId,
        };
      }
      return {
        sessions: state.sessions.map((s) => {
          if (s.id !== sessionId) return s;
          if (s.panes.length >= MAX_PANES_PER_TAB) {
            return { ...s, split: direction };
          }
          paneSeq += 1;
          const newPaneId = `pane-${String(paneSeq)}`;
          return {
            ...s,
            split: direction,
            activePaneId: newPaneId,
            panes: [
              ...s.panes,
              { id: newPaneId, title: 'zsh', hasActiveProcess: false },
            ],
          };
        }),
      };
    });
  },

  splitActiveSession: (direction) => {
    const state = get();
    const targetId =
      state.activeSessionId ?? state.sessions[0]?.id ?? 'terminal:1';
    state.splitSession(targetId, direction);
  },

  closePane: (sessionId, paneId) => {
    set((state) => {
      const nextSessions: PtySessionGroup[] = [];
      for (const s of state.sessions) {
        if (s.id !== sessionId) {
          nextSessions.push(s);
          continue;
        }
        const remaining = s.panes.filter((p) => p.id !== paneId);
        if (remaining.length === 0) continue;
        nextSessions.push({
          ...s,
          split: remaining.length > 1 ? s.split : 'none',
          panes: remaining,
          activePaneId:
            s.activePaneId === paneId
              ? (remaining[0]?.id ?? '')
              : s.activePaneId,
        });
      }
      const stillActive = nextSessions.some(
        (s) => s.id === state.activeSessionId,
      );
      return {
        sessions: nextSessions,
        activeSessionId: stillActive
          ? state.activeSessionId
          : (nextSessions[0]?.id ?? null),
      };
    });
  },

  closeSession: (sessionId) => {
    set((state) => {
      const nextSessions = state.sessions.filter((s) => s.id !== sessionId);
      const stillActive = nextSessions.some(
        (s) => s.id === state.activeSessionId,
      );
      return {
        sessions: nextSessions,
        activeSessionId: stillActive
          ? state.activeSessionId
          : (nextSessions[0]?.id ?? null),
      };
    });
  },

  setPaneActiveProcess: (sessionId, paneId, active, processLabel) => {
    set((state) => ({
      sessions: state.sessions.map((s) => {
        if (s.id !== sessionId) return s;
        return {
          ...s,
          panes: s.panes.map((p) =>
            p.id === paneId
              ? {
                  ...p,
                  hasActiveProcess: active,
                  processLabel: active ? processLabel : undefined,
                }
              : p,
          ),
        };
      }),
    }));
  },

  hasActiveProcessInSession: (sessionId) => {
    const target = get().sessions.find((s) => s.id === sessionId);
    return target ? target.panes.some((p) => p.hasActiveProcess) : false;
  },

  reset: (options) => {
    sessionSeq = 1;
    paneSeq = 1;
    if (options?.empty) {
      set({ sessions: [], activeSessionId: null });
      return;
    }
    const id = options?.sessionId ?? 'terminal:1';
    set({
      sessions: [
        makeSession(id, 'Terminal 1', {
          activeProcess: options?.activeProcess,
          panes: options?.panes,
          split: options?.split,
        }),
      ],
      activeSessionId: id,
    });
  },
}));
