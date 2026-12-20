import type { ApiTransport } from '../transport';
import type {
  AdapterProbeResult,
  BotAclEntry,
  BotAclListResponse,
  Connector,
  ConnectorListResponse,
  CreateConnectorInput,
  GitHubConnectorStatusView,
  UpdateConnectorInput,
  WhitelistListResponse,
  WhitelistMember,
  WhitelistMemberInput,
} from '../types';

/** GitHub 连接器按 Bot 粒度授权模式。 */
export type GitHubBotPolicyMode = 'all' | 'allowlist';

/** `GET / PUT /v1/connectors/github/policy` 强类型契约。 */
export interface GitHubConnectorPolicy {
  mode: GitHubBotPolicyMode;
  allowed_bot_ids: string[];
}

/** 连接器调用审计结果枚举。 */
export type ConnectorAuditOutcome = 'allowed' | 'denied' | 'error';

/** 单条 `gh` CLI 代理调用审计记录。 */
export interface ConnectorAuditLogItem {
  id: string;
  connector_id: string;
  connector_kind: string;
  bot_id?: string | null;
  bot_name: string;
  session_id?: string | null;
  run_id?: string | null;
  operation: string;
  target_ref: string;
  outcome: ConnectorAuditOutcome;
  detail?: string;
  created_at: string;
}

/** `GET /v1/connectors/audit-logs` 分页响应结构。 */
export interface ConnectorAuditLogListResponse {
  ok?: boolean;
  items: ConnectorAuditLogItem[];
  next_cursor?: string | null;
  has_more: boolean;
}

/** `GET /v1/connectors/audit-logs` 查询过滤参数。 */
export interface ConnectorAuditLogQuery {
  kind?: string;
  outcome?: ConnectorAuditOutcome;
  bot_id?: string;
  cursor?: string | null;
  limit?: number;
}

/**
 * 外部渠道连接器（Connectors）、联系人白名单与 Bot ACL 授权接口。
 */
export function createConnectorsApi(transport: ApiTransport) {
  return {
    listConnectors: (
      query: { kind?: string; cursor?: string | null; limit?: number } = {},
      signal?: AbortSignal,
    ): Promise<ConnectorListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/connectors', { params: { query }, signal }),
      );
    },

    createConnector: (
      body: CreateConnectorInput,
      signal?: AbortSignal,
    ): Promise<Connector> => {
      return transport.unwrap(
        transport.client.POST('/v1/connectors', { body, signal }),
      );
    },

    getConnector: (cid: string, signal?: AbortSignal): Promise<Connector> => {
      return transport.unwrap(
        transport.client.GET('/v1/connectors/{cid}', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    updateConnector: (
      cid: string,
      body: UpdateConnectorInput,
      signal?: AbortSignal,
    ): Promise<Connector> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/connectors/{cid}', {
          params: { path: { cid } },
          body,
          signal,
        }),
      );
    },

    deleteConnector: (cid: string, signal?: AbortSignal): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/connectors/{cid}', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    startConnector: (cid: string, signal?: AbortSignal): Promise<Connector> => {
      return transport.unwrap(
        transport.client.POST('/v1/connectors/{cid}/start', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    stopConnector: (cid: string, signal?: AbortSignal): Promise<Connector> => {
      return transport.unwrap(
        transport.client.POST('/v1/connectors/{cid}/stop', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    reconnectConnector: (
      cid: string,
      signal?: AbortSignal,
    ): Promise<Connector> => {
      return transport.unwrap(
        transport.client.POST('/v1/connectors/{cid}/reconnect', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    probeConnector: (
      cid: string,
      signal?: AbortSignal,
    ): Promise<AdapterProbeResult> => {
      return transport.unwrap(
        transport.client.POST('/v1/connectors/{cid}/probe', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    getGitHubConnectorStatus: (
      cid: string,
      signal?: AbortSignal,
    ): Promise<GitHubConnectorStatusView> => {
      return transport.unwrap(
        transport.client.GET('/v1/connectors/{cid}/github/status', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    getGitHubConnectorPolicy: (
      signal?: AbortSignal,
    ): Promise<GitHubConnectorPolicy> => {
      return transport.requestJson<GitHubConnectorPolicy>(
        'GET',
        '/v1/connectors/github/policy',
        { signal },
      );
    },

    putGitHubConnectorPolicy: (
      body: GitHubConnectorPolicy,
      signal?: AbortSignal,
    ): Promise<GitHubConnectorPolicy> => {
      return transport.requestJson<GitHubConnectorPolicy>(
        'PUT',
        '/v1/connectors/github/policy',
        { body, signal },
      );
    },

    listConnectorAuditLogs: (
      query: ConnectorAuditLogQuery = {},
      signal?: AbortSignal,
    ): Promise<ConnectorAuditLogListResponse> => {
      const params = new URLSearchParams();
      if (query.kind) params.set('kind', query.kind);
      if (query.outcome) params.set('outcome', query.outcome);
      if (query.bot_id) params.set('bot_id', query.bot_id);
      if (query.cursor) params.set('cursor', query.cursor);
      if (query.limit !== undefined) params.set('limit', String(query.limit));
      const qs = params.toString();
      return transport.requestJson<ConnectorAuditLogListResponse>(
        'GET',
        `/v1/connectors/audit-logs${qs ? `?${qs}` : ''}`,
        { signal },
      );
    },

    listConnectorWhitelist: (
      cid: string,
      signal?: AbortSignal,
    ): Promise<WhitelistListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/connectors/{cid}/whitelist', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    addConnectorWhitelist: (
      cid: string,
      body: WhitelistMemberInput,
      signal?: AbortSignal,
    ): Promise<WhitelistMember> => {
      return transport.unwrap(
        transport.client.POST('/v1/connectors/{cid}/whitelist', {
          params: { path: { cid } },
          body,
          signal,
        }),
      );
    },

    removeConnectorWhitelist: (
      cid: string,
      peerId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/connectors/{cid}/whitelist/{peer_id}', {
          params: { path: { cid, peer_id: peerId } },
          signal,
        }),
      );
    },

    listConnectorBotAcl: (
      cid: string,
      signal?: AbortSignal,
    ): Promise<BotAclListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/connectors/{cid}/bot-acl', {
          params: { path: { cid } },
          signal,
        }),
      );
    },

    grantConnectorBotAcl: (
      cid: string,
      botId: string,
      signal?: AbortSignal,
    ): Promise<BotAclEntry> => {
      return transport.unwrap(
        transport.client.PUT('/v1/connectors/{cid}/bot-acl/{bot_id}', {
          params: { path: { cid, bot_id: botId } },
          signal,
        }),
      );
    },

    revokeConnectorBotAcl: (
      cid: string,
      botId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/connectors/{cid}/bot-acl/{bot_id}', {
          params: { path: { cid, bot_id: botId } },
          signal,
        }),
      );
    },
  };
}

export type ConnectorsApi = ReturnType<typeof createConnectorsApi>;
