import type { Agent, RawEnvelope } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

/**
 * 一个外部 Harness 子会话已读到的原始记录（`GET /v1/sessions/{id}/raw`）：按 `seq` 升序、不重复。
 * `lastSeq` 是读到的最后一行（还没读过为 -1），下一次从它之后续取。
 * `missing`：外壳说这个会话没有原始记录（404 `A0007`），例如运行还没开始写。
 */
export interface RawRecords {
  lines: readonly RawEnvelope[];
  lastSeq: number;
  status: 'loading' | 'ready' | 'missing' | 'error';
  error: ErrorView | null;
}

/** `GET /v1/agents`：按名字查描述与 Harness。读一次，重连时重读。 */
export interface AgentCatalog {
  byName: Record<string, Agent>;
  status: 'idle' | 'loading' | 'ready' | 'error';
}

export interface ShellDelegationState {
  /** key 是会话 ID。 */
  raw: Record<string, RawRecords>;
  agents: AgentCatalog;
  /**
   * 还没有运行过的子会话在父会话里收到的回执状态（`delegation.done` 的 `status`），key 是子会话 ID。
   * 排队中被撤销的委派只有这份回执：子会话对象上没有运行、也没有结果。
   */
  receipts: Record<string, string>;
}

export const EMPTY_RAW: RawRecords = {
  lines: [],
  lastSeq: -1,
  status: 'loading',
  error: null,
};

export const initialDelegationState: ShellDelegationState = {
  raw: {},
  agents: { byName: {}, status: 'idle' },
  receipts: {},
};
