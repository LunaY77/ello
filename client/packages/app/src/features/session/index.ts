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
  buildSideChatMergeSummary,
  buildSideChatReply,
  detectSideChatApprovalCommand,
  getSideChatState,
  streamTextIntoSideChat,
  useSideChatStore,
  type EnsureSideChatInput,
  type MergedSideChatReceipt,
  type SideChatApproval,
  type SideChatMergeMode,
  type SideChatStatus,
  type SideChatThread,
  type SideChatTurn,
} from './components/transcript/side-chat-store';
