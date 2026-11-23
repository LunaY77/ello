import type { RecordLine } from '@/lib/api';
import type { DreamWrite } from '@/store/shell';

export interface MemoryChanges {
  writes: DreamWrite[];
  deletes: string[];
}

function argumentName(text: string): string | null {
  try {
    const value: unknown = JSON.parse(text);
    if (value && typeof value === 'object' && 'name' in value) {
      const name = (value as { name: unknown }).name;
      return typeof name === 'string' && name ? name : null;
    }
  } catch {
    // 参数不完整：当作没有名字。
  }
  return null;
}

/** 工具结果里的 `created` 或 `updated`：先看结构化输出，再看给模型的文字。 */
function operationOf(metadata: unknown, output: unknown): string | null {
  if (metadata && typeof metadata === 'object' && 'operation' in metadata) {
    const operation = (metadata as { operation: unknown }).operation;
    if (typeof operation === 'string') return operation;
  }
  if (typeof output === 'string') {
    if (/^Created memory/i.test(output)) return 'created';
    if (/^Updated memory/i.test(output)) return 'updated';
  }
  return null;
}

/**
 * 从一个会话的记录里读出它写了哪些记忆、删了哪些：`memory_write`、`memory_delete` 的调用，
 * 只算结果成功的。同一条记忆先写后删只算删，先删后写只算写。
 */
export function memoryChangesFromRecords(
  records: readonly RecordLine[],
): MemoryChanges {
  const calls = new Map<string, { kind: 'write' | 'delete'; name: string }>();
  const writes = new Map<string, string | null>();
  const deletes = new Set<string>();
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const { item, meta } = line.data;
    if (item.type === 'function_call') {
      const kind =
        item.name === 'memory_write'
          ? 'write'
          : item.name === 'memory_delete'
            ? 'delete'
            : null;
      const name = kind && argumentName(item.arguments);
      if (kind && name) calls.set(item.call_id, { kind, name });
      continue;
    }
    if (item.type !== 'function_call_output') continue;
    const call = calls.get(item.call_id);
    if (!call || (meta.outcome && meta.outcome !== 'success')) continue;
    if (call.kind === 'write') {
      deletes.delete(call.name);
      writes.set(call.name, operationOf(meta.metadata, item.output));
    } else {
      writes.delete(call.name);
      deletes.add(call.name);
    }
  }
  return {
    writes: [...writes].map(([name, operation]) => ({ name, operation })),
    deletes: [...deletes],
  };
}
