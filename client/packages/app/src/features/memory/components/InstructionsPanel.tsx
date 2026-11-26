import { useQuery } from '@tanstack/react-query';
import { useCallback, useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';

import { isRevisionConflict, saveErrorText } from '../model/save-error';

import { useLeaveGuard } from './LeaveGuard';
import { ReadState } from './ReadState';

import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import { queryKeys, useShell } from '@/features/connection';
import type { InstructionFile, InstructionKey } from '@/lib/api';
import { describeError } from '@/lib/errors';

const FILES: { key: InstructionKey; name: string; what: string }[] = [
  {
    key: 'agents_md',
    name: 'AGENTS.md',
    what: '跨工具共用的约定，别的编程工具也读这个文件名。',
  },
  {
    key: 'ello_md',
    name: 'ELLO.md',
    what: '只给 Ello 的补充，排在 AGENTS.md 后面。',
  },
];

/** 指令：两个手写文件的查看与编辑。 */
export function InstructionsPanel() {
  const shell = useShell();
  const query = useQuery({
    queryKey: queryKeys.instructions(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.instructions(signal);
    },
    enabled: shell !== null,
  });
  const state = {
    status: query.isError
      ? ('error' as const)
      : query.data
        ? ('ready' as const)
        : ('loading' as const),
    files: query.data ?? null,
    error: query.error ? describeError(query.error) : null,
  };
  const [dirty, setDirty] = useState<Record<InstructionKey, boolean>>({
    agents_md: false,
    ello_md: false,
  });
  const guard = useLeaveGuard(dirty.agents_md || dirty.ello_md);
  const handleDirty = useCallback((key: InstructionKey, value: boolean) => {
    setDirty((current) =>
      current[key] === value ? current : { ...current, [key]: value },
    );
  }, []);
  return (
    <>
      {guard.dialog}
      <div className="flex flex-col gap-1 text-sm text-muted-foreground">
        <p>
          这两个文件是你手写的指令：Ello 每次运行都会读，Ello 自己不会改它们。
        </p>
        <p>
          和“记忆”不同：记忆是 Ello
          自己记、也会自己改和删的；指令是你定的规矩，只有你能改。
        </p>
      </div>
      <ReadState
        status={state.status}
        hasContent={state.files !== null}
        what="指令"
        error={state.error}
        onRetry={() => void query.refetch()}
      >
        {state.files &&
          FILES.map((file) => {
            const latest = state.files?.[file.key];
            if (!latest) return null;
            return (
              <InstructionEditor
                key={file.key}
                fileKey={file.key}
                name={file.name}
                what={file.what}
                latest={latest}
                onDirty={handleDirty}
              />
            );
          })}
      </ReadState>
    </>
  );
}

/**
 * 一个指令文件。和记忆一样：记着是从哪一版开始改的，外壳里已经不是这一版而主人改过时，
 * 并排给出最新版本和主人的修改，由主人选覆盖或放弃；没改过时直接换成最新版本。
 */
function InstructionEditor({
  fileKey,
  name,
  what,
  latest,
  onDirty,
}: {
  fileKey: InstructionKey;
  name: string;
  what: string;
  latest: InstructionFile;
  onDirty: (key: InstructionKey, dirty: boolean) => void;
}) {
  const shell = useShell();
  const [base, setBase] = useState(latest);
  const [draft, setDraft] = useState(latest.text);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  const [error, setError] = useState<string | null>(null);
  const dirty = draft !== base.text;
  const stale = latest.revision !== base.revision;
  const conflict = stale && dirty;
  useEffect(() => {
    onDirty(fileKey, dirty);
  }, [dirty, fileKey, onDirty]);
  useEffect(() => {
    if (!stale || dirty) return;
    // 没改过就被别处改了：直接换成最新版本。
    setBase(latest);
    setDraft(latest.text);
    setError(null);
    toast.info(`${name} 刚被改过，已换成最新版本。`);
  }, [stale, dirty, latest, name]);

  const save = async (expected: string | null) => {
    if (!shell || savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    setError(null);
    try {
      const saved = await shell.saveInstruction(fileKey, draft, expected);
      setBase(saved);
      toast.success(`${name} 已保存`);
    } catch (reason) {
      // 版本不符：外壳已经重读，`latest` 变了，“刚被改过”随之出现，主人的内容还在。
      if (!isRevisionConflict(reason)) setError(saveErrorText(reason));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  return (
    <section
      aria-label={name}
      className="flex flex-col gap-2 rounded-lg border border-border px-4 py-3"
    >
      <div className="flex items-baseline gap-2">
        <h2 className="font-mono text-sm font-medium">{name}</h2>
        <span className="text-xs text-muted-foreground">{what}</span>
        {base.revision === null && !dirty && (
          <span className="ml-auto shrink-0 text-2xs text-muted-foreground">
            还没有这个文件
          </span>
        )}
      </div>
      {conflict && (
        <div
          role="alert"
          className="flex flex-col gap-2.5 rounded-md border border-warning/50 bg-warning/5 px-3 py-2.5"
        >
          <p className="text-sm font-medium text-warning">{name} 刚被改过</p>
          <p className="text-xs text-muted-foreground">
            你编辑的时候文件在别处被改了。你写的内容还在下面的编辑框里，没有丢。覆盖会用你的内容替换它现在的样子。
          </p>
          <pre className="max-h-48 overflow-y-auto rounded-md border border-border bg-background px-3 py-2 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap text-muted-foreground">
            {latest.text || '（现在是空的）'}
          </pre>
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              disabled={saving}
              onClick={() => void save(latest.revision)}
            >
              用我的覆盖
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={saving}
              onClick={() => {
                setBase(latest);
                setDraft(latest.text);
                setError(null);
              }}
            >
              放弃我的修改
            </Button>
          </div>
        </div>
      )}
      <Textarea
        value={draft}
        disabled={saving}
        spellCheck={false}
        aria-label={`${name} 的内容`}
        placeholder="Markdown 纯文本。这里写的每一行，Ello 每次运行都会看到。"
        onChange={(event) => {
          setDraft(event.target.value);
          setError(null);
        }}
        className="min-h-48 resize-y font-mono text-[calc(13rem/14)] leading-relaxed"
      />
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="flex items-center gap-2">
        <Button
          size="sm"
          disabled={saving || !dirty || conflict}
          title={conflict ? '先在上面选择怎么处理最新版本' : undefined}
          onClick={() => void save(base.revision)}
        >
          {saving ? '正在保存…' : '保存'}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          disabled={saving || !dirty}
          onClick={() => {
            setDraft(base.text);
            setError(null);
          }}
        >
          还原
        </Button>
      </div>
    </section>
  );
}
