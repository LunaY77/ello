import type { PrefsStore } from './store';

export const prefsSelectors = {
  theme: (state: PrefsStore) => state.theme,
  fontSize: (state: PrefsStore) => state.fontSize,
  sidebar: (state: PrefsStore) => state.sidebar,
  connection: (state: PrefsStore) => state.connection,
  notifications: (state: PrefsStore) => state.notifications,
};
