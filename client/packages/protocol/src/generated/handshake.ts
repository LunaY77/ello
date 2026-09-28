export type Capabilities = string[];
export type DaemonId = string;
export type ElloHome = string;
export type Kind = 'handshake';
export type ProtocolVersion = 'v1';
export type ServerVersion = string;

/**
 * 连接的协议版本、Server 身份与能力。
 */
export interface Handshake {
  capabilities: Capabilities;
  daemon_id: DaemonId;
  ello_home: ElloHome;
  kind: Kind;
  protocol_version: ProtocolVersion;
  server_version: ServerVersion;
}
