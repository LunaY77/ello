import { useQueryClient } from '@tanstack/react-query';
import { useCallback, useRef, useState } from 'react';

import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { InboxKind, InboxResolveRequest } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { translate, type Locale } from '@/lib/i18n';

export const ALREADY_ANSWERED_KEY = 'approval.alreadyAnswered' as const;

export function alreadyAnsweredText(locale: Locale = 'zh-CN'): string {
  return translate(locale, ALREADY_ANSWERED_KEY);
}

export type ApprovalDecision = 'allow' | 'deny';

export type HighRiskApprovalKind =
  'cmd' | 'browser_write' | 'computer_foreground';

export interface UseAnswerOptions {
  kind?: InboxKind;
  expectedRevision?: number;
  expectedArgsHash?: string | null;
  onAlreadyResolved?: () => void;
}

function createStableKey(id: string, decision: ApprovalDecision): string {
  const rand =
    typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
      ? crypto.randomUUID()
      : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
  return `inbox-resolve-${id}-${decision}-${rand}`;
}

function toHighRiskKind(kind?: InboxKind): HighRiskApprovalKind {
  if (kind === 'browser_write' || kind === 'computer_foreground') return kind;
  return 'cmd';
}

export function useAnswer(
  id: string,
  revisionOrOptions?: number | UseAnswerOptions,
) {
  const options: UseAnswerOptions =
    typeof revisionOrOptions === 'number'
      ? { expectedRevision: revisionOrOptions }
      : (revisionOrOptions ?? {});
  const { kind, expectedRevision, expectedArgsHash, onAlreadyResolved } =
    options;

  const { locale } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const locked = useRef(false);
  const keyRef = useRef<{
    decision: ApprovalDecision;
    key: string;
  } | null>(null);
  const [busy, setBusy] = useState<ApprovalDecision | null>(null);
  const [errorReason, setErrorReason] = useState<unknown>(null);
  const [resolvedElsewhere, setResolvedElsewhere] = useState(false);

  const error =
    errorReason !== null ? describeError(errorReason, locale).text : null;

  const answer = useCallback(
    async (decision: ApprovalDecision) => {
      if (!shell || locked.current) return;
      locked.current = true;
      setBusy(decision);
      setErrorReason(null);

      // 同一次动作点击重试保持相同 Idempotency-Key；换动作生成新 key
      if (!keyRef.current || keyRef.current.decision !== decision) {
        keyRef.current = {
          decision,
          key: createStableKey(id, decision),
        };
      }
      const idempotencyKey = keyRef.current.key;
      const resolveKind = toHighRiskKind(kind);

      const payload: InboxResolveRequest = {
        kind: resolveKind,
        decision,
        // 仅 cmd 审批允许携带 remember_scope；browser_write / computer_foreground 高危审批禁止持久化免审字段。
        ...(resolveKind === 'cmd' ? { remember_scope: 'once' } : {}),
        decided_via: 'app',
        ...(expectedRevision !== undefined
          ? { expected_revision: expectedRevision }
          : {}),
        ...(expectedArgsHash ? { expected_args_hash: expectedArgsHash } : {}),
      };

      try {
        const result = await shell.resolveInboxItem(
          id,
          payload,
          idempotencyKey,
        );
        keyRef.current = null;
        if (
          'already_resolved' in result &&
          (result as { already_resolved?: boolean }).already_resolved === true
        ) {
          setResolvedElsewhere(true);
          onAlreadyResolved?.();
        }
      } catch (reason) {
        if (isConflict(reason)) {
          keyRef.current = null;
          setResolvedElsewhere(true);
          void queryClient.invalidateQueries({ queryKey: ['inbox'] });
          onAlreadyResolved?.();
        } else {
          setErrorReason(reason);
        }
      } finally {
        locked.current = false;
        setBusy(null);
      }
    },
    [
      shell,
      id,
      kind,
      expectedRevision,
      expectedArgsHash,
      queryClient,
      onAlreadyResolved,
    ],
  );

  return { busy, error, resolvedElsewhere, answer };
}
