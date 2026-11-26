import { useRef, useState } from 'react';
import { useNavigate } from 'react-router';
import { toast } from 'sonner';

import { isRevisionConflict, saveErrorText } from '../model/save-error';
import {
  bodyProblem,
  descriptionProblem,
  nameProblem,
  sameDraft,
  type TopicDraft,
} from '../model/validate';

import { useLeaveGuard } from './LeaveGuard';
import { TopicFields } from './TopicFields';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { paths } from '@/config/paths';
import { useShell } from '@/features/connection';

const EMPTY: TopicDraft = { description: '', type: 'user', body: '' };

/** 新建一条记忆：名字、类型、描述、正文。名字用小写字母、数字和连字符；`memory` 是保留名。 */
export function NewTopic() {
  const shell = useShell();
  const navigate = useNavigate();
  const [name, setName] = useState('');
  const [draft, setDraft] = useState<TopicDraft>(EMPTY);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  const [showProblems, setShowProblems] = useState(false);
  const [taken, setTaken] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const dirty = name !== '' || !sameDraft(draft, EMPTY);
  const guard = useLeaveGuard(dirty);
  const problem = taken
    ? '已经有一条叫这个名字的记忆了（也可能是同名文件的格式坏了，见列表里“读不出来的文件”）。换一个名字，或者去改那一条。'
    : name || showProblems
      ? nameProblem(name)
      : null;

  const submit = async () => {
    if (!shell || savingRef.current) return;
    setShowProblems(true);
    if (
      nameProblem(name) ||
      descriptionProblem(draft.description) ||
      bodyProblem(draft.body)
    )
      return;
    savingRef.current = true;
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
        null,
      );
      guard.allow();
      void navigate(paths.memory.getTopicHref(saved.name), { replace: true });
      toast.success('已创建');
    } catch (error) {
      // 新建时版本不符只有一种意思：这个名字已经有了。
      if (isRevisionConflict(error)) setTaken(true);
      else setFormError(saveErrorText(error));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  return (
    <form
      className="flex flex-col gap-5"
      onSubmit={(event) => {
        event.preventDefault();
        void submit();
      }}
    >
      {guard.dialog}
      <div className="flex flex-col gap-1">
        <h1 className="text-lg font-medium">新建记忆</h1>
        <p className="text-xs text-muted-foreground">
          写下希望 Ello 长期记住的事。Ello
          之后每次运行都能看到记忆的索引，需要时再读正文。
        </p>
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="memory-name">名字</Label>
        <Input
          id="memory-name"
          value={name}
          disabled={saving}
          autoComplete="off"
          spellCheck={false}
          placeholder="例如 commit-prefix"
          aria-invalid={problem ? true : undefined}
          aria-describedby={problem ? 'memory-name-problem' : undefined}
          className="font-mono"
          onChange={(event) => {
            setName(event.target.value);
            setTaken(false);
            setFormError(null);
          }}
        />
        {problem ? (
          <p
            id="memory-name-problem"
            role="alert"
            className="text-xs text-destructive"
          >
            {problem}
          </p>
        ) : (
          <p className="text-xs text-muted-foreground">
            小写字母、数字和连字符（-），建好之后不能改名。
          </p>
        )}
      </div>
      <TopicFields
        draft={draft}
        onChange={(next) => {
          setDraft(next);
          setFormError(null);
        }}
        disabled={saving}
        showProblems={showProblems}
      />
      {formError && (
        <p role="alert" className="text-sm text-destructive">
          {formError}
        </p>
      )}
      <div className="flex items-center gap-2">
        <Button type="submit" disabled={saving}>
          {saving ? '正在创建…' : '创建'}
        </Button>
        <Button
          type="button"
          variant="ghost"
          disabled={saving}
          onClick={() => void navigate(paths.memory.getHref())}
        >
          取消
        </Button>
      </div>
    </form>
  );
}
