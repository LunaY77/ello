import { useCallback, useRef, useState } from 'react';
import { toast } from 'sonner';

import { useShell } from '@/features/connection';
import { createIdempotencyKey } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';

export const ALREADY_ANSWERED_TEXT =
  '这条审批已处理（可能是你在其他端批复的），已经更新成最新状态。';

export type ApprovalDecision = 'allow' | 'deny';

export function useAnswer(
  id: string,
  expectedRevision?: number,
  expectedArgsHash?: string | null,
) {
  const shell = useShell();
  const locked = useRef(false);
  const idempotencyKeysRef = useRef<Map<string, string>>(new Map());
  const [busy, setBusy] = useState<ApprovalDecision | null>(null);
  const [error, setError] = useState<string | null>(null);
  const answer = useCallback(
    async (decision: ApprovalDecision) => {
      if (!shell || locked.current) return;
      locked.current = true;
      setBusy(decision);
      setError(null);
      const cacheKey = `${id}:${expectedRevision ?? ''}:${decision}`;
      let idempotencyKey = idempotencyKeysRef.current.get(cacheKey);
      if (!idempotencyKey) {
        idempotencyKey = createIdempotencyKey();
        idempotencyKeysRef.current.set(cacheKey, idempotencyKey);
      }
      try {
        await shell.resolveInboxItem(
          id,
          {
            kind: 'cmd',
            decision,
            remember_scope: 'once',
            decided_via: 'app',
            ...(expectedRevision !== undefined
              ? { expected_revision: expectedRevision }
              : {}),
            ...(expectedArgsHash
              ? { expected_args_hash: expectedArgsHash }
              : {}),
          },
          idempotencyKey,
        );
      } catch (reason) {
        if (isConflict(reason)) toast(ALREADY_ANSWERED_TEXT);
        else setError(describeError(reason).text);
      } finally {
        locked.current = false;
        setBusy(null);
      }
    },
    [shell, id, expectedRevision, expectedArgsHash],
  );
  return { busy, error, answer };
}
