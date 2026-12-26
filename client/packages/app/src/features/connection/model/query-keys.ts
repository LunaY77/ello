import type {
  HarnessId,
  InboxQuery,
  SessionQuery,
  UsageQuery,
} from '@/lib/api';

export const queryKeys = {
  health: () => ['health'] as const,
  bootstrap: () => ['bootstrap'] as const,
  settings: () => ['settings'] as const,
  globalRules: () => ['settings', 'global-rules'] as const,
  harnesses: () => ['harnesses'] as const,
  agyAuth: () => ['harnesses', 'agy', 'auth'] as const,
  agyQuota: () => ['harnesses', 'agy', 'quota'] as const,
  skills: (
    query: {
      harness_id?: HarnessId;
      bot_id?: string;
      project_id?: string;
      q?: string;
    } = {},
  ) => ['skills', query] as const,
  usage: (query: UsageQuery = {}) => ['usage', query] as const,
  observabilityStatus: () => ['observability', 'status'] as const,
  hosts: () => ['hosts'] as const,
  devices: () => ['devices'] as const,

  // Bots & Soul & Memory
  botsRoot: () => ['bots'] as const,
  bots: (
    query: { include_archived?: boolean; include_paused?: boolean } = {},
  ) => ['bots', query] as const,
  botDetail: (botId: string) => ['bot', botId] as const,
  botSoul: (botId: string) => ['bot', botId, 'soul'] as const,
  botMemory: (botId: string) => ['bot', botId, 'memory'] as const,
  botMemoryIndex: (botId: string) => ['bot', botId, 'memory-index'] as const,
  botPromptPreview: (botId: string) =>
    ['bot', botId, 'prompt-preview'] as const,
  botMemoryTopic: (botId: string, topic: string) =>
    ['bot', botId, 'memory', 'topic', topic] as const,
  botMemoryTidyRuns: (botId: string) =>
    ['bot', botId, 'memory', 'tidy-runs'] as const,

  // Bot Folders（左侧栏轻量单层文件夹分类）
  botFolders: () => ['bot-folders'] as const,

  // Projects & Worktrees
  projects: (query: { include_archived?: boolean } = {}) =>
    ['projects', query] as const,
  project: (pid: string) => ['project', pid] as const,
  projectRepos: (pid: string) => ['project', pid, 'repos'] as const,
  worktrees: (pid: string) => ['project', pid, 'worktrees'] as const,
  worktree: (wid: string) => ['worktree', wid] as const,
  worktreePorts: (wid: string) => ['worktree', wid, 'ports'] as const,

  // Lazy per-worktree dev tools
  worktreeTree: (wid: string, path = '') =>
    ['worktree', wid, 'tree', path] as const,
  worktreeFile: (wid: string, path: string) =>
    ['worktree', wid, 'file', path] as const,
  worktreeSearch: (
    wid: string,
    query: {
      mode?: string;
      q: string;
      case_sensitive?: boolean;
      whole_word?: boolean;
    },
  ) => ['worktree', wid, 'search', query] as const,
  worktreeGitStatus: (wid: string, repoPath = '') =>
    ['worktree', wid, 'git', 'status', repoPath] as const,
  worktreeGitDiff: (
    wid: string,
    query: {
      scope?: string;
      repo_path?: string;
      base_ref?: string;
      exclude_tests?: boolean;
      path?: string;
      include_hunks?: boolean;
    } = {},
  ) => ['worktree', wid, 'git', 'diff', query] as const,
  worktreePrs: (wid: string) => ['worktree', wid, 'prs'] as const,
  worktreeTerminals: (wid: string) => ['worktree', wid, 'terminals'] as const,

  // Sessions & Records & Queue
  sessionsRoot: () => ['sessions'] as const,
  sessions: (query: Omit<SessionQuery, 'cursor'> = {}) =>
    ['sessions', query] as const,
  session: (sid: string) => ['session', sid] as const,
  sessionPromptPreview: (sid: string) =>
    ['session', sid, 'prompt-preview'] as const,
  transcript: (sid: string) => ['transcript', sid] as const,
  sessionQueue: (sid: string) => ['session', sid, 'queue'] as const,
  sessionDelegations: (sid: string) => ['session', sid, 'delegations'] as const,

  // Code Comments
  codeCommentsRoot: () => ['code-comments'] as const,
  codeComments: (
    query: {
      session_id?: string;
      worktree_id?: string;
      status?: 'open' | 'sent' | 'resolved';
    } = {},
  ) => ['code-comments', query] as const,

  // Inbox, Automations, Connectors, Swarms
  inbox: (query: Omit<InboxQuery, 'cursor'> = {}) => ['inbox', query] as const,
  inboxItem: (itemId: string) => ['inbox', 'item', itemId] as const,
  automations: (
    query: { bot_id?: string; project_id?: string; enabled?: boolean } = {},
  ) => ['automations', query] as const,
  automationRuns: (automationId: string) =>
    ['automation', automationId, 'runs'] as const,
  connectorsRoot: () => ['connectors'] as const,
  connectors: (query: { kind?: string } = {}) => ['connectors', query] as const,
  connectorWhitelist: (cid: string) => ['connector', cid, 'whitelist'] as const,
  connectorBotAcl: (cid: string) => ['connector', cid, 'bot-acl'] as const,
  swarmTasks: (swarmId: string) => ['swarm', swarmId, 'tasks'] as const,
  swarmMessages: (swarmId: string) => ['swarm', swarmId, 'messages'] as const,
};
