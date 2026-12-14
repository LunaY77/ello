export {
  AgyQuotaChip,
  type AgyQuotaChipProps,
} from './components/AgyQuotaChip';
export {
  AgyQuotaPopover,
  AgyQuotaPopoverPanel,
  type AgyQuotaPopoverPanelProps,
  type AgyQuotaPopoverProps,
  type QuotaDisplayMode,
} from './components/AgyQuotaPopover';
export { ConnectionBanner } from './components/ConnectionBanner';
export {
  ConnectionGate,
  RevokedUnauthorizedCard,
  type RevokedUnauthorizedCardProps,
} from './components/ConnectionGate';
export { ConnectionProvider } from './components/ConnectionProvider';
export {
  HostSwitcher,
  type HostSwitcherProps,
  type HostVisualStatus,
} from './components/HostSwitcher';
export { ShellStatus } from './components/ShellStatus';
export {
  ChangeSyncBridge,
  type ChangeListener,
} from './model/change-sync-bridge';
export {
  ConnectionSession,
  type ConnectionSessionOptions,
} from './model/connection-session';
export { useConnection, useConnectionSession, useShell } from './model/context';
export {
  desktopCredentials,
  webCredentials,
  type Credentials,
} from './model/credentials';
export {
  b64urlDecodeNoPad,
  b64urlEncodeNoPad,
  buildPairingExchangeMessage,
  computePublicKeyFingerprint,
  defaultClientDeviceName,
  detectClientDevicePlatform,
  exchangePairingLink,
  generatePairingChallenge,
  PairingVerificationError,
  parsePairingUri,
  sha256Hex,
  verifyPairingExchangeResponse,
  type ExchangePairingLinkOptions,
  type ParsedPairingUri,
  type PairingParseErrorCode,
  type PairingParseResult,
} from './model/pairing';
export { encodeQrMatrix, type QrMatrix } from './model/qr-svg';
export type { OutgoingMessageOptions } from './model/outgoing-body';
export { queryKeys } from './model/query-keys';
export {
  useAgyAuthStatus,
  useAgyQuota,
  useBootstrap,
  useBootstrapWorktrees,
  useBotDetail,
  useBotFolders,
  useBotMemory,
  useBotMemoryTidyRuns,
  useBots,
  useBotSoul,
  useCodeComments,
  useConnectors,
  useConnectorWhitelist,
  useDevices,
  useHarnesses,
  useHosts,
  useInbox,
  useObservabilityStatus,
  usePrimaryWorktreeId,
  useProjects,
  useProjectWorktrees,
  useResolvedWorkspaceFile,
  useSession,
  useSessionQueue,
  useSessions,
  useSettings,
  useSkills,
  useUsage,
  useWorkflowRuns,
  useWorkflows,
  useWorktreeFile,
  useWorktreeGitDiff,
  useWorktreeGitStatus,
  useWorktreePorts,
  useWorktreePrs,
  useWorktreeSearch,
  useWorktreeTerminals,
  useWorktreeTree,
} from './model/use-queries';
export {
  invalidateWorkItemQueries,
  useDoneRootItemsQuery,
  useExpandedChildrenQueries,
  useNeedsYouChildrenQuery,
  useWorkItemCommentsQuery,
  useWorkItemDetail,
  useWorkItemDetailQuery,
  useWorkItemInfiniteList,
  useWorkItemPendingInboxQueries,
  useWorkItemRealtimeSync,
  useWorkItemRootsQuery,
  useWorkItems,
  useWorkItemSseSync,
  workItemKeys,
  workItemQueryKeys,
  type WorkItemScope,
} from './model/work-item-queries';
