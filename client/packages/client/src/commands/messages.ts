/** 共享代码产出的全部用户可见文字的键；文案由各端按 key 提供。 */
export const messageKeys = [
  'disabled.not-connected',
  'disabled.no-session',
  'disabled.running',
  'invalid.session-id',
  'invalid.title-length',
  'effort.default',
  'effort.off',
  'effort.minimal',
  'effort.low',
  'effort.medium',
  'effort.high',
  'effort.xhigh',
  'delete.confirm.title',
  'delete.confirm.body',
  'delete.confirm.action',
  'rename.done',
  'delete.interrupt-timeout',
  // TODO(session-ops)：rewind、fork、export 的键；TODO(memory)：disabled.memory-off。
] as const;

export type MessageKey = (typeof messageKeys)[number];

export interface Message {
  key: MessageKey;
  params?: Readonly<Record<string, string | number>>;
}

export function message(key: MessageKey, params?: Message['params']): Message {
  return params === undefined ? { key } : { key, params };
}
