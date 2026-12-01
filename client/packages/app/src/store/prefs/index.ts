export { prefsSelectors } from './selectors';
export {
  getPrefsState,
  PREFS_KEY,
  usePrefsStore,
  type PrefsStore,
} from './store';
export {
  ACCENTS,
  FONT_SIZE,
  type Accent,
  type Theme,
} from './slices/appearance/initial-state';
export {
  DEFAULT_BASE_URL,
  type SavedConnection,
} from './slices/connection/initial-state';
export {
  NOTIFICATION_KINDS,
  type NotificationKind,
  type NotificationPrefs,
} from './slices/notifications/initial-state';
export {
  RIGHT_PANEL_WIDTH,
  SIDEBAR_WIDTH,
} from './slices/layout/initial-state';
