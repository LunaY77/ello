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
  NewSessionView,
  type NewSessionViewProps,
} from './components/NewSessionView';
export { SessionHeader } from './components/SessionHeader';
export { SessionView } from './components/SessionView';
export {
  resolveDefaultSessionWorkspace,
  type DefaultSessionWorkspace,
} from './model/session-meta';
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
