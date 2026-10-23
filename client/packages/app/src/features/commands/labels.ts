import type { Message, MessageKey } from '@ello/client';

/** 命令的标题、说明与参数提示，按命令 id 索引。 */
export interface CommandLabel {
  title: string;
  description: string;
  /** `/` 补全中以 muted 显示的参数提示。 */
  args?: string;
}

export const COMMAND_LABELS: Record<string, CommandLabel> = {
  'session.new': {
    title: '新会话',
    description: '在当前执行目录开始新会话，沿用模型与思考强度',
  },
  'session.resume': {
    title: '打开会话',
    description: '打开另一个会话',
    args: '[会话 ID]',
  },
  'session.model': {
    title: '切换模型',
    description: '从下一条消息起使用另一个模型',
    args: '[模型]',
  },
  'session.effort': {
    title: '思考强度',
    description: '设置模型的推理强度',
    args: '[档位]',
  },
  'session.compact': {
    title: '压缩上下文',
    description: '把对话总结为摘要，腾出上下文',
  },
  'session.rewind': {
    title: '回退',
    description: '回到某条消息之前，在新会话中重新编辑',
  },
  'session.fork': { title: '分叉', description: '在当前会话的副本中继续' },
  'session.export': {
    title: '导出',
    description: '把对话保存为文件',
    args: '[markdown|jsonl]',
  },
  'session.rename': {
    title: '重命名',
    description: '修改会话标题',
    args: '[标题]',
  },
  'session.delete': { title: '删除', description: '删除当前会话' },
};

const MESSAGES: Record<MessageKey, string> = {
  'disabled.not-connected': '未连接',
  'disabled.no-session': '没有打开的会话',
  'disabled.running': '运行结束后才能执行',
  'disabled.no-rewind-target': '还没有可以回退到的消息',
  'invalid.session-id': '会话 ID 是 32 位十六进制字符',
  'invalid.title-length': '标题为 1 到 {max} 个字符',
  'effort.default': '默认',
  'effort.off': '关闭',
  'effort.minimal': '最低',
  'effort.low': '低',
  'effort.medium': '中',
  'effort.high': '高',
  'effort.xhigh': '更高',
  'effort.max': '最高',
  'export.markdown': 'Markdown',
  'export.jsonl': 'JSONL',
  'rewind.confirm.title': '回退到这条消息之前',
  'rewind.confirm.body':
    '将以这条消息之前的对话新建一个会话，原会话保持不变。执行目录中的文件不会恢复。',
  'rewind.confirm.action': '回退',
  'delete.confirm.title': '删除会话“{title}”',
  'delete.confirm.body': '删除后无法恢复。',
  'delete.confirm.action': '删除',
  'fork.done': '已分叉为新会话（来自“{from}”）',
  'export.done': '已导出到 {location}（{bytes}）',
  'rename.done': '已重命名为“{title}”',
  'delete.interrupt-timeout': '会话未能停止，请稍后重试',
};

/** 共享命令产出的 Message 的中文文案；`bytes` 参数显示为 kB/MB。 */
export function messageText(message: Message): string {
  const template = MESSAGES[message.key] ?? message.key;
  return template.replace(/\{(\w+)\}/g, (_, name: string) => {
    const value = message.params?.[name];
    if (value === undefined) return `{${name}}`;
    if (name === 'bytes' && typeof value === 'number')
      return formatBytes(value);
    return String(value);
  });
}

export function formatBytes(bytes: number): string {
  if (bytes < 1000) return `${bytes} B`;
  if (bytes < 1_000_000) return `${(bytes / 1000).toFixed(1)} kB`;
  return `${(bytes / 1_000_000).toFixed(1)} MB`;
}

export function commandLabel(id: string): CommandLabel {
  return COMMAND_LABELS[id] ?? { title: id, description: '' };
}

export function text(value: string | Message): string {
  return typeof value === 'string' ? value : messageText(value);
}
