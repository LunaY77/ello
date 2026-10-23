export { prefsSelectors } from './selectors';
export {
  getPrefsState,
  PREFS_KEY,
  usePrefsStore,
  type PrefsStore,
} from './store';
export { FONT_SIZE, type Theme } from './slices/appearance/initial-state';
export { RECENT_MAX, type RecentSession } from './slices/history/initial-state';
export { groupKey, SIDEBAR_WIDTH } from './slices/layout/initial-state';
