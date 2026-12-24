export {
  Composer,
  SessionComposer,
  type ComposerProps,
  type SessionComposerProps,
} from './components/composer/Composer';
export {
  ContextPopover,
  type ContextPopoverProps,
} from './components/composer/ContextPopover';
export {
  ModelPickerPopover,
  type ModelPickerPopoverProps,
  type ModelSelection,
} from './components/composer/ModelPickerPopover';
export {
  DelegatedSessionPeekPane,
  LiveDelegationPeekPane,
  LiveDelegationPill,
  LiveDelegationPopover,
  mapApiDelegationToLiveItem,
  type DelegatedSessionPeekPaneProps,
  type LiveDelegationItem,
  type LiveDelegationPeekPaneProps,
  type LiveDelegationPillProps,
} from './components/delegation';
export {
  NewSessionView,
  type NewSessionViewProps,
} from './components/NewSessionView';
export { SessionView } from './components/SessionView';
export {
  resolveDefaultSessionWorkspace,
  resolveSessionContext,
  type DefaultSessionWorkspace,
} from './model/session-meta';
export {
  getTranscriptState,
  useTranscriptStore,
  type ProcessNoiseLevel,
} from './components/transcript/transcript-state';
export { Markdown } from './components/transcript/Markdown';
export {
  abortActiveSideChatFlight,
  bindSideChatHostSignal,
  buildSideChatMergeSummary,
  buildSideChatReply,
  clearActiveSideChatFlight,
  detectSideChatApprovalCommand,
  getActiveSideChatFlight,
  getSideChatState,
  isSideChatMounted,
  promoteSideChatFlightToStreaming,
  registerSideChatMount,
  setActiveSideChatFlight,
  streamTextIntoSideChat,
  useSideChatStore,
  type EnsureSideChatInput,
  type MergedSideChatReceipt,
  type SideChatActiveFlight,
  type SideChatApproval,
  type SideChatLaunchStatus,
  type SideChatMergeMode,
  type SideChatModelOverride,
  type SideChatStatus,
  type SideChatThread,
  type SideChatTurn,
} from './components/transcript/side-chat-store';
