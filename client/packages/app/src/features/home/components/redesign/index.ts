/**
 * Redesign 组件组 7（`Redesign/07-AllBotsCanvas`）统一出口。
 * 包含「所有 Bot」总览画布、顶部「等你处理」快捷区、单 Bot 泳道卡及纯逻辑辅助函数。
 */

export {
  computeVirtualLaneWindow,
  countAttentionItemsByBot,
  DEFAULT_INITIAL_EAGER_LANES,
  DEFAULT_VIRTUAL_ROOT_MARGIN,
  deriveBotLaneStatus,
  findDuplicateAttentionItemIds,
  MAX_ATTENTION_SHORTCUTS,
  MAX_COLLAPSED_FOLDER_AVATARS,
  MAX_LANE_THUMBNAILS,
  selectAttentionShortcuts,
  selectLanePreviewSessions,
  shouldEagerlyMountLane,
  sortFolderGroups,
  summarizeCollapsedFolder,
  UNGROUPED_FOLDER_ID,
  type AllBotsAttentionShortcut,
  type AllBotsBotStatus,
  type AllBotsCanvasProps,
  type AllBotsConnectionState,
  type AllBotsFolderGroup,
  type AllBotsLaneModel,
  type AllBotsVirtualizationConfig,
  type AttentionShortcutSelection,
  type FolderCollapsedSummary,
  type LanePreviewSelection,
  type VirtualLaneWindow,
} from './all-bots-types';
export { AllBotsCanvas } from './AllBotsCanvas';
export {
  AttentionShortcutStrip,
  type AttentionShortcutStripProps,
} from './AttentionShortcutStrip';
export { BotSwimlaneCard, type BotSwimlaneCardProps } from './BotSwimlaneCard';
