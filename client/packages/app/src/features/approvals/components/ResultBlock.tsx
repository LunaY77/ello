import { UNCERTAIN_TEXT } from '../model/status';

import { Folded } from './ActionDetail';

import type { Approval } from '@/lib/api';

/**
 * 回答之后的说明与执行结果。`result` 原样显示：工具报错、会话已不存在这类失败也在这里，
 * 外壳不单独给失败状态，所以这里不替它判断成败。
 */
export function ResultBlock({ approval }: { approval: Approval }) {
  const { status, result } = approval;
  return (
    <div className="flex flex-col gap-1.5 text-xs">
      {status === 'denied' && (
        <p className="text-muted-foreground">你拒绝了，没有执行。</p>
      )}
      {status === 'allowed' && (
        <p className="text-muted-foreground">
          你同意了，Ello 马上会执行，结果出来后会显示在这里。
        </p>
      )}
      {status === 'executing' && (
        <p className="text-muted-foreground">正在执行…</p>
      )}
      {status === 'uncertain' && (
        <p className="text-warning">{UNCERTAIN_TEXT}</p>
      )}
      {(status === 'executed' || status === 'uncertain') && (
        <>
          {status === 'executed' && (
            <p className="text-muted-foreground">
              已执行完。做没做成以下面的结果为准：
            </p>
          )}
          {result ? (
            <Folded text={result} label="执行结果" />
          ) : (
            status === 'executed' && (
              <p className="text-muted-foreground">（没有输出）</p>
            )
          )}
        </>
      )}
    </div>
  );
}
