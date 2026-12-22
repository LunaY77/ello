import type { LocalizedText } from '@/hooks/use-i18n';

export const BOT_INFO_COPY = {
  statusRunning: { zh: '运行中', en: 'Running' },
  statusPaused: { zh: '已暂停', en: 'Paused' },
  statusIdle: { zh: '空闲', en: 'Idle' },
  statusNeedsYou: (count: number): LocalizedText => ({
    zh: `${String(count)} 项待你处理`,
    en: `${String(count)} needs you`,
  }),
  statusIdleAutomations: (count: number): LocalizedText => ({
    zh: `空闲 · ${String(count)} 条自动化运行中`,
    en: `Idle · ${String(count)} active automations`,
  }),
  linkedProjectsNone: { zh: '无', en: 'None' },
  projectsEmpty: {
    zh: '暂无可关联项目',
    en: 'No projects available',
  },
  connectorsEmpty: {
    zh: '暂无已配置连接器',
    en: 'No connectors configured',
  },
  memoryIndexToggle: { zh: 'MEMORY.md 索引', en: 'MEMORY.md index' },
  memoryIndexHide: { zh: '收起索引', en: 'Hide index' },
  memoryIndexEmpty: { zh: '索引为空', en: 'Index is empty' },
  memoryTidyNow: { zh: '手动整理', en: 'Tidy now' },
  memoryTidying: { zh: '整理中…', en: 'Tidying…' },
  memoryUndoLast: { zh: '撤回上次整理', en: 'Undo last tidy' },
  memoryUndoing: { zh: '撤回中…', en: 'Undoing…' },
  memoryNewTopic: { zh: '新建', en: 'New' },
  memoryBackToList: { zh: '返回记忆列表', en: 'Back to topics' },
  memoryCandidatesTitle: (count: number): LocalizedText => ({
    zh: `待确认候选记忆 (${String(count)})`,
    en: `Suggested memories (${String(count)})`,
  }),
  memoryApprove: { zh: '批准', en: 'Approve' },
  memoryDismiss: { zh: '忽略', en: 'Dismiss' },
  memoryCandidateApproved: {
    zh: '已批准并写入记忆主题',
    en: 'Memory candidate approved',
  },
  memoryCandidateDismissed: {
    zh: '已忽略该候选记忆',
    en: 'Memory candidate dismissed',
  },
  memoryTidyDoneToast: (scanned: number, changes: number): LocalizedText => ({
    zh: `记忆整理完成：扫描 ${String(scanned)} 个会话，变更 ${String(changes)} 项`,
    en: `Memory tidy complete: ${String(scanned)} sessions scanned, ${String(changes)} changes`,
  }),
  memoryTidyFailedToast: {
    zh: '记忆整理失败',
    en: 'Memory tidy failed',
  },
  memoryUndoDoneToast: {
    zh: '已撤回上次记忆整理',
    en: 'Undid last memory tidy',
  },
  memoryTidySummary: (scanned: number, changes: number): LocalizedText => ({
    zh: `上次整理：扫描 ${String(scanned)} 个会话 · 变更 ${String(changes)} 项`,
    en: `Last tidy: ${String(scanned)} sessions · ${String(changes)} changes`,
  }),
  memoryTidyUndoneLabel: {
    zh: '上次整理已撤回',
    en: 'Last tidy undone',
  },
  memoryManualBadge: { zh: '手动保护', en: 'Manual' },
  memoryManualLockLabel: { zh: '手动维护保护', en: 'Manual protection' },
  memoryTopicNameLabel: { zh: '主题文件名', en: 'Topic slug' },
  memoryTopicNamePlaceholder: {
    zh: '例如 release-checklist',
    en: 'e.g. release-checklist',
  },
  memoryTopicTypeLabel: { zh: '类型', en: 'Type' },
  memoryTopicDescLabel: { zh: '摘要说明', en: 'Description' },
  memoryTopicDescPlaceholder: {
    zh: '一句话概括该记忆主题用途（1-120 字）',
    en: 'Short summary for MEMORY.md index (1-120 chars)',
  },
  memoryTopicBodyLabel: { zh: '正文（Markdown）', en: 'Content (Markdown)' },
  memoryTopicBodyPlaceholder: {
    zh: '记录需要跨会话持久保留的事实、偏好或约定…',
    en: 'Write durable facts, conventions, or preferences…',
  },
  memoryEdit: { zh: '编辑', en: 'Edit' },
  memorySave: { zh: '保存', en: 'Save' },
  memorySaving: { zh: '保存中…', en: 'Saving…' },
  memorySavedToast: { zh: '记忆主题已保存', en: 'Memory topic saved' },
  memoryInvalidSlug: {
    zh: '主题名仅允许小写字母、数字、连字符或下划线（如 code-style）',
    en: 'Use lowercase letters, digits, hyphens, or underscores (e.g. code-style)',
  },
  memoryRequiredFields: {
    zh: '请填写摘要说明与正文内容',
    en: 'Description and content are required',
  },
  memoryLoadingDetail: {
    zh: '正在读取记忆内容…',
    en: 'Loading topic…',
  },
} as const satisfies Record<
  string,
  LocalizedText | ((...args: never[]) => LocalizedText)
>;
