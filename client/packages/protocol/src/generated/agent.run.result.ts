export type Kind = 'agent.run.result';
export type Output = string;
export type RunId = string;
export type Turns = number;
export type InputTokens = number;
export type OutputTokens = number;
export type Requests = number;
export type ToolCalls = number;

/**
 * 运行成功结束。
 */
export interface RunResult {
  kind: Kind;
  output: Output;
  run_id: RunId;
  turns: Turns;
  usage: Usage;
}
/**
 * 一次运行累计的模型用量。
 */
export interface Usage {
  input_tokens: InputTokens;
  output_tokens: OutputTokens;
  requests: Requests;
  tool_calls: ToolCalls;
}
