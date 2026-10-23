/** 会话的运行状态：空闲、运行中、有排队输入、上次运行失败、上次运行被中断。 */
export type RunStatus =
  'idle' | 'running' | 'queued' | 'failed' | 'interrupted';

export const STATUS_TEXT: Record<RunStatus, string> = {
  idle: '',
  running: '运行中',
  queued: '有排队消息',
  failed: '上次运行失败',
  interrupted: '上次运行被中断',
};
