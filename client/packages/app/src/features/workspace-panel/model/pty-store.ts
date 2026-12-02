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

export interface PtyStore {
  sessions: PtySessionGroup[];
  activeSessionId: string | null;
  addSession: () => string;
  selectSession: (sessionId: string) => void;
  setActivePane: (sessionId: string, paneId: string) => void;
  splitActiveSession: (direction: 'horizontal' | 'vertical') => void;
  closePane: (sessionId: string, paneId: string) => void;
  closeSession: (sessionId: string) => void;
  setPaneActiveProcess: (
    sessionId: string,
    paneId: string,
    active: boolean,
    processLabel?: string,
  ) => void;
  reset: (options?: { empty?: boolean; activeProcess?: boolean }) => void;
}

let sessionSeq = 1;
let paneSeq = 1;

function makeInitialSession(activeProcess = false): PtySessionGroup {
  return {
    id: 'term-1',
    name: 'Terminal 1',
    split: 'none',
    activePaneId: 'pane-1',
    panes: [
      {
        id: 'pane-1',
        title: 'zsh',
        hasActiveProcess: activeProcess,
        processLabel: activeProcess ? 'pnpm dev' : undefined,
      },
    ],
  };
}

/** 管理底部 PTY 抽屉的多终端标签、水平/垂直分屏与活跃进程状态。 */
export const usePtyStore = create<PtyStore>((set) => ({
  sessions: [makeInitialSession(false)],
  activeSessionId: 'term-1',

  addSession: () => {
    sessionSeq += 1;
    paneSeq += 1;
    const id = `term-${sessionSeq}`;
    const paneId = `pane-${paneSeq}`;
    const next: PtySessionGroup = {
      id,
      name: `Terminal ${sessionSeq}`,
      split: 'none',
      activePaneId: paneId,
      panes: [{ id: paneId, title: 'zsh', hasActiveProcess: false }],
    };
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

  splitActiveSession: (direction) => {
    set((state) => {
      const targetId = state.activeSessionId ?? state.sessions[0]?.id;
      if (!targetId) {
        sessionSeq += 1;
        paneSeq += 1;
        const p1 = `pane-${paneSeq}`;
        paneSeq += 1;
        const p2 = `pane-${paneSeq}`;
        const created: PtySessionGroup = {
          id: `term-${sessionSeq}`,
          name: `Terminal ${sessionSeq}`,
          split: direction,
          activePaneId: p2,
          panes: [
            { id: p1, title: 'zsh', hasActiveProcess: false },
            { id: p2, title: 'zsh', hasActiveProcess: false },
          ],
        };
        return {
          sessions: [created],
          activeSessionId: created.id,
        };
      }
      return {
        sessions: state.sessions.map((s) => {
          if (s.id !== targetId) return s;
          if (s.panes.length >= 2) {
            return { ...s, split: direction };
          }
          paneSeq += 1;
          const newPaneId = `pane-${paneSeq}`;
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

  reset: (options) => {
    sessionSeq = 1;
    paneSeq = 1;
    if (options?.empty) {
      set({ sessions: [], activeSessionId: null });
      return;
    }
    set({
      sessions: [makeInitialSession(Boolean(options?.activeProcess))],
      activeSessionId: 'term-1',
    });
  },
}));
