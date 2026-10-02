import type { PartDeltaEvent } from '@ello/protocol';
import type { ResponsePart } from './types.js';

type Delta = PartDeltaEvent['delta'];
type Details = Record<string, unknown> | null;

/** Pydantic AI `delta.apply(part)` 的移植；增量的种类与 part 不符时返回 null（忽略该增量）。 */
export function applyDelta(part: ResponsePart, delta: Delta): ResponsePart | null {
  switch (delta.part_delta_kind) {
    case 'text':
      if (part.part_kind !== 'text') return null;
      return {
        ...part,
        content: part.content + delta.content_delta,
        provider_details: mergeDetails(part.provider_details, delta.provider_details),
        provider_name: delta.provider_name ?? part.provider_name,
      };
    case 'thinking':
      if (part.part_kind !== 'thinking') return null;
      return {
        ...part,
        content: delta.content_delta !== null ? part.content + delta.content_delta : part.content,
        signature: delta.signature_delta ?? part.signature,
        provider_details: mergeDetails(part.provider_details, delta.provider_details),
        provider_name: delta.provider_name ?? part.provider_name,
      };
    case 'tool_call': {
      if (part.part_kind !== 'tool-call') return null;
      const args = applyArgs(part.args, delta.args_delta);
      if (args === undefined) return null;
      return {
        ...part,
        tool_name: part.tool_name + (delta.tool_name_delta ?? ''),
        args,
        tool_call_id: delta.tool_call_id ?? part.tool_call_id,
        provider_details: mergeDetails(part.provider_details, delta.provider_details),
        provider_name: delta.provider_name ?? part.provider_name,
      } as ResponsePart;
    }
  }
}

type Args = Extract<ResponsePart, { part_kind: 'tool-call' }>['args'];

function applyArgs(args: Args, delta: unknown): Args | undefined {
  if (delta === null || delta === undefined) return args;
  if (typeof delta === 'string') {
    if (args !== null && typeof args !== 'string') return undefined;
    return (args ?? '') + delta;
  }
  if (typeof args === 'string') return undefined;
  return { ...(args ?? {}), ...(delta as Record<string, unknown>) } as Args;
}

function mergeDetails(base: Details, delta: Details): Details {
  return delta ? { ...(base ?? {}), ...delta } : base;
}
