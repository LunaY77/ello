import { Terminal, Trash2 } from 'lucide-react';
import { useEffect, useRef, useState, type KeyboardEvent } from 'react';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

interface TerminalLine {
  id: string;
  kind: 'cmd' | 'out' | 'ok' | 'err';
  text: string;
}

const INITIAL_LINES: readonly TerminalLine[] = [
  { id: 'init-1', kind: 'cmd', text: 'pytest tests/test_agents.py -q' },
  { id: 'init-2', kind: 'ok', text: '42 passed in 2.74s' },
];

export interface TerminalTabProps {
  sessionId: string | null;
}

export function TerminalTab({ sessionId }: TerminalTabProps) {
  const { t } = useI18n();
  const shell = useShell();
  const { data: workbench } = useWorkbench();

  const [lines, setLines] = useState<TerminalLine[]>([...INITIAL_LINES]);
  const [command, setCommand] = useState('');
  const [running, setRunning] = useState(false);

  const outputRef = useRef<HTMLDivElement>(null);
  const seqRef = useRef(0);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    const el = outputRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [lines]);

  const meta = sessionId ? workbench?.sessionMeta[sessionId] : undefined;
  const project = meta?.projectId
    ? workbench?.projects.find((p) => p.id === meta.projectId)
    : workbench?.projects[0];
  const workspacePath = project?.path ?? '~/code/ello';
  const branch = meta?.branch ?? 'master';

  const nextId = () => {
    seqRef.current += 1;
    return `term-${seqRef.current}`;
  };

  const runCommand = async () => {
    const trimmed = command.trim();
    if (!trimmed || running) return;
    setCommand('');

    if (trimmed === 'clear') {
      setLines([]);
      return;
    }

    setLines((prev) => [...prev, { id: nextId(), kind: 'cmd', text: trimmed }]);

    if (!shell) return;

    setRunning(true);
    try {
      const result = await shell.api.runTerminalCommand(trimmed);
      if (!mountedRef.current) return;
      if (result.output) {
        setLines((prev) => [
          ...prev,
          {
            id: nextId(),
            kind: result.ok ? 'ok' : 'err',
            text: result.output,
          },
        ]);
      }
    } catch (err) {
      if (!mountedRef.current) return;
      setLines((prev) => [
        ...prev,
        {
          id: nextId(),
          kind: 'err',
          text: err instanceof Error ? err.message : String(err),
        },
      ]);
    } finally {
      if (mountedRef.current) setRunning(false);
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      void runCommand();
    }
  };

  return (
    <div className="grid h-full grid-rows-[38px_minmax(0,1fr)_auto] bg-background">
      <div className="flex items-center gap-2 border-b border-border bg-sidebar pr-2 pl-3 text-xs text-muted-foreground">
        <Terminal aria-hidden className="size-3.5 shrink-0" />
        <span className="truncate font-mono text-foreground">
          {workspacePath}
        </span>
        <span className="shrink-0 font-mono text-muted-foreground">
          ({branch})
        </span>
        <span className="flex-1" />
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t('term.clear')}
              onClick={() => {
                setLines([]);
              }}
            >
              <Trash2 aria-hidden className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" align="end">
            {t('term.clear')}
          </TooltipContent>
        </Tooltip>
      </div>

      <div
        ref={outputRef}
        role="log"
        aria-live="polite"
        className="grid content-start gap-1.5 overflow-y-auto overscroll-contain px-3.5 py-3 font-mono text-xs leading-relaxed text-muted-foreground"
      >
        {lines.map((line) => (
          <div
            key={line.id}
            className={cn(
              'break-words whitespace-pre-wrap',
              line.kind === 'cmd' && 'text-foreground',
              line.kind === 'ok' && 'text-success',
              line.kind === 'err' && 'text-destructive',
            )}
          >
            {line.kind === 'cmd' ? (
              <span aria-hidden className="mr-1.5 text-link">
                $
              </span>
            ) : null}
            {line.text}
          </div>
        ))}
      </div>

      <div className="flex items-center gap-2 border-t border-border bg-sidebar px-3 py-2 font-mono text-xs">
        <span aria-hidden className="shrink-0 text-link">
          $
        </span>
        <label className="sr-only" htmlFor="ws-terminal-input">
          {t('term.placeholder')}
        </label>
        <input
          id="ws-terminal-input"
          type="text"
          value={command}
          disabled={running}
          onChange={(event) => {
            setCommand(event.target.value);
          }}
          onKeyDown={handleKeyDown}
          placeholder={t('term.placeholder')}
          autoComplete="off"
          spellCheck={false}
          className="min-w-0 flex-1 border-0 bg-transparent font-mono text-xs text-foreground placeholder:text-muted-foreground focus:outline-none disabled:opacity-60"
        />
      </div>
    </div>
  );
}
