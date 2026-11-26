export { shellSelectors } from './selectors';
export { getShellState, useShellStore, type ShellStore } from './store';
export type {
  ConnectionPhase,
  ConnectionView,
  OfflineReason,
} from './slices/connection/initial-state';
export type { Draft, DraftItem } from './slices/drafts/initial-state';
export type { Outgoing } from './slices/outgoing/initial-state';
