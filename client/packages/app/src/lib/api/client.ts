import { createBotsApi, type BotsApi } from './domains/bots';
import { createConnectorsApi, type ConnectorsApi } from './domains/connectors';
import {
  createCoordinationApi,
  type CoordinationApi,
} from './domains/coordination';
import { createProjectsApi, type ProjectsApi } from './domains/projects';
import {
  createSessionActionsApi,
  type SessionActionsApi,
} from './domains/session-actions';
import {
  createSessionsApi,
  normalizeRecordsPage,
  type SessionsApi,
} from './domains/sessions';
import { createSystemApi, type SystemApi } from './domains/system';
import { createTerminalsApi, type TerminalsApi } from './domains/terminals';
import { createWorkItemsApi, type WorkItemsApi } from './domains/work-items';
import { createWorkspaceApi, type WorkspaceApi } from './domains/workspace';
import {
  streamGlobalEvents as openGlobalEventStream,
  streamSession as openSessionStream,
  type GlobalStreamHandlers,
  type SessionStreamHandlers,
} from './sse';
import {
  ApiTransport,
  createIdempotencyKey,
  DEFAULT_TIMEOUT_MS,
  isAllowedBaseUrl,
  isLoopbackUrl,
  isPrivateOrTailscaleUrl,
  normalizeBaseUrl,
  type ApiTarget,
  type Fetch,
} from './transport';
import {
  type SessionVisualPayload,
  type WorkbenchCommandAckRequest,
  type WorkbenchCommandAckResponse,
} from './workbench-contract';

export {
  createIdempotencyKey,
  DEFAULT_TIMEOUT_MS,
  isAllowedBaseUrl,
  isLoopbackUrl,
  isPrivateOrTailscaleUrl,
  normalizeBaseUrl,
  normalizeRecordsPage,
  type ApiTarget,
  type Fetch,
  type GlobalStreamHandlers,
  type SessionStreamHandlers,
};

/**
 * Ello 控制面强类型 HTTP/SSE/WS 薄门面客户端（Facade）。
 *
 * 底层传输（鉴权/超时/Abort/401）由 `ApiTransport` 承接，长连接由 `sse.ts` 承接，
 * 各资源域接口拆分在 `domains/*.ts`；此处保留原有扁平方法签名，对外 100% 零破坏兼容。
 */
export class ApiClient {
  readonly baseUrl: string;
  readonly #transport: ApiTransport;

  // ---- A. 系统引导、健康、设置、引擎、技能、用量与可观测性 ----
  readonly health: SystemApi['health'];
  readonly bootstrap: SystemApi['bootstrap'];
  readonly issueStreamTicket: SystemApi['issueStreamTicket'];
  readonly getSettings: SystemApi['getSettings'];
  readonly patchSettings: SystemApi['patchSettings'];
  readonly listHarnesses: SystemApi['listHarnesses'];
  readonly probeHarnesses: SystemApi['probeHarnesses'];
  readonly startAgyAuthLogin: SystemApi['startAgyAuthLogin'];
  readonly getAgyAuthStatus: SystemApi['getAgyAuthStatus'];
  readonly completeAgyAuthLogin: SystemApi['completeAgyAuthLogin'];
  readonly cancelAgyAuthLogin: SystemApi['cancelAgyAuthLogin'];
  readonly resetAgyCircuitBreaker: SystemApi['resetAgyCircuitBreaker'];
  readonly getAgyQuota: SystemApi['getAgyQuota'];
  readonly refreshAgyQuota: SystemApi['refreshAgyQuota'];
  readonly listSkills: SystemApi['listSkills'];
  readonly getUsage: SystemApi['getUsage'];
  readonly getObservabilityStatus: SystemApi['getObservabilityStatus'];
  readonly scoreRun: SystemApi['scoreRun'];
  readonly listHosts: SystemApi['listHosts'];
  readonly listDevices: SystemApi['listDevices'];
  readonly renameDevice: SystemApi['renameDevice'];
  readonly revokeDevice: SystemApi['revokeDevice'];
  readonly createPairingCode: SystemApi['createPairingCode'];
  readonly revokePairingCode: SystemApi['revokePairingCode'];
  readonly exchangePairingCode: SystemApi['exchangePairingCode'];
  readonly listChanges: SystemApi['listChanges'];

  // ---- B. Bots、人格与记忆 ----
  readonly listBots: BotsApi['listBots'];
  readonly createBot: BotsApi['createBot'];
  readonly getBot: BotsApi['getBot'];
  readonly updateBot: BotsApi['updateBot'];
  readonly deleteBot: BotsApi['deleteBot'];
  readonly pauseBot: BotsApi['pauseBot'];
  readonly resumeBot: BotsApi['resumeBot'];
  readonly muteBot: BotsApi['muteBot'];
  readonly unmuteBot: BotsApi['unmuteBot'];
  readonly grantBotProject: BotsApi['grantBotProject'];
  readonly revokeBotProject: BotsApi['revokeBotProject'];
  readonly getBotSoul: BotsApi['getBotSoul'];
  readonly putBotSoul: BotsApi['putBotSoul'];
  readonly getBotMemoryIndex: BotsApi['getBotMemoryIndex'];
  readonly listBotMemory: BotsApi['listBotMemory'];
  readonly getBotMemoryTopic: BotsApi['getBotMemoryTopic'];
  readonly putBotMemoryTopic: BotsApi['putBotMemoryTopic'];
  readonly patchBotMemoryTopic: BotsApi['patchBotMemoryTopic'];
  readonly archiveBotMemoryTopic: BotsApi['archiveBotMemoryTopic'];
  readonly restoreBotMemoryTopic: BotsApi['restoreBotMemoryTopic'];
  readonly rebuildBotMemory: BotsApi['rebuildBotMemory'];
  readonly deleteBotMemoryTopic: BotsApi['deleteBotMemoryTopic'];
  readonly listBotMemoryTidyRuns: BotsApi['listBotMemoryTidyRuns'];
  readonly getBotMemoryTidyRun: BotsApi['getBotMemoryTidyRun'];
  readonly triggerBotMemoryTidy: BotsApi['triggerBotMemoryTidy'];
  readonly undoBotMemoryTidy: BotsApi['undoBotMemoryTidy'];
  readonly resetBotHomeSession: BotsApi['resetBotHomeSession'];

  // ---- C. 目录浏览、Projects 与 Worktrees ----
  readonly listDirs: ProjectsApi['listDirs'];
  readonly listProjects: ProjectsApi['listProjects'];
  readonly createProject: ProjectsApi['createProject'];
  readonly getProject: ProjectsApi['getProject'];
  readonly updateProject: ProjectsApi['updateProject'];
  readonly deleteProject: ProjectsApi['deleteProject'];
  readonly listProjectRepos: ProjectsApi['listProjectRepos'];
  readonly rescanProjectRepos: ProjectsApi['rescanProjectRepos'];
  readonly cloneProject: ProjectsApi['cloneProject'];
  readonly getCloneJob: ProjectsApi['getCloneJob'];
  readonly initProject: ProjectsApi['initProject'];
  readonly listWorktrees: ProjectsApi['listWorktrees'];
  readonly createWorktree: ProjectsApi['createWorktree'];
  readonly getWorktree: ProjectsApi['getWorktree'];
  readonly updateWorktree: ProjectsApi['updateWorktree'];
  readonly deleteWorktree: ProjectsApi['deleteWorktree'];
  readonly sleepWorktree: ProjectsApi['sleepWorktree'];
  readonly wakeWorktree: ProjectsApi['wakeWorktree'];
  readonly handoverWorktree: ProjectsApi['handoverWorktree'];
  readonly listWorktreePorts: ProjectsApi['listWorktreePorts'];
  readonly listProjectMemory: ProjectsApi['listProjectMemory'];
  readonly getProjectMemoryTopic: ProjectsApi['getProjectMemoryTopic'];
  readonly putProjectMemoryTopic: ProjectsApi['putProjectMemoryTopic'];
  readonly patchProjectMemoryTopic: ProjectsApi['patchProjectMemoryTopic'];
  readonly archiveProjectMemoryTopic: ProjectsApi['archiveProjectMemoryTopic'];
  readonly deleteProjectMemoryTopic: ProjectsApi['deleteProjectMemoryTopic'];
  readonly rebuildProjectMemory: ProjectsApi['rebuildProjectMemory'];

  // ---- D. 工作区研发工具与 PTY 终端 ----
  readonly getWorktreeTree: WorkspaceApi['getWorktreeTree'];
  readonly getWorktreeFile: WorkspaceApi['getWorktreeFile'];
  readonly putWorktreeFile: WorkspaceApi['putWorktreeFile'];
  readonly searchWorktree: WorkspaceApi['searchWorktree'];
  readonly getWorktreeGitStatus: WorkspaceApi['getWorktreeGitStatus'];
  readonly getWorktreeGitDiff: WorkspaceApi['getWorktreeGitDiff'];
  readonly stageWorktreeFiles: WorkspaceApi['stageWorktreeFiles'];
  readonly unstageWorktreeFiles: WorkspaceApi['unstageWorktreeFiles'];
  readonly discardWorktreeFiles: WorkspaceApi['discardWorktreeFiles'];
  readonly stageWorktreeHunk: WorkspaceApi['stageWorktreeHunk'];
  readonly unstageWorktreeHunk: WorkspaceApi['unstageWorktreeHunk'];
  readonly discardWorktreeHunk: WorkspaceApi['discardWorktreeHunk'];
  readonly commitWorktree: WorkspaceApi['commitWorktree'];
  readonly mergeWorktree: WorkspaceApi['mergeWorktree'];
  readonly pushWorktree: WorkspaceApi['pushWorktree'];
  readonly createWorktreeCheckpoint: WorkspaceApi['createWorktreeCheckpoint'];
  readonly restoreWorktreeCheckpoint: WorkspaceApi['restoreWorktreeCheckpoint'];
  readonly listWorktreePrs: WorkspaceApi['listWorktreePrs'];
  readonly listCodeComments: WorkspaceApi['listCodeComments'];
  readonly createCodeComment: WorkspaceApi['createCodeComment'];
  readonly updateCodeComment: WorkspaceApi['updateCodeComment'];
  readonly deleteCodeComment: WorkspaceApi['deleteCodeComment'];
  readonly batchSendCodeComments: WorkspaceApi['batchSendCodeComments'];
  readonly listWorktreeTerminals: TerminalsApi['listWorktreeTerminals'];
  readonly createWorktreeTerminal: TerminalsApi['createWorktreeTerminal'];
  readonly deleteTerminal: TerminalsApi['deleteTerminal'];
  readonly resizeTerminal: TerminalsApi['resizeTerminal'];
  readonly signalTerminal: TerminalsApi['signalTerminal'];
  readonly buildTerminalWsUrl: TerminalsApi['buildTerminalWsUrl'];

  // ---- E. 统一 Session、记录、队列、Rewind/Fork/Handover 与图片附件 ----
  readonly listSessions: SessionsApi['listSessions'];
  readonly createSession: SessionsApi['createSession'];
  readonly getSession: SessionsApi['getSession'];
  readonly patchSession: SessionsApi['patchSession'];
  readonly deleteSession: SessionsApi['deleteSession'];
  readonly records: SessionsApi['records'];
  readonly sendMessage: SessionsApi['sendMessage'];
  readonly listQueue: SessionsApi['listQueue'];
  readonly patchQueueItem: SessionsApi['patchQueueItem'];
  readonly deleteQueueItem: SessionsApi['deleteQueueItem'];
  readonly promoteQueueItem: SessionsApi['promoteQueueItem'];
  readonly stopSession: SessionActionsApi['stopSession'];
  readonly cancelSession: SessionActionsApi['cancelSession'];
  readonly resumeSession: SessionActionsApi['resumeSession'];
  readonly compactSession: SessionActionsApi['compactSession'];
  readonly rewindSession: SessionActionsApi['rewindSession'];
  readonly restoreRewind: SessionActionsApi['restoreRewind'];
  readonly forkSession: SessionActionsApi['forkSession'];
  readonly listSessionBranches: SessionActionsApi['listSessionBranches'];
  readonly listSessionDelegations: SessionsApi['listSessionDelegations'];
  readonly promoteSession: SessionActionsApi['promoteSession'];
  readonly previewSideChatMerge: SessionActionsApi['previewSideChatMerge'];
  readonly mergeSideChat: SessionActionsApi['mergeSideChat'];
  readonly handoverSession: SessionActionsApi['handoverSession'];
  readonly resolveBotOffer: SessionActionsApi['resolveBotOffer'];
  readonly image: SessionsApi['image'];

  // ---- F. Work Items、Connectors 与协同控制面（Inbox/Automations/Swarms/Bot Folders） ----
  readonly listWorkItems: WorkItemsApi['listWorkItems'];
  readonly createWorkItem: WorkItemsApi['createWorkItem'];
  readonly getWorkItem: WorkItemsApi['getWorkItem'];
  readonly updateWorkItem: WorkItemsApi['updateWorkItem'];
  readonly patchWorkItem: WorkItemsApi['patchWorkItem'];
  readonly deleteWorkItem: WorkItemsApi['deleteWorkItem'];
  readonly listWorkItemComments: WorkItemsApi['listWorkItemComments'];
  readonly createWorkItemComment: WorkItemsApi['createWorkItemComment'];
  readonly createWorkItemLink: WorkItemsApi['createWorkItemLink'];
  readonly deleteWorkItemLink: WorkItemsApi['deleteWorkItemLink'];
  readonly listConnectors: ConnectorsApi['listConnectors'];
  readonly createConnector: ConnectorsApi['createConnector'];
  readonly getConnector: ConnectorsApi['getConnector'];
  readonly updateConnector: ConnectorsApi['updateConnector'];
  readonly deleteConnector: ConnectorsApi['deleteConnector'];
  readonly startConnector: ConnectorsApi['startConnector'];
  readonly stopConnector: ConnectorsApi['stopConnector'];
  readonly reconnectConnector: ConnectorsApi['reconnectConnector'];
  readonly probeConnector: ConnectorsApi['probeConnector'];
  readonly getGitHubConnectorStatus: ConnectorsApi['getGitHubConnectorStatus'];
  readonly getGitHubConnectorPolicy: ConnectorsApi['getGitHubConnectorPolicy'];
  readonly putGitHubConnectorPolicy: ConnectorsApi['putGitHubConnectorPolicy'];
  readonly listConnectorAuditLogs: ConnectorsApi['listConnectorAuditLogs'];
  readonly listConnectorWhitelist: ConnectorsApi['listConnectorWhitelist'];
  readonly addConnectorWhitelist: ConnectorsApi['addConnectorWhitelist'];
  readonly removeConnectorWhitelist: ConnectorsApi['removeConnectorWhitelist'];
  readonly listConnectorBotAcl: ConnectorsApi['listConnectorBotAcl'];
  readonly grantConnectorBotAcl: ConnectorsApi['grantConnectorBotAcl'];
  readonly revokeConnectorBotAcl: ConnectorsApi['revokeConnectorBotAcl'];
  readonly listInbox: CoordinationApi['listInbox'];
  readonly getInboxItem: CoordinationApi['getInboxItem'];
  readonly resolveInboxItem: CoordinationApi['resolveInboxItem'];
  readonly listAutomations: CoordinationApi['listAutomations'];
  readonly createAutomation: CoordinationApi['createAutomation'];
  readonly getAutomation: CoordinationApi['getAutomation'];
  readonly updateAutomation: CoordinationApi['updateAutomation'];
  readonly deleteAutomation: CoordinationApi['deleteAutomation'];
  readonly triggerAutomation: CoordinationApi['triggerAutomation'];
  readonly listAutomationRuns: CoordinationApi['listAutomationRuns'];
  readonly listSwarmTasks: CoordinationApi['listSwarmTasks'];
  readonly listSwarmMessages: CoordinationApi['listSwarmMessages'];
  readonly listBotFolders: CoordinationApi['listBotFolders'];
  readonly createBotFolder: CoordinationApi['createBotFolder'];
  readonly updateBotFolder: CoordinationApi['updateBotFolder'];
  readonly reorderBotFolders: CoordinationApi['reorderBotFolders'];
  readonly deleteBotFolder: CoordinationApi['deleteBotFolder'];
  readonly markBotFolderRead: CoordinationApi['markBotFolderRead'];

  constructor(target: ApiTarget, fetchImpl: Fetch = fetch) {
    this.#transport = new ApiTransport(target, fetchImpl);
    this.baseUrl = this.#transport.baseUrl;

    const system = createSystemApi(this.#transport);
    const bots = createBotsApi(this.#transport);
    const projects = createProjectsApi(this.#transport);
    const workspace = createWorkspaceApi(this.#transport);
    const terminals = createTerminalsApi(
      this.#transport,
      system.issueStreamTicket,
    );
    const sessions = createSessionsApi(this.#transport);
    const sessionActions = createSessionActionsApi(this.#transport);
    const workItems = createWorkItemsApi(this.#transport);
    const connectors = createConnectorsApi(this.#transport);
    const coordination = createCoordinationApi(this.#transport);

    this.health = system.health;
    this.bootstrap = system.bootstrap;
    this.issueStreamTicket = system.issueStreamTicket;
    this.getSettings = system.getSettings;
    this.patchSettings = system.patchSettings;
    this.listHarnesses = system.listHarnesses;
    this.probeHarnesses = system.probeHarnesses;
    this.startAgyAuthLogin = system.startAgyAuthLogin;
    this.getAgyAuthStatus = system.getAgyAuthStatus;
    this.completeAgyAuthLogin = system.completeAgyAuthLogin;
    this.cancelAgyAuthLogin = system.cancelAgyAuthLogin;
    this.resetAgyCircuitBreaker = system.resetAgyCircuitBreaker;
    this.getAgyQuota = system.getAgyQuota;
    this.refreshAgyQuota = system.refreshAgyQuota;
    this.listSkills = system.listSkills;
    this.getUsage = system.getUsage;
    this.getObservabilityStatus = system.getObservabilityStatus;
    this.scoreRun = system.scoreRun;
    this.listHosts = system.listHosts;
    this.listDevices = system.listDevices;
    this.renameDevice = system.renameDevice;
    this.revokeDevice = system.revokeDevice;
    this.createPairingCode = system.createPairingCode;
    this.revokePairingCode = system.revokePairingCode;
    this.exchangePairingCode = system.exchangePairingCode;
    this.listChanges = system.listChanges;

    this.listBots = bots.listBots;
    this.createBot = bots.createBot;
    this.getBot = bots.getBot;
    this.updateBot = bots.updateBot;
    this.deleteBot = bots.deleteBot;
    this.pauseBot = bots.pauseBot;
    this.resumeBot = bots.resumeBot;
    this.muteBot = bots.muteBot;
    this.unmuteBot = bots.unmuteBot;
    this.grantBotProject = bots.grantBotProject;
    this.revokeBotProject = bots.revokeBotProject;
    this.getBotSoul = bots.getBotSoul;
    this.putBotSoul = bots.putBotSoul;
    this.getBotMemoryIndex = bots.getBotMemoryIndex;
    this.listBotMemory = bots.listBotMemory;
    this.getBotMemoryTopic = bots.getBotMemoryTopic;
    this.putBotMemoryTopic = bots.putBotMemoryTopic;
    this.patchBotMemoryTopic = bots.patchBotMemoryTopic;
    this.archiveBotMemoryTopic = bots.archiveBotMemoryTopic;
    this.restoreBotMemoryTopic = bots.restoreBotMemoryTopic;
    this.rebuildBotMemory = bots.rebuildBotMemory;
    this.deleteBotMemoryTopic = bots.deleteBotMemoryTopic;
    this.listBotMemoryTidyRuns = bots.listBotMemoryTidyRuns;
    this.getBotMemoryTidyRun = bots.getBotMemoryTidyRun;
    this.triggerBotMemoryTidy = bots.triggerBotMemoryTidy;
    this.undoBotMemoryTidy = bots.undoBotMemoryTidy;
    this.resetBotHomeSession = bots.resetBotHomeSession;

    this.listDirs = projects.listDirs;
    this.listProjects = projects.listProjects;
    this.createProject = projects.createProject;
    this.getProject = projects.getProject;
    this.updateProject = projects.updateProject;
    this.deleteProject = projects.deleteProject;
    this.listProjectRepos = projects.listProjectRepos;
    this.rescanProjectRepos = projects.rescanProjectRepos;
    this.cloneProject = projects.cloneProject;
    this.getCloneJob = projects.getCloneJob;
    this.initProject = projects.initProject;
    this.listWorktrees = projects.listWorktrees;
    this.createWorktree = projects.createWorktree;
    this.getWorktree = projects.getWorktree;
    this.updateWorktree = projects.updateWorktree;
    this.deleteWorktree = projects.deleteWorktree;
    this.sleepWorktree = projects.sleepWorktree;
    this.wakeWorktree = projects.wakeWorktree;
    this.handoverWorktree = projects.handoverWorktree;
    this.listWorktreePorts = projects.listWorktreePorts;
    this.listProjectMemory = projects.listProjectMemory;
    this.getProjectMemoryTopic = projects.getProjectMemoryTopic;
    this.putProjectMemoryTopic = projects.putProjectMemoryTopic;
    this.patchProjectMemoryTopic = projects.patchProjectMemoryTopic;
    this.archiveProjectMemoryTopic = projects.archiveProjectMemoryTopic;
    this.deleteProjectMemoryTopic = projects.deleteProjectMemoryTopic;
    this.rebuildProjectMemory = projects.rebuildProjectMemory;

    this.getWorktreeTree = workspace.getWorktreeTree;
    this.getWorktreeFile = workspace.getWorktreeFile;
    this.putWorktreeFile = workspace.putWorktreeFile;
    this.searchWorktree = workspace.searchWorktree;
    this.getWorktreeGitStatus = workspace.getWorktreeGitStatus;
    this.getWorktreeGitDiff = workspace.getWorktreeGitDiff;
    this.stageWorktreeFiles = workspace.stageWorktreeFiles;
    this.unstageWorktreeFiles = workspace.unstageWorktreeFiles;
    this.discardWorktreeFiles = workspace.discardWorktreeFiles;
    this.stageWorktreeHunk = workspace.stageWorktreeHunk;
    this.unstageWorktreeHunk = workspace.unstageWorktreeHunk;
    this.discardWorktreeHunk = workspace.discardWorktreeHunk;
    this.commitWorktree = workspace.commitWorktree;
    this.mergeWorktree = workspace.mergeWorktree;
    this.pushWorktree = workspace.pushWorktree;
    this.createWorktreeCheckpoint = workspace.createWorktreeCheckpoint;
    this.restoreWorktreeCheckpoint = workspace.restoreWorktreeCheckpoint;
    this.listWorktreePrs = workspace.listWorktreePrs;
    this.listCodeComments = workspace.listCodeComments;
    this.createCodeComment = workspace.createCodeComment;
    this.updateCodeComment = workspace.updateCodeComment;
    this.deleteCodeComment = workspace.deleteCodeComment;
    this.batchSendCodeComments = workspace.batchSendCodeComments;
    this.listWorktreeTerminals = terminals.listWorktreeTerminals;
    this.createWorktreeTerminal = terminals.createWorktreeTerminal;
    this.deleteTerminal = terminals.deleteTerminal;
    this.resizeTerminal = terminals.resizeTerminal;
    this.signalTerminal = terminals.signalTerminal;
    this.buildTerminalWsUrl = terminals.buildTerminalWsUrl;

    this.listSessions = sessions.listSessions;
    this.createSession = sessions.createSession;
    this.getSession = sessions.getSession;
    this.patchSession = sessions.patchSession;
    this.deleteSession = sessions.deleteSession;
    this.records = sessions.records;
    this.sendMessage = sessions.sendMessage;
    this.listQueue = sessions.listQueue;
    this.patchQueueItem = sessions.patchQueueItem;
    this.deleteQueueItem = sessions.deleteQueueItem;
    this.promoteQueueItem = sessions.promoteQueueItem;
    this.stopSession = sessionActions.stopSession;
    this.cancelSession = sessionActions.cancelSession;
    this.resumeSession = sessionActions.resumeSession;
    this.compactSession = sessionActions.compactSession;
    this.rewindSession = sessionActions.rewindSession;
    this.restoreRewind = sessionActions.restoreRewind;
    this.forkSession = sessionActions.forkSession;
    this.listSessionBranches = sessionActions.listSessionBranches;
    this.listSessionDelegations = sessions.listSessionDelegations;
    this.promoteSession = sessionActions.promoteSession;
    this.previewSideChatMerge = sessionActions.previewSideChatMerge;
    this.mergeSideChat = sessionActions.mergeSideChat;
    this.handoverSession = sessionActions.handoverSession;
    this.resolveBotOffer = sessionActions.resolveBotOffer;
    this.image = sessions.image;

    this.listWorkItems = workItems.listWorkItems;
    this.createWorkItem = workItems.createWorkItem;
    this.getWorkItem = workItems.getWorkItem;
    this.updateWorkItem = workItems.updateWorkItem;
    this.patchWorkItem = workItems.patchWorkItem;
    this.deleteWorkItem = workItems.deleteWorkItem;
    this.listWorkItemComments = workItems.listWorkItemComments;
    this.createWorkItemComment = workItems.createWorkItemComment;
    this.createWorkItemLink = workItems.createWorkItemLink;
    this.deleteWorkItemLink = workItems.deleteWorkItemLink;

    this.listConnectors = connectors.listConnectors;
    this.createConnector = connectors.createConnector;
    this.getConnector = connectors.getConnector;
    this.updateConnector = connectors.updateConnector;
    this.deleteConnector = connectors.deleteConnector;
    this.startConnector = connectors.startConnector;
    this.stopConnector = connectors.stopConnector;
    this.reconnectConnector = connectors.reconnectConnector;
    this.probeConnector = connectors.probeConnector;
    this.getGitHubConnectorStatus = connectors.getGitHubConnectorStatus;
    this.getGitHubConnectorPolicy = connectors.getGitHubConnectorPolicy;
    this.putGitHubConnectorPolicy = connectors.putGitHubConnectorPolicy;
    this.listConnectorAuditLogs = connectors.listConnectorAuditLogs;
    this.listConnectorWhitelist = connectors.listConnectorWhitelist;
    this.addConnectorWhitelist = connectors.addConnectorWhitelist;
    this.removeConnectorWhitelist = connectors.removeConnectorWhitelist;
    this.listConnectorBotAcl = connectors.listConnectorBotAcl;
    this.grantConnectorBotAcl = connectors.grantConnectorBotAcl;
    this.revokeConnectorBotAcl = connectors.revokeConnectorBotAcl;

    this.listInbox = coordination.listInbox;
    this.getInboxItem = coordination.getInboxItem;
    this.resolveInboxItem = coordination.resolveInboxItem;
    this.listAutomations = coordination.listAutomations;
    this.createAutomation = coordination.createAutomation;
    this.getAutomation = coordination.getAutomation;
    this.updateAutomation = coordination.updateAutomation;
    this.deleteAutomation = coordination.deleteAutomation;
    this.triggerAutomation = coordination.triggerAutomation;
    this.listAutomationRuns = coordination.listAutomationRuns;
    this.listSwarmTasks = coordination.listSwarmTasks;
    this.listSwarmMessages = coordination.listSwarmMessages;
    this.listBotFolders = coordination.listBotFolders;
    this.createBotFolder = coordination.createBotFolder;
    this.updateBotFolder = coordination.updateBotFolder;
    this.reorderBotFolders = coordination.reorderBotFolders;
    this.deleteBotFolder = coordination.deleteBotFolder;
    this.markBotFolderRead = coordination.markBotFolderRead;
  }

  /** 通道一：订阅全局控制面增量流（`GET /v1/events/stream`），支持 `Last-Event-ID` 断点续传。 */
  streamGlobalEvents(
    lastEventId: number | undefined,
    handlers: GlobalStreamHandlers,
    signal: AbortSignal,
  ): Promise<void> {
    return openGlobalEventStream(
      this.#transport,
      lastEventId,
      handlers,
      signal,
    );
  }

  /** 通道二：订阅单会话多类型复用流（`GET /v1/sessions/{sid}/stream`），统一支持四大 Harness 与 `btw`。 */
  streamSession(
    sessionId: string,
    handlers: SessionStreamHandlers,
    signal: AbortSignal,
    lastEventId?: number,
  ): Promise<void> {
    return openSessionStream(
      this.#transport,
      sessionId,
      handlers,
      signal,
      lastEventId,
    );
  }

  /** 回发工作台铺场指令生效确认（`POST /v1/workbench/ack`）。 */
  ackWorkbenchCommand(
    payload: WorkbenchCommandAckRequest,
    signal?: AbortSignal,
  ): Promise<WorkbenchCommandAckResponse> {
    return this.#transport.requestJson<WorkbenchCommandAckResponse>(
      'POST',
      '/v1/workbench/ack',
      { body: payload, signal },
    );
  }

  /** 读取会话隔离目录下的 `::ello-visual` 动态视觉卡 HTML 与修订摘要。 */
  getSessionVisual(
    sessionId: string,
    filename: string,
    signal?: AbortSignal,
  ): Promise<SessionVisualPayload> {
    return this.#transport.requestJson<SessionVisualPayload>(
      'GET',
      `/v1/sessions/${encodeURIComponent(sessionId)}/visuals/${encodeURIComponent(filename)}`,
      { signal },
    );
  }

  /** 发起带统一鉴权、超时与错误映射的 JSON 请求（用于并行交付中尚未进入 `schema.d.ts` 的冻结契约接口）。 */
  requestJson<T>(
    method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
    path: string,
    options?: {
      body?: unknown;
      headers?: Record<string, string>;
      signal?: AbortSignal;
      notifyUnauthorized?: boolean;
    },
  ): Promise<T> {
    return this.#transport.requestJson<T>(method, path, options);
  }
}
