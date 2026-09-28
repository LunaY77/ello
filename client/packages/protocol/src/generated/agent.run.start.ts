export type AgentName = string;
export type Kind = 'agent.run.start';
export type RunId = string;

/**
 * Agent 运行已被接受。
 */
export interface RunStart {
  agent_name: AgentName;
  kind: Kind;
  run_id: RunId;
}
