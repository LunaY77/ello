import type { PrefsStore } from './store';

export const prefsSelectors = {
  theme: (state: PrefsStore) => state.theme,
  accent: (state: PrefsStore) => state.accent,
  locale: (state: PrefsStore) => state.locale,
  fontSize: (state: PrefsStore) => state.fontSize,
  sidebar: (state: PrefsStore) => state.sidebar,
  rightPanel: (state: PrefsStore) => state.rightPanel,
  connection: (state: PrefsStore) => state.connection,
  notifications: (state: PrefsStore) => state.notifications,
};
