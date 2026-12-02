import { useCallback, useRef, useState } from 'react';
import { toast } from 'sonner';

import { useShell } from '@/features/connection';
import { describeError, isConflict } from '@/lib/errors';

export const ALREADY_ANSWERED_TEXT =
  '这条审批已处理（可能是你在其他端批复的），已经更新成最新状态。';

export type ApprovalDecision = 'allow' | 'deny';

export function useAnswer(id: string, expectedRevision?: number) {
  const shell = useShell();
  const locked = useRef(false);
  const [busy, setBusy] = useState<ApprovalDecision | null>(null);
  const [error, setError] = useState<string | null>(null);
  const answer = useCallback(
    async (decision: ApprovalDecision) => {
      if (!shell || locked.current) return;
      locked.current = true;
      setBusy(decision);
      setError(null);
      try {
        await shell.resolveInboxItem(id, {
          kind: 'cmd',
          decision,
          remember_scope: 'once',
          decided_via: 'app',
          ...(expectedRevision !== undefined
            ? { expected_revision: expectedRevision }
            : {}),
        });
      } catch (reason) {
        if (isConflict(reason)) toast(ALREADY_ANSWERED_TEXT);
        else setError(describeError(reason).text);
      } finally {
        locked.current = false;
        setBusy(null);
      }
    },
    [shell, id, expectedRevision],
  );
  return { busy, error, answer };
}
