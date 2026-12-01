import type {
  CodeComment,
  CreateBotInput,
  CreateProjectInput,
  CreateWorkflowInput,
  SessionWorkbenchMeta,
  TerminalExecResult,
  WorkbenchBot,
  WorkbenchConnector,
  WorkbenchInboxItem,
  WorkbenchProject,
  WorkbenchSnapshot,
  WorkbenchWorkflow,
  WorkspaceDiffFile,
  WorkspaceDirEntry,
  WorkspaceDirListing,
  WorkspaceFile,
  WorkspacePr,
  WorkspaceTreeNode,
} from '../lib/api/workbench-types.ts';

interface RequestLike {
  method: string;
  path: string;
  query: URLSearchParams;
  body: unknown;
}

function jsonOk(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });
}

function jsonErr(status: number, code: string, message: string): Response {
  return jsonOk({ error: { code, message, details: {} } }, status);
}

const DEFAULT_FILES: Record<string, WorkspaceFile> = {
  'python/ello/agents/__init__.py': {
    path: 'python/ello/agents/__init__.py',
    language: 'python',
    modifiedLines: [44, 45, 46, 47, 48, 52],
    source: `"""Agent registry and tool resolution."""
from __future__ import annotations

from dataclasses import dataclass, field
from typing import Iterable

from .permissions import Permission, PermissionMode


@dataclass(slots=True)
class AgentEntry:
    handle: str
    role: str
    engine: str
    model: str
    tools: tuple[str, ...] = field(default_factory=tuple)
    projects: tuple[str, ...] = field(default_factory=tuple)
    enabled: bool = True


class AgentCatalog:
    """In-memory catalog of configured Bots and their active tools."""

    def __init__(self) -> None:
        self._entries: dict[str, AgentEntry] = {}

    def register(self, entry: AgentEntry) -> None:
        if entry.handle in self._entries:
            raise ValueError(f"duplicate bot handle: {entry.handle}")
        self._entries[entry.handle] = entry

    def get(self, handle: str) -> AgentEntry:
        try:
            return self._entries[handle]
        except KeyError as exc:
            raise LookupError(f"unknown bot: @{handle}") from exc

    def visible_to(self, project_id: str | None) -> list[AgentEntry]:
        return [
            entry
            for entry in self._entries.values()
            if entry.enabled
            and (project_id is None or project_id in entry.projects)
        ]

    def resolve(
        self, handle: str, mode: PermissionMode = PermissionMode.DEFAULT
    ) -> tuple[str, ...]:
        entry = self.get(handle)
        policy = Permission.for_mode(mode)
        return tuple(tool for tool in entry.tools if policy.allows(tool))

    def list_handles(self) -> Iterable[str]:
        return tuple(self._entries.keys())
`,
  },
  'python/ello/agents/permissions.py': {
    path: 'python/ello/agents/permissions.py',
    language: 'python',
    modifiedLines: [18, 19, 20, 21],
    source: `"""Permission policy for Bot tool execution."""
from __future__ import annotations

from enum import StrEnum

SAFE_READ_TOOLS = frozenset({"read", "glob", "grep", "web_search"})
WRITE_TOOLS = frozenset({"write", "edit", "browser", "terminal"})


class PermissionMode(StrEnum):
    ASK = "ask"
    DEFAULT = "default"
    TURBO = "turbo"


class Permission:
    def __init__(self, mode: PermissionMode) -> None:
        self.mode = mode
        self._allowlist = (
            SAFE_READ_TOOLS if mode is PermissionMode.ASK else SAFE_READ_TOOLS | WRITE_TOOLS
        )

    @classmethod
    def for_mode(cls, mode: PermissionMode) -> "Permission":
        return cls(mode)

    def allows(self, tool_name: str) -> bool:
        return tool_name in self._allowlist

    def requires_approval(self, tool_name: str) -> bool:
        if self.mode is PermissionMode.TURBO:
            return False
        return tool_name in WRITE_TOOLS
`,
  },
  'python/ello/agents/catalog.py': {
    path: 'python/ello/agents/catalog.py',
    language: 'python',
    modifiedLines: [],
    source: `"""Built-in agent loader and web search provider chain."""
from __future__ import annotations

DEFAULT_SEARCH_CHAIN = ("gemini-grounding", "deepseek")


def select_search_provider(available: set[str]) -> str | None:
    for provider in DEFAULT_SEARCH_CHAIN:
        if provider in available:
            return provider
    return None
`,
  },
  'python/ello/connectors/onebot.py': {
    path: 'python/ello/connectors/onebot.py',
    language: 'python',
    modifiedLines: [8, 9, 10, 11],
    source: `"""QQ OneBot v11 connector with forward/reverse WebSocket support."""
from __future__ import annotations

from dataclasses import dataclass


@dataclass(slots=True)
class OneBotConfig:
    endpoint: str = "ws://127.0.0.1:3001"
    mode: str = "forward"
    allow_reverse_fallback: bool = True
    whitelist_size: int = 12
`,
  },
  'python/ello/connectors/feishu.py': {
    path: 'python/ello/connectors/feishu.py',
    language: 'python',
    modifiedLines: [6, 7],
    source: `"""Feishu persistent WebSocket connector."""
from __future__ import annotations

from dataclasses import dataclass


@dataclass(slots=True)
class FeishuConfig:
    app_id: str = "cli_a7f31c9e2b"
    persistent_connection: bool = True
`,
  },
  'src/styles/tokens.css': {
    path: 'src/styles/tokens.css',
    language: 'css',
    modifiedLines: [3, 4],
    source: `:root {
  --surface-bg: #ffffff;
  --surface-sidebar: #f6f7f9;
  --accent-primary: #4f5bd5;
}
`,
  },
};

const DEFAULT_TREE: WorkspaceTreeNode[] = [
  { depth: 0, dir: 'python' },
  { depth: 1, dir: 'ello' },
  { depth: 2, dir: 'agents' },
  { depth: 3, file: 'python/ello/agents/__init__.py' },
  { depth: 3, file: 'python/ello/agents/permissions.py' },
  { depth: 3, file: 'python/ello/agents/catalog.py' },
  { depth: 2, dir: 'connectors' },
  { depth: 3, file: 'python/ello/connectors/onebot.py' },
  { depth: 3, file: 'python/ello/connectors/feishu.py' },
  { depth: 0, dir: 'src' },
  { depth: 1, dir: 'styles' },
  { depth: 2, file: 'src/styles/tokens.css' },
];

const DEFAULT_DIFFS: WorkspaceDiffFile[] = [
  {
    file: 'python/ello/agents/__init__.py',
    added: 6,
    deleted: 2,
    lines: [
      { kind: 'hunk', text: '@@ -42,8 +42,12 @@ class AgentCatalog:' },
      { kind: 'ctx', oldLine: 42, newLine: 42, text: '    def resolve(' },
      {
        kind: 'del',
        oldLine: 43,
        text: '        self, handle: str',
      },
      {
        kind: 'add',
        newLine: 43,
        text: '        self, handle: str, mode: PermissionMode = PermissionMode.DEFAULT',
      },
      {
        kind: 'ctx',
        oldLine: 44,
        newLine: 44,
        text: '    ) -> tuple[str, ...]:',
      },
      {
        kind: 'ctx',
        oldLine: 45,
        newLine: 45,
        text: '        entry = self.get(handle)',
      },
      { kind: 'del', oldLine: 46, text: '        return entry.tools' },
      {
        kind: 'add',
        newLine: 46,
        text: '        policy = Permission.for_mode(mode)',
      },
      {
        kind: 'add',
        newLine: 47,
        text: '        return tuple(tool for tool in entry.tools if policy.allows(tool))',
      },
    ],
  },
  {
    file: 'python/ello/agents/permissions.py',
    added: 4,
    deleted: 1,
    lines: [
      { kind: 'hunk', text: '@@ -15,6 +15,9 @@ class Permission:' },
      {
        kind: 'ctx',
        oldLine: 15,
        newLine: 15,
        text: '    def __init__(self, mode: PermissionMode) -> None:',
      },
      {
        kind: 'ctx',
        oldLine: 16,
        newLine: 16,
        text: '        self.mode = mode',
      },
      {
        kind: 'del',
        oldLine: 17,
        text: '        self._allowlist = SAFE_READ_TOOLS | WRITE_TOOLS',
      },
      {
        kind: 'add',
        newLine: 17,
        text: '        self._allowlist = (',
      },
      {
        kind: 'add',
        newLine: 18,
        text: '            SAFE_READ_TOOLS if mode is PermissionMode.ASK else SAFE_READ_TOOLS | WRITE_TOOLS',
      },
      { kind: 'add', newLine: 19, text: '        )' },
    ],
  },
];

const DEFAULT_PRS: WorkspacePr[] = [
  {
    number: '128',
    title: {
      zh: 'refactor: 拆分连接器模块并收紧 AgentCatalog 权限过滤',
      en: 'refactor: split connector modules and harden AgentCatalog permissions',
    },
    authorBot: 'dev-lead',
    sourceBranch: 'refactor/5-connectors',
    targetBranch: 'master',
    status: 'open',
    checks: [
      'pytest tests/test_agents.py — 42 passed',
      'pytest tests/connectors -q — 24 passed',
    ],
  },
];

function defaultBots(): WorkbenchBot[] {
  return [
    {
      id: 'dev-lead',
      icon: 'code',
      color: 'indigo',
      avatar: 'preset:turtle',
      role: { zh: '代码开发与评审', en: 'Codes and reviews PRs' },
      status: 'running',
      enabled: true,
      engine: 'claude',
      model: 'Claude Opus 5.5',
      effort: 'medium',
      fast: false,
      perm: 'inherit',
      computer: 'local',
      projects: ['ello', 'ello-web'],
      skills: ['review', 'pr-sum'],
      tools: { web: true, browser: true, term: true },
      patrol: { on: true, every: '4h' },
      memTidy: { on: true },
      mute: false,
      notify: { ask: true, done: true, fail: true },
      soul: `# @dev-lead\n\n你是这个仓库的开发负责人。\n\n## 擅长\n- Python 后端与连接器\n- 代码评审：先指出风险，再给修改建议\n\n## 配合方式\n- 改动前先说明计划，超过 3 个文件时先确认\n- 推送、删除文件之前一定先征求同意\n- 回复保持简短，附上关键 \`diff\`\n`,
      memory: [
        {
          id: 'm1',
          text: {
            zh: '提交信息使用 Conventional Commits，中文描述。',
            en: 'Commit messages follow Conventional Commits, described in Chinese.',
          },
          date: '11-21',
        },
        {
          id: 'm2',
          text: {
            zh: 'ello 的测试命令是 pytest -q，CI 跑 Python 3.12。',
            en: 'ello tests run with pytest -q; CI uses Python 3.12.',
          },
          date: '11-24',
        },
        {
          id: 'm3',
          text: {
            zh: 'PR 默认合入 master，需要至少一位评审。',
            en: 'PRs target master and need at least one review.',
          },
          date: '11-27',
        },
      ],
    },
    {
      id: 'daily-brief',
      icon: 'news',
      color: 'cerulean',
      avatar: 'preset:owl',
      role: { zh: '整理每日技术早报', en: 'Writes the daily tech brief' },
      status: 'sched',
      meta: '08:00',
      enabled: true,
      engine: 'native',
      model: 'Ello Lite',
      effort: 'medium',
      fast: false,
      perm: 'default',
      computer: 'local',
      projects: [],
      skills: ['digest'],
      tools: { web: true, browser: false, term: false },
      patrol: { on: true, every: '24h' },
      memTidy: { on: true },
      mute: false,
      notify: { ask: true, done: true, fail: true },
      soul: `# @daily-brief\n\n每天早上整理一份技术早报。\n\n- 只收录过去 24 小时的内容\n- 每条一句话摘要 + 原文链接\n- 不超过 8 条\n`,
      memory: [
        {
          id: 'm4',
          text: {
            zh: '早报优先关注 Agent、前端工程和 Python 生态。',
            en: 'Prioritize agents, frontend engineering and the Python ecosystem.',
          },
          date: '11-18',
        },
      ],
    },
    {
      id: 'researcher',
      icon: 'telescope',
      color: 'iris',
      avatar: 'preset:fox',
      role: { zh: '深度调研与资料整理', en: 'Deep research and notes' },
      status: 'running',
      enabled: true,
      engine: 'agy',
      model: 'Gemini 4 Hydrogen',
      effort: 'high',
      fast: false,
      perm: 'ask',
      computer: 'local',
      projects: ['ello'],
      skills: ['digest'],
      tools: { web: true, browser: true, term: false },
      patrol: { on: false, every: '12h' },
      memTidy: { on: true },
      mute: false,
      notify: { ask: true, done: true, fail: true },
      soul: `# @researcher\n\n负责深度调研。\n\n- 先列出信息来源，再给结论\n- 区分事实和推测\n`,
      memory: [],
    },
    {
      id: 'qa-watch',
      icon: 'shield',
      color: 'jade',
      avatar: 'preset:shiba',
      role: { zh: '依赖与质量巡检', en: 'Watches deps and quality' },
      status: 'watch',
      enabled: true,
      engine: 'codex',
      model: 'GPT-5.5 Codex',
      effort: 'medium',
      fast: false,
      perm: 'default',
      computer: 'cloud',
      projects: ['ello', 'ello-web'],
      skills: ['audit'],
      tools: { web: true, browser: false, term: true },
      patrol: { on: true, every: '6h' },
      memTidy: { on: true },
      mute: false,
      notify: { ask: true, done: true, fail: true },
      soul: `# @qa-watch\n\n盯住依赖安全和测试质量。\n\n- 发现高危漏洞立即通知\n- 每周一出一份审计摘要\n`,
      memory: [],
    },
  ];
}

function defaultProjects(): WorkbenchProject[] {
  return [
    { id: 'ello', name: 'ello', path: '~/code/ello', defaultBot: 'dev-lead' },
    {
      id: 'ello-web',
      name: 'ello-web',
      path: '~/code/ello-web',
      defaultBot: 'dev-lead',
    },
  ];
}

function defaultInbox(): WorkbenchInboxItem[] {
  return [
    {
      id: 'in-push',
      kind: 'cmd',
      botId: 'dev-lead',
      minsAgo: 2,
      sessionId: 's-wt5',
      state: 'pending',
      title: { zh: '推送分支并创建 PR', en: 'Push branch and open a PR' },
      command:
        'git push origin refactor/5-connectors && gh pr create --base master',
    },
    {
      id: 'in-choice',
      kind: 'choice',
      botId: 'dev-lead',
      minsAgo: 9,
      sessionId: 's-wt5',
      state: 'pending',
      title: {
        zh: 'OneBot v11 默认连接模式？',
        en: 'Default connection mode for OneBot v11?',
      },
      options: [
        {
          id: 'a',
          label: {
            zh: '正向 WS 默认 + 兼容反向',
            en: 'Forward WS, reverse as fallback',
          },
          recommended: true,
        },
        {
          id: 'b',
          label: { zh: '仅反向 WS', en: 'Reverse WS only' },
        },
      ],
      selectedOption: 'a',
      note: '',
    },
    {
      id: 'in-fail',
      kind: 'fail',
      botId: 'daily-brief',
      minsAgo: 26,
      sessionId: 'home-daily-brief',
      state: 'pending',
      title: {
        zh: '每日技术早报发送到 QQ 超时',
        en: 'Daily tech brief timed out sending to QQ',
      },
    },
  ];
}

function defaultWorkflows(): WorkbenchWorkflow[] {
  return [
    {
      id: 'wf1',
      name: { zh: '每日技术早报', en: 'Daily tech brief' },
      days: 'everyDay',
      time: '08:00',
      botId: 'daily-brief',
      toConnector: 'qq',
      enabled: true,
      lastStatus: 'idle',
    },
    {
      id: 'wf2',
      name: { zh: 'PR 巡检', en: 'PR review sweep' },
      days: 'weekdays',
      time: '18:00',
      botId: 'dev-lead',
      toConnector: 'feishu',
      enabled: true,
      lastStatus: 'idle',
    },
    {
      id: 'wf3',
      name: { zh: '依赖安全审计', en: 'Dependency audit' },
      days: 'monday',
      time: '09:00',
      botId: 'qa-watch',
      toConnector: 'feishu',
      enabled: true,
      lastStatus: 'idle',
    },
  ];
}

function defaultConnectors(): WorkbenchConnector[] {
  return [
    {
      id: 'qq',
      name: { zh: 'QQ', en: 'QQ' },
      mark: 'QQ',
      kind: 'qq',
      connected: true,
      mode: 'forward',
      endpoint: 'ws://127.0.0.1:3001',
      whitelist: 12,
      allowBots: ['dev-lead', 'daily-brief', 'researcher'],
      defaultBot: 'dev-lead',
    },
    {
      id: 'feishu',
      name: { zh: '飞书', en: 'Feishu' },
      mark: '飞',
      kind: 'feishu',
      connected: true,
      appId: 'cli_a7f31c9e2b',
      whitelist: 5,
      allowBots: ['dev-lead', 'qa-watch'],
      defaultBot: 'dev-lead',
    },
  ];
}

/** 内存里的 v2 Workbench 领域 Mock 服务，挂载在 FakeBackend `/v1/workbench/*`。 */
export class FakeWorkbench {
  bots: WorkbenchBot[] = defaultBots();
  projects: WorkbenchProject[] = defaultProjects();
  sessionMeta = new Map<string, SessionWorkbenchMeta>();
  comments: CodeComment[] = [
    {
      id: 'c-seed',
      sessionId: 's-acl',
      file: 'python/ello/agents/__init__.py',
      startLine: 44,
      endLine: 48,
      text: {
        zh: '这里改成显式白名单后，ASK 模式下 shell 也会被过滤掉，需要确认 requires_approval() 仍会弹审批。',
        en: 'With the explicit allowlist, shell is filtered out in ASK mode too. Check that requires_approval() still asks for approval.',
      },
    },
  ];
  inbox: WorkbenchInboxItem[] = defaultInbox();
  workflows: WorkbenchWorkflow[] = defaultWorkflows();
  connectors: WorkbenchConnector[] = defaultConnectors();
  files: Record<string, WorkspaceFile> = structuredClone(DEFAULT_FILES);
  tree: WorkspaceTreeNode[] = structuredClone(DEFAULT_TREE);
  diffs: WorkspaceDiffFile[] = structuredClone(DEFAULT_DIFFS);
  prs: WorkspacePr[] = structuredClone(DEFAULT_PRS);
  readonly #onChange: () => void;
  #seq = 1;

  constructor(onChange: () => void) {
    this.#onChange = onChange;
  }

  setSessionMeta(meta: SessionWorkbenchMeta): void {
    this.sessionMeta.set(meta.sessionId, { ...meta });
  }

  ensureSessionMeta(
    sessionId: string,
    defaults?: Partial<SessionWorkbenchMeta>,
  ): SessionWorkbenchMeta {
    const existing = this.sessionMeta.get(sessionId);
    if (existing) return existing;
    const botId = defaults?.botId ?? this.bots[0]?.id ?? 'dev-lead';
    const b = this.bots.find((x) => x.id === botId) ?? this.bots[0];
    const created: SessionWorkbenchMeta = {
      sessionId,
      botId,
      projectId: defaults?.projectId ?? null,
      isHome: defaults?.isHome,
      branch: defaults?.branch ?? 'master',
      pr: defaults?.pr,
      pinned: defaults?.pinned ?? false,
      unread: defaults?.unread ?? false,
      muted: defaults?.muted ?? false,
      archived: defaults?.archived ?? false,
      model: defaults?.model ?? b?.model,
      effort: defaults?.effort ?? b?.effort ?? 'medium',
      fast: defaults?.fast ?? b?.fast ?? false,
      perm: defaults?.perm ?? 'default',
      ctxTokens: defaults?.ctxTokens ?? 52.8,
      ctxPrevTokens: defaults?.ctxPrevTokens ?? 47.5,
    };
    this.sessionMeta.set(sessionId, created);
    return created;
  }

  snapshot(): WorkbenchSnapshot {
    const metaObj: Record<string, SessionWorkbenchMeta> = {};
    for (const [k, v] of this.sessionMeta.entries()) {
      metaObj[k] = { ...v };
    }
    return {
      bots: structuredClone(this.bots),
      projects: structuredClone(this.projects),
      sessionMeta: metaObj,
      comments: structuredClone(this.comments),
      inbox: structuredClone(this.inbox),
      workflows: structuredClone(this.workflows),
      connectors: structuredClone(this.connectors),
      files: structuredClone(this.files),
      tree: structuredClone(this.tree),
      diffs: structuredClone(this.diffs),
      prs: structuredClone(this.prs),
    };
  }

  handle(request: RequestLike, parts: string[]): Response {
    // parts: ['workbench', ...]
    const [, res, id, sub, subId] = parts;
    if (parts.length === 1 && request.method === 'GET') {
      return jsonOk(this.snapshot());
    }
    if (res === 'bots') return this.#handleBots(request, id, sub, subId);
    if (res === 'projects') return this.#handleProjects(request);
    if (res === 'sessions' && id && sub === 'meta') {
      return this.#handleSessionMeta(request, id);
    }
    if (res === 'comments') return this.#handleComments(request, id);
    if (res === 'inbox' && id) return this.#handleInbox(request, id);
    if (res === 'workflows') return this.#handleWorkflows(request, id, sub);
    if (res === 'connectors') return this.#handleConnectors(request, id);
    if (res === 'terminal' && request.method === 'POST') {
      return this.#handleTerminal(request.body);
    }
    if (res === 'dirs' && request.method === 'GET') {
      return this.#handleDirs(request.query.get('path') ?? '~/code');
    }
    return jsonErr(404, 'A0007', 'Workbench endpoint not found');
  }

  #handleBots(
    request: RequestLike,
    id?: string,
    sub?: string,
    subId?: string,
  ): Response {
    if (!id && request.method === 'POST') {
      const body = request.body as CreateBotInput;
      const handle = body.id.trim().toLowerCase().replace(/^@/, '');
      if (!/^[a-z0-9][a-z0-9-]{1,19}$/.test(handle)) {
        return jsonErr(400, 'A0004', 'Invalid bot handle');
      }
      if (this.bots.some((b) => b.id === handle)) {
        return jsonErr(409, 'B2009', 'Bot handle already exists');
      }
      const created: WorkbenchBot = {
        id: handle,
        icon: body.icon,
        color: body.color,
        avatar: body.avatar,
        role: { zh: body.role || handle, en: body.role || handle },
        status: 'idle',
        enabled: true,
        engine: body.engine,
        model: body.model,
        effort: body.effort,
        fast: body.fast,
        perm: body.perm,
        computer: 'local',
        projects: body.projects,
        skills: [],
        tools: body.tools,
        patrol: { on: false, every: '4h' },
        memTidy: { on: true },
        mute: false,
        notify: { ask: true, done: true, fail: true },
        soul: body.soul || `# @${handle}\n\n`,
        memory: [],
      };
      this.bots.push(created);
      for (const ch of body.channels) {
        const c = this.connectors.find((x) => x.id === ch);
        if (c && !c.allowBots.includes(handle)) c.allowBots.push(handle);
      }
      this.#onChange();
      return jsonOk(created, 201);
    }
    if (!id) return jsonErr(404, 'A0007', 'Bot not found');
    const bot = this.bots.find((b) => b.id === id);
    if (!bot) return jsonErr(404, 'A0007', 'Bot not found');

    if (sub === 'memory' && subId && request.method === 'DELETE') {
      bot.memory = bot.memory.filter((m) => m.id !== subId);
      this.#onChange();
      return jsonOk({ ok: true });
    }
    if (!sub && request.method === 'PATCH') {
      const patch = request.body as Partial<WorkbenchBot> & {
        newId?: string;
      };
      if (patch.newId && patch.newId !== bot.id) {
        const nextId = patch.newId.trim().toLowerCase().replace(/^@/, '');
        if (!/^[a-z0-9][a-z0-9-]{1,19}$/.test(nextId)) {
          return jsonErr(400, 'A0004', 'Invalid bot handle');
        }
        if (this.bots.some((b) => b.id === nextId)) {
          return jsonErr(409, 'B2009', 'Bot handle already exists');
        }
        const oldId = bot.id;
        bot.id = nextId;
        for (const m of this.sessionMeta.values()) {
          if (m.botId === oldId) m.botId = nextId;
        }
        for (const p of this.projects) {
          if (p.defaultBot === oldId) p.defaultBot = nextId;
        }
        for (const c of this.connectors) {
          c.allowBots = c.allowBots.map((x) => (x === oldId ? nextId : x));
          if (c.defaultBot === oldId) c.defaultBot = nextId;
        }
        for (const w of this.workflows) {
          if (w.botId === oldId) w.botId = nextId;
        }
        for (const item of this.inbox) {
          if (item.botId === oldId) item.botId = nextId;
        }
      }
      const { newId: _ignored, ...rest } = patch;
      Object.assign(bot, rest);
      this.#onChange();
      return jsonOk(structuredClone(bot));
    }
    if (!sub && request.method === 'DELETE') {
      this.bots = this.bots.filter((b) => b.id !== id);
      const fallback = this.bots[0]?.id ?? '';
      for (const p of this.projects) {
        if (p.defaultBot === id) p.defaultBot = fallback;
      }
      for (const c of this.connectors) {
        c.allowBots = c.allowBots.filter((x) => x !== id);
        if (c.defaultBot === id) c.defaultBot = c.allowBots[0] ?? fallback;
      }
      this.workflows = this.workflows.filter((w) => w.botId !== id);
      this.inbox = this.inbox.filter((i) => i.botId !== id);
      this.#onChange();
      return jsonOk({ deleted: id });
    }
    return jsonErr(405, 'A0004', 'Method not allowed');
  }

  #handleProjects(request: RequestLike): Response {
    if (request.method !== 'POST') return jsonErr(405, 'A0004', 'Not allowed');
    const body = request.body as CreateProjectInput;
    const name = body.name.trim();
    const path = body.path.trim();
    if (!name) return jsonErr(400, 'A0004', 'Project name required');
    const slug = name
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, '-')
      .replace(/^-|-$/g, '');
    const id = slug || `proj-${this.#seq++}`;
    if (this.projects.some((p) => p.id === id)) {
      return jsonErr(409, 'B2009', 'Project already exists');
    }
    const created: WorkbenchProject = {
      id,
      name,
      path: path || `~/code/${id}`,
      defaultBot: body.defaultBot || this.bots[0]?.id || 'dev-lead',
    };
    this.projects.push(created);
    const b = this.bots.find((x) => x.id === created.defaultBot);
    if (b && !b.projects.includes(id)) b.projects.push(id);
    this.#onChange();
    return jsonOk(created, 201);
  }

  #handleSessionMeta(request: RequestLike, sessionId: string): Response {
    if (request.method !== 'PATCH') return jsonErr(405, 'A0004', 'Not allowed');
    const meta = this.ensureSessionMeta(sessionId);
    const patch = request.body as Partial<SessionWorkbenchMeta>;
    Object.assign(meta, patch, { sessionId });
    this.#onChange();
    return jsonOk({ ...meta });
  }

  #handleComments(request: RequestLike, id?: string): Response {
    if (!id && request.method === 'POST') {
      const body = request.body as {
        sessionId: string;
        file: string;
        startLine: number;
        endLine: number;
        text: string;
      };
      const text = body.text.trim();
      if (!text) return jsonErr(400, 'A0004', 'Comment text required');
      const created: CodeComment = {
        id: `c-${Date.now().toString(36)}-${this.#seq++}`,
        sessionId: body.sessionId,
        file: body.file,
        startLine: Math.min(body.startLine, body.endLine),
        endLine: Math.max(body.startLine, body.endLine),
        text: { zh: text, en: text },
      };
      this.comments.push(created);
      this.#onChange();
      return jsonOk(created, 201);
    }
    if (id && request.method === 'DELETE') {
      this.comments = this.comments.filter((c) => c.id !== id);
      this.#onChange();
      return jsonOk({ deleted: id });
    }
    return jsonErr(404, 'A0007', 'Not found');
  }

  #handleInbox(request: RequestLike, id: string): Response {
    const item = this.inbox.find((x) => x.id === id);
    if (!item) return jsonErr(404, 'A0007', 'Inbox item not found');
    if (request.method === 'PATCH') {
      const patch = request.body as Partial<WorkbenchInboxItem>;
      Object.assign(item, patch, { id });
      this.#onChange();
      return jsonOk(structuredClone(item));
    }
    return jsonErr(405, 'A0004', 'Not allowed');
  }

  #handleWorkflows(request: RequestLike, id?: string, sub?: string): Response {
    if (!id && request.method === 'POST') {
      const body = request.body as CreateWorkflowInput;
      const name = body.name.trim();
      if (!name) return jsonErr(400, 'A0004', 'Workflow name required');
      const created: WorkbenchWorkflow = {
        id: `wf-${this.#seq++}`,
        name: { zh: name, en: name },
        days: body.days,
        time: body.time || '09:00',
        botId: body.botId,
        toConnector: body.toConnector,
        enabled: true,
        lastStatus: 'idle',
      };
      this.workflows.push(created);
      this.#onChange();
      return jsonOk(created, 201);
    }
    if (!id) return jsonErr(404, 'A0007', 'Not found');
    const wf = this.workflows.find((w) => w.id === id);
    if (!wf) return jsonErr(404, 'A0007', 'Workflow not found');
    if (sub === 'run' && request.method === 'POST') {
      wf.lastStatus = 'done';
      this.#onChange();
      return jsonOk(structuredClone(wf));
    }
    if (!sub && request.method === 'PATCH') {
      Object.assign(wf, request.body as Partial<WorkbenchWorkflow>, { id });
      this.#onChange();
      return jsonOk(structuredClone(wf));
    }
    return jsonErr(405, 'A0004', 'Not allowed');
  }

  #handleConnectors(request: RequestLike, id?: string): Response {
    if (!id && request.method === 'POST') {
      const body = request.body as {
        id?: string;
        name: string;
        mark?: string;
      };
      const cid =
        body.id ||
        body.name
          .toLowerCase()
          .replace(/[^a-z0-9]+/g, '-')
          .replace(/^-|-$/g, '') ||
        `conn-${this.#seq++}`;
      const created: WorkbenchConnector = {
        id: cid,
        name: { zh: body.name, en: body.name },
        mark: body.mark || body.name.slice(0, 2).toUpperCase(),
        kind: 'generic',
        connected: false,
        whitelist: 0,
        allowBots: [this.bots[0]?.id ?? 'dev-lead'],
        defaultBot: this.bots[0]?.id ?? 'dev-lead',
      };
      this.connectors.push(created);
      this.#onChange();
      return jsonOk(created, 201);
    }
    if (id && request.method === 'PATCH') {
      const conn = this.connectors.find((c) => c.id === id);
      if (!conn) return jsonErr(404, 'A0007', 'Connector not found');
      Object.assign(conn, request.body as Partial<WorkbenchConnector>, { id });
      this.#onChange();
      return jsonOk(structuredClone(conn));
    }
    return jsonErr(404, 'A0007', 'Not found');
  }

  #handleTerminal(body: unknown): Response {
    const cmdVal =
      body && typeof body === 'object' && 'command' in body ? body.command : '';
    const raw = typeof cmdVal === 'string' ? cmdVal.trim() : '';
    let output = `ok · ${raw}`;
    let ok = true;
    if (/^pytest\b/.test(raw)) {
      output = '..........................................\n42 passed in 2.74s';
    } else if (/^git\s+status/.test(raw)) {
      output =
        '## refactor/5-connectors...origin/refactor/5-connectors\n M python/ello/agents/__init__.py\n M python/ello/agents/permissions.py';
    } else if (/^ls\b/.test(raw)) {
      output = 'README.md  pyproject.toml  python/  src/  tests/';
    } else if (/^pwd\b/.test(raw)) {
      output = '/Users/dev/code/ello';
    } else if (!raw) {
      output = '';
      ok = false;
    }
    const result: TerminalExecResult = { command: raw, output, ok };
    return jsonOk(result);
  }

  #handleDirs(rawPath: string): Response {
    const dirs: Record<
      string,
      { parent: string | null; entries: WorkspaceDirEntry[] }
    > = {
      '~': {
        parent: null,
        entries: [
          { name: 'code', path: '~/code' },
          { name: 'Documents', path: '~/Documents' },
          { name: 'Desktop', path: '~/Desktop' },
          { name: 'Projects', path: '~/Projects' },
        ],
      },
      '~/code': {
        parent: '~',
        entries: [
          { name: 'ello', path: '~/code/ello', isGitRepo: true },
          { name: 'ello-web', path: '~/code/ello-web', isGitRepo: true },
          {
            name: 'ello-desktop',
            path: '~/code/ello-desktop',
            isGitRepo: true,
          },
          { name: 'agent-evals', path: '~/code/agent-evals', isGitRepo: true },
          { name: 'sandbox', path: '~/code/sandbox' },
        ],
      },
      '~/code/ello': {
        parent: '~/code',
        entries: [
          { name: 'client', path: '~/code/ello/client' },
          { name: 'python', path: '~/code/ello/python' },
          { name: 'docs', path: '~/code/ello/docs' },
        ],
      },
      '~/Documents': {
        parent: '~',
        entries: [
          { name: 'Code', path: '~/Documents/Code' },
          { name: 'notes', path: '~/Documents/notes' },
        ],
      },
      '~/Documents/Code': {
        parent: '~/Documents',
        entries: [
          { name: 'ello', path: '~/Documents/Code/ello', isGitRepo: true },
          {
            name: 'mcp-tools',
            path: '~/Documents/Code/mcp-tools',
            isGitRepo: true,
          },
        ],
      },
      '~/Projects': {
        parent: '~',
        entries: [
          {
            name: 'design-system',
            path: '~/Projects/design-system',
            isGitRepo: true,
          },
          { name: 'cli-kit', path: '~/Projects/cli-kit', isGitRepo: true },
        ],
      },
      '~/Desktop': {
        parent: '~',
        entries: [],
      },
    };
    const normalized = rawPath.replace(/\/+$/, '') || '~';
    const found = dirs[normalized];
    const listing: WorkspaceDirListing = found
      ? { path: normalized, parent: found.parent, entries: found.entries }
      : {
          path: normalized,
          parent: normalized.includes('/')
            ? normalized.slice(0, normalized.lastIndexOf('/')) || '~'
            : null,
          entries: [],
        };
    return jsonOk(listing);
  }
}
