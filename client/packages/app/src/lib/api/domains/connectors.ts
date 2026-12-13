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
