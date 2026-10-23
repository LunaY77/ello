import type { PrefsStore } from './store';

export const prefsSelectors = {
  theme: (state: PrefsStore) => state.theme,
  fontSize: (state: PrefsStore) => state.fontSize,
  sidebar: (state: PrefsStore) => state.sidebar,
  collapsedGroups: (state: PrefsStore) => state.collapsedGroups,
  lastCwd: (state: PrefsStore) => state.lastCwd,
  lastSession: (state: PrefsStore) => state.lastSession,
  recentSessions: (state: PrefsStore) => state.recentSessions,
};
