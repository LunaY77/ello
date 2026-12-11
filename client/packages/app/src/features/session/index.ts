export {
  Composer,
  GroupComposer,
  SessionComposer,
  type ComposerProps,
  type GroupComposerProps,
  type GroupComposerSubmitMeta,
  type SessionComposerProps,
} from './components/composer/Composer';
export {
  GroupRepliesPopover,
  type GroupRepliesPopoverProps,
} from './components/composer/GroupRepliesPopover';
export {
  NewSessionView,
  type NewSessionViewProps,
} from './components/NewSessionView';
export { SessionView } from './components/SessionView';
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
