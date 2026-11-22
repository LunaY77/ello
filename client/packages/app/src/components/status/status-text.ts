/** 会话的运行状态：空闲、运行中、上次运行失败、上次运行被打断。 */
export type RunStatus = 'idle' | 'running' | 'failed' | 'interrupted';

export const STATUS_TEXT: Record<RunStatus, string> = {
  idle: '',
  running: '运行中',
  failed: '上次运行失败',
  interrupted: '上次运行被打断',
};
