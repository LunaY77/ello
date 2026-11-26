import { useCallback, useRef, useState } from 'react';
import { toast } from 'sonner';

import { useShell } from '@/features/connection';
import type { ApprovalDecision } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';

/** 409 `B2013`：已经在飞书或别处批复过。 */
export const ALREADY_ANSWERED_TEXT =
  '这条审批已处理（可能是你在飞书批复的），已经更新成最新状态。';

/**
 * 批复一条审批。点击之后进入处理中，请求返回之前再点不会发第二次请求；
 * 409 当作“别处已处理”，提示并显示重读后的状态；其他错误留在按钮下面，可以再点。
 */
export function useAnswer(id: number) {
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
        await shell.answerApproval(id, decision);
      } catch (reason) {
        if (isConflict(reason)) toast(ALREADY_ANSWERED_TEXT);
        else setError(describeError(reason).text);
      } finally {
        locked.current = false;
        setBusy(null);
      }
    },
    [shell, id],
  );
  return { busy, error, answer };
}
