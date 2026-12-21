/**
 * ItemDetailView 本地双语文案表：
 * 收敛工作项时间线提问卡、单吸底答复栏、附件上传预览与完成门禁提示，
 * 避免跨功能共享字典修改引发多通道合并冲突。
 */
export const ITEM_DETAIL_COPY = {
  askSuperseded: {
    zh: '已被新提问取代',
    en: 'Superseded by newer question',
  },
  askVoided: {
    zh: '提问已作废',
    en: 'Question voided',
  },
  askAlreadyHandled: {
    zh: '该问题已在其他端处理，已自动刷新最新状态。',
    en: 'This question was already handled; refreshed to latest state.',
  },
  otherFocusReply: {
    zh: '其他…',
    en: 'Other…',
  },
  openEndedReplyAction: {
    zh: '在下方输入答复或附上文件…',
    en: 'Type your answer or attach files below…',
  },
  reattachReplyTarget: {
    zh: '答复此提问',
    en: 'Reply to question',
  },
  plainCommentPlaceholder: {
    zh: '发表普通评论（保留待你处理状态）…',
    en: 'Add plain comment (keeps Needs you open)…',
  },
  dependsOnLabel: {
    zh: '前置依赖',
    en: 'Depends on',
  },
  blockedByLabel: {
    zh: '受阻于',
    en: 'Blocked by',
  },
  forceDoneBanner: {
    zh: '完成门禁未满足，填写原因可强制标记完成：',
    en: 'Closing gate unmet. Provide a reason to force done:',
  },
  forceDoneReasonPlaceholder: {
    zh: '输入强制完成原因…',
    en: 'Reason for forcing done…',
  },
  forceDoneConfirm: {
    zh: '强制完成',
    en: 'Force done',
  },
  cancelAction: {
    zh: '取消',
    en: 'Cancel',
  },
  uploadingAttachment: {
    zh: '正在上传附件…',
    en: 'Uploading attachment…',
  },
  removeAttachment: {
    zh: '移除附件',
    en: 'Remove attachment',
  },
  downloadAttachment: {
    zh: '下载附件',
    en: 'Download attachment',
  },
  closePreview: {
    zh: '关闭图片预览',
    en: 'Close image preview',
  },
  pausedTag: {
    zh: '已暂停',
    en: 'Paused',
  },
  recommendedBadge: {
    zh: '推荐',
    en: 'Recommended',
  },
  multiSelectBadge: {
    zh: '可多选',
    en: 'Multi-select',
  },
  multiSelectConfirm: {
    zh: '确认提交',
    en: 'Confirm',
  },
  multiSelectAddNote: {
    zh: '补充说明…',
    en: 'Add note…',
  },
} as const;
