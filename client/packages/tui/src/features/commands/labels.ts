import type { Message, MessageKey } from '@ello/client';

import { formatAgo } from '@/lib/text/format';

/** 命令的英文标题、说明、参数提示与执行中的状态文案，按命令 id 索引。 */
export interface CommandLabel {
  title: string;
  description: string;
  /** `/` 补全中以 muted 显示的参数提示。 */
  args?: string;
  /** 执行中状态行的文案（`<spinner> Forking…`）。 */
  progress: string;
}

export const COMMAND_LABELS: Record<string, CommandLabel> = {
  'session.new': {
    title: 'New session',
    description: 'Start a fresh conversation in this directory',
    progress: 'Starting a new session',
  },
  'session.resume': {
    title: 'Resume',
    description: 'Open an earlier session',
    args: '[session id]',
    progress: 'Opening',
  },
  'session.model': {
    title: 'Model',
    description: 'Switch the model of this session',
    args: '[model]',
    progress: 'Switching model',
  },
  'session.effort': {
    title: 'Effort',
    description: 'Set the reasoning effort',
    args: '[level]',
    progress: 'Setting effort',
  },
  'session.compact': {
    title: 'Compact',
    description: 'Summarise the conversation to free context',
    progress: 'Compacting',
  },
  'session.rewind': {
    title: 'Rewind',
    description: 'Go back to before one of your messages',
    progress: 'Rewinding',
  },
  'session.fork': {
    title: 'Fork',
    description: 'Continue in a copy of this session',
    progress: 'Forking',
  },
  'session.export': {
    title: 'Export',
    description: 'Save the conversation to a file',
    args: '[markdown|jsonl] [path]',
    progress: 'Exporting',
  },
  'session.rename': {
    title: 'Rename',
    description: 'Change the session title',
    args: '[title]',
    progress: 'Renaming',
  },
  'session.delete': {
    title: 'Delete',
    description: 'Delete this session',
    progress: 'Deleting',
  },
  'tui.help': {
    title: 'Help',
    description: 'Shortcuts and commands',
    progress: 'Opening help',
  },
  'tui.theme': {
    title: 'Theme',
    description: 'Switch between the dark and light theme',
    args: '[dark|light]',
    progress: 'Switching theme',
  },
  'tui.quit': { title: 'Quit', description: 'Exit ello', progress: 'Exiting' },
};

const MESSAGES: Record<MessageKey, string> = {
  'disabled.not-connected': 'Not connected',
  'disabled.no-session': 'No session is open',
  'disabled.running': 'Wait for the current run to finish',
  'disabled.no-rewind-target': 'No message to rewind to yet',
  'invalid.session-id': 'Session ids are 32 hexadecimal characters',
  'invalid.title-length': 'Titles are 1 to {max} characters',
  'effort.default': 'Default',
  'effort.off': 'Off',
  'effort.minimal': 'Minimal',
  'effort.low': 'Low',
  'effort.medium': 'Medium',
  'effort.high': 'High',
  'effort.xhigh': 'Extra high',
  'effort.max': 'Max',
  'export.markdown': 'Markdown',
  'export.jsonl': 'JSON Lines',
  'rewind.confirm.title': 'Rewind to before this message?',
  'rewind.confirm.body': 'Files on disk are not restored.',
  'rewind.confirm.action': 'rewind',
  'delete.confirm.title': 'Delete "{title}"?',
  'delete.confirm.body': 'This cannot be undone.',
  'delete.confirm.action': 'delete',
  'fork.done': 'Forked from {from}',
  'export.done': 'Exported to {location} ({bytes})',
  'rename.done': 'Renamed to {title}',
  'delete.interrupt-timeout':
    'The run did not stop within 10s; the session was not deleted',
};

/** 共享命令产出的 Message 的英文文案；`bytes` 参数显示为 kB。 */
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

export function label(id: string): CommandLabel {
  return COMMAND_LABELS[id] ?? { title: id, description: '', progress: id };
}

const ISO_TIME = /^\d{4}-\d\d-\d\dT\d\d:\d\d/;

/** 选项的标题与说明：Message 经文案表渲染；ISO 时间显示为相对时间。 */
export const optionText = (value: string | Message | undefined): string => {
  if (value === undefined) return '';
  if (typeof value !== 'string') return messageText(value);
  return ISO_TIME.test(value) ? formatAgo(new Date(value)) : value;
};
