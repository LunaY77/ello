import { typeInfo } from '../model/types';

import { Button } from '@/components/ui/button';
import type { MemoryTopic } from '@/lib/api';
import { localDateTime } from '@/utils/format';

/** 编辑期间它被改过或删掉了：并排给出最新版本，主人的修改留在下面的编辑框里。 */
export function TopicConflict({
  latest,
  saving,
  onOverwrite,
  onDiscard,
}: {
  latest: MemoryTopic | null;
  saving: boolean;
  onOverwrite: () => void;
  onDiscard: () => void;
}) {
  return (
    <section
      role="alert"
      aria-label="这条记忆刚被改过"
      className="flex flex-col gap-3 rounded-lg border border-warning/50 bg-warning/5 px-4 py-3"
    >
      <div className="flex flex-col gap-1">
        <h2 className="text-sm font-medium text-warning">
          {latest ? '这条记忆刚被改过' : '这条记忆刚被删掉了'}
        </h2>
        <p className="text-xs text-muted-foreground">
          你编辑的时候，Ello、一次整理或别处改了它。你写的内容还在下面的编辑框里，没有丢。
          {latest
            ? '覆盖会用你的内容替换它现在的样子；放弃会丢掉你的修改，换成最新版本。'
            : '重新创建会用你的内容再写一条；放弃会丢掉你的修改。'}
        </p>
      </div>
      {latest && (
        <div className="flex flex-col gap-1.5 rounded-md border border-border bg-background px-3 py-2">
          <p className="text-2xs font-medium text-muted-foreground">
            现在的版本 · {typeInfo(latest.type).label} ·{' '}
            {localDateTime(latest.updated_at)}
          </p>
          <p className="text-sm">{latest.description}</p>
          <pre className="max-h-56 overflow-y-auto font-mono text-xs leading-relaxed break-words whitespace-pre-wrap text-muted-foreground">
            {latest.body}
          </pre>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" disabled={saving} onClick={onOverwrite}>
          {latest ? '用我的覆盖' : '用我的内容重新创建'}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={saving}
          onClick={onDiscard}
        >
          {latest ? '放弃我的修改' : '放弃，回到列表'}
        </Button>
      </div>
    </section>
  );
}
