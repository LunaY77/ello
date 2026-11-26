import { Pencil, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router';
import { toast } from 'sonner';

import { isRevisionConflict, saveErrorText } from '../model/save-error';
import { typeInfo } from '../model/types';
import {
  bodyProblem,
  descriptionProblem,
  sameDraft,
  type TopicDraft,
} from '../model/validate';

import { useLeaveGuard } from './LeaveGuard';
import { TopicFields } from './TopicFields';

import { ConfirmDialog } from '@/components/confirm';
import { Button } from '@/components/ui/button';
import { paths } from '@/config/paths';
import { useShell } from '@/features/connection';
import { Markdown } from '@/features/session';
import { ApiError, type MemoryTopic } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { localDateTime } from '@/utils/format';

const fields = (topic: MemoryTopic): TopicDraft => ({
  description: topic.description,
  type: topic.type,
  body: topic.body,
});

/**
 * 一条记忆：看（正文按 Markdown 渲染）、编辑、删除。
 *
 * 编辑时记着它是从哪一版开始改的（`base`）。外壳里的最新版本（`latest`，来自变化通知）和它不同、
 * 而主人已经改过时，显示“刚被改过”：并排给出最新版本和主人自己的修改，由主人选覆盖或放弃，
 * 主人写的内容在选之前一直留在编辑框里。还没改过时直接换成最新版本。
 */
export function TopicEditor({
  initial,
  latest,
}: {
  /** 第一次读到的版本。 */
  initial: MemoryTopic;
  /** 外壳里现在的版本；null 是这条记忆被删掉了。 */
  latest: MemoryTopic | null;
}) {
  const shell = useShell();
  const navigate = useNavigate();
  const name = initial.name;
  const [base, setBase] = useState(initial);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState<TopicDraft>(() => fields(initial));
  const [saving, setSaving] = useState(false);
  const [showProblems, setShowProblems] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [discarding, setDiscarding] = useState(false);
  /** 打开删除确认框时看到的版本；确认只删这一版。null 是没有打开。 */
  const [deleting, setDeleting] = useState<{ revision: string } | null>(null);

  const dirty = editing && !sameDraft(draft, fields(base));
  const stale = latest === null || latest.revision !== base.revision;
  /** 主人改过、或它被删掉了，而外壳里已经不是开始编辑时的那一版。 */
  const conflict = editing && stale && (dirty || latest === null);
  const guard = useLeaveGuard(dirty);
  /** 没在编辑时显示外壳里的最新版本；删掉之后显示最后读到的。 */
  const shown = editing ? base : (latest ?? base);

  // 还没改过就被别处改了：直接换成最新版本。
  useEffect(() => {
    if (!editing || dirty || !stale || !latest) return;
    setBase(latest);
    setDraft(fields(latest));
    toast.info('这条记忆刚被改过，已换成最新版本。');
  }, [editing, dirty, stale, latest]);

  const startEditing = () => {
    setBase(shown);
    setDraft(fields(shown));
    setShowProblems(false);
    setFormError(null);
    setEditing(true);
  };

  const stopEditing = () => {
    setEditing(false);
    setFormError(null);
    setShowProblems(false);
  };

  const save = async (expected: string | null) => {
    if (!shell) return;
    setShowProblems(true);
    if (descriptionProblem(draft.description) || bodyProblem(draft.body))
      return;
    setSaving(true);
    setFormError(null);
    try {
      const saved = await shell.saveMemory(
        name,
        {
          description: draft.description.trim(),
          type: draft.type,
          body: draft.body.trim(),
        },
        expected,
      );
      setBase(saved);
      setDraft(fields(saved));
      stopEditing();
      toast.success('已保存');
    } catch (error) {
      // 版本不符：外壳已经重读，`latest` 变了，下面的“刚被改过”会出现，主人的内容还在。
      if (!isRevisionConflict(error)) setFormError(saveErrorText(error));
    } finally {
      setSaving(false);
    }
  };

  const discard = () => {
    // 放弃：回到最新版本；它被删掉了就回到列表。
    if (!latest) {
      guard.allow();
      void navigate(paths.memory.getHref());
      return;
    }
    stopEditing();
  };

  return (
    <div className="flex flex-col gap-5">
      {guard.dialog}
      <div className="flex flex-wrap items-start gap-3">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <h1 className="font-mono text-lg font-medium break-all">{name}</h1>
          <p className="flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground">
            <span>
              {typeInfo(shown.type).label}
              <span className="ml-1 font-mono text-2xs">{shown.type}</span>
            </span>
            <span aria-hidden>·</span>
            <span className="tabular-nums">
              更新于 {localDateTime(shown.updated_at)}
            </span>
          </p>
        </div>
        {!editing && latest && (
          <div className="flex shrink-0 items-center gap-1">
            <Button variant="outline" size="sm" onClick={startEditing}>
              <Pencil />
              编辑
            </Button>
            <Button
              variant="ghost"
              size="sm"
              aria-label={`删除：${name}`}
              onClick={() => {
                setDeleting({ revision: latest.revision });
              }}
            >
              <Trash2 />
              删除
            </Button>
          </div>
        )}
      </div>

      {!editing && !latest && (
        <p
          role="status"
          className="rounded-lg border border-warning/40 px-3 py-2 text-sm text-warning"
        >
          这条记忆已经被删掉了，下面是最后读到的内容。
        </p>
      )}

      {!editing && (
        <>
          <p className="text-sm text-muted-foreground">{shown.description}</p>
          <div className="rounded-lg border border-border px-4 py-3">
            <Markdown text={shown.body} streaming={false} />
          </div>
        </>
      )}

      {conflict && (
        <Conflict
          latest={latest}
          saving={saving}
          onOverwrite={() => void save(latest?.revision ?? null)}
          onDiscard={discard}
        />
      )}

      {editing && (
        <form
          className="flex flex-col gap-4"
          onSubmit={(event) => {
            event.preventDefault();
            void save(base.revision);
          }}
        >
          <TopicFields
            draft={draft}
            onChange={setDraft}
            disabled={saving}
            showProblems={showProblems}
          />
          {formError && (
            <p role="alert" className="text-sm text-destructive">
              {formError}
            </p>
          )}
          <div className="flex items-center gap-2">
            <Button
              type="submit"
              disabled={saving || !dirty || conflict}
              title={conflict ? '先在上面选择怎么处理最新版本' : undefined}
            >
              {saving ? '正在保存…' : '保存'}
            </Button>
            <Button
              type="button"
              variant="ghost"
              disabled={saving}
              onClick={() => {
                if (dirty) setDiscarding(true);
                else stopEditing();
              }}
            >
              取消
            </Button>
          </div>
        </form>
      )}

      <ConfirmDialog
        open={discarding}
        onOpenChange={setDiscarding}
        title="放弃这次修改？"
        description="你改过的内容不会保存。"
        confirmLabel="放弃修改"
        destructive
        onConfirm={() => {
          stopEditing();
          return Promise.resolve();
        }}
      />
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) setDeleting(null);
        }}
        title="删除这条记忆？"
        description={
          deleting && latest && latest.revision !== deleting.revision
            ? `「${name}」在你打开这个确认框之后被改过了。确认只会删除你打开时看到的那一版，它已经变了，所以会被拒绝，不会删掉新内容。`
            : `「${name}」删掉后 Ello 不会再记得它，不能恢复。`
        }
        confirmLabel="删除"
        destructive
        onConfirm={async () => {
          if (!shell || !deleting) return;
          try {
            await shell.deleteMemory(name, deleting.revision);
          } catch (error) {
            if (error instanceof ApiError && error.code === 'B2301') {
              toast.info('它已经被删掉了。');
              return;
            }
            // 版本不符：不重试。外壳已重读，页面显示的是新版本。
            if (isRevisionConflict(error)) {
              toast.error('这条记忆刚被改过，没有删除。页面已换成最新版本。');
              return;
            }
            throw new Error(describeError(error).text, { cause: error });
          }
          guard.allow();
          void navigate(paths.memory.getHref());
          toast.success('已删除');
        }}
      />
    </div>
  );
}

/** 编辑期间它被改过或删掉了：并排给出最新版本，主人的修改留在下面的编辑框里。 */
function Conflict({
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
