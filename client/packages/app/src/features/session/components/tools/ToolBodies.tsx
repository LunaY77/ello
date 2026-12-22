import { useState, type ReactNode } from 'react';

import {
  formatToolArguments,
  outputText,
  type BuiltinView,
  type ToolCall,
  type ToolView,
} from '../../model/tool-view';
import { TranscriptErrorBoundary } from '../transcript/TranscriptErrorBoundary';

import { DiffView } from './DiffView';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const OUTPUT_LINES = 20;
const GENERIC_LINES = 40;

export function ToolPanel({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        'max-h-[calc(320rem/14)] overflow-auto rounded-md border border-border bg-card p-2 font-mono text-xs leading-[1.6]',
        className,
      )}
    >
      {children}
    </div>
  );
}

/** 展开内容：内置工具按工具名渲染；其余走通用渲染（参数与结果），外层由错误边界兜底绝不崩溃。 */
export function ToolBody({
  view,
  call,
}: {
  view: ToolView;
  call: ToolCall;
}): ReactNode {
  const { pick } = useI18n();
  return (
    <TranscriptErrorBoundary
      resetKey={call.callId}
      compact
      label={pick({
        zh: '工具详情渲染异常，已安全降级',
        en: 'Tool details failed to render',
      })}
    >
      <ToolBodyContent view={view} call={call} />
    </TranscriptErrorBoundary>
  );
}

function ToolBodyContent({
  view,
  call,
}: {
  view: ToolView;
  call: ToolCall;
}): ReactNode {
  const { pick } = useI18n();
  const builtin = view.builtin;
  if (builtin?.output) {
    switch (builtin.name) {
      case 'edit':
        return (
          <DiffView path={builtin.output.path} hunks={builtin.output.patch} />
        );
      case 'write':
        if (builtin.output.patch && !builtin.output.created) {
          return (
            <DiffView path={builtin.output.path} hunks={builtin.output.patch} />
          );
        }
        return (
          <NewFile
            content={builtin.input.content}
            total={builtin.output.num_lines}
          />
        );
      case 'read': {
        const endLine =
          builtin.output.start_line + Math.max(0, builtin.output.num_lines - 1);
        return (
          <ToolPanel>
            <div>{builtin.output.path}</div>
            <div className="text-muted-foreground">
              {builtin.output.media_type
                ? pick({
                    zh: `图片 · ${builtin.output.media_type}`,
                    en: `Image · ${builtin.output.media_type}`,
                  })
                : pick({
                    zh: `第 ${builtin.output.start_line}–${endLine} 行，共 ${builtin.output.total_lines} 行`,
                    en: `Lines ${builtin.output.start_line}–${endLine} of ${builtin.output.total_lines}`,
                  })}
            </div>
          </ToolPanel>
        );
      }
      case 'bash':
        return (
          <BashBody
            command={builtin.input.command}
            stdout={builtin.output.stdout}
            stderr={builtin.output.stderr}
            exitCode={builtin.output.exit_code}
          />
        );
      case 'bash_output':
        return (
          <ToolPanel className="whitespace-pre">
            {builtin.output.output ||
              pick({ zh: '（没有新输出）', en: '(No new output)' })}
          </ToolPanel>
        );
      case 'glob':
        return (
          <ToolPanel>
            {builtin.output.paths.slice(0, OUTPUT_LINES).map((path) => (
              <div key={path}>{path}</div>
            ))}
            {builtin.output.total > OUTPUT_LINES && (
              <div className="text-muted-foreground">
                {pick({
                  zh: `共 ${builtin.output.total} 个`,
                  en: `${builtin.output.total} items total`,
                })}
              </div>
            )}
          </ToolPanel>
        );
      case 'grep':
        return <GrepBody output={builtin.output} />;
      case 'skill': {
        const levelLabel =
          builtin.output.level === 'project'
            ? pick({ zh: '项目级', en: 'Project' })
            : pick({ zh: '用户级', en: 'User' });
        return (
          <ToolPanel>{`${builtin.input.skill} · ${levelLabel}`}</ToolPanel>
        );
      }
      case 'task_status':
      case 'task_cancel':
        return (
          <ToolPanel>{`${builtin.output.task_id} · ${builtin.output.status}`}</ToolPanel>
        );
      case 'task_wait':
        return (
          <ToolPanel className="whitespace-pre-wrap">
            {`${builtin.output.task_id} · ${builtin.output.status}`}
            {builtin.output.content ? `\n\n${builtin.output.content}` : ''}
          </ToolPanel>
        );
      default:
        break;
    }
  }
  return <GenericBody view={view} call={call} />;
}

function NewFile({ content, total }: { content: string; total: number }) {
  const { locale, pick } = useI18n();
  const safeContent =
    typeof content === 'string' ? content : outputText(content, locale);
  const lines = safeContent.split('\n');
  return (
    <ToolPanel className="whitespace-pre">
      {lines.slice(0, OUTPUT_LINES).join('\n')}
      {total > OUTPUT_LINES && (
        <div className="mt-1 text-muted-foreground">
          {pick({
            zh: `共 ${total} 行`,
            en: `${total} lines total`,
          })}
        </div>
      )}
    </ToolPanel>
  );
}

function Clipped({
  text,
  label,
  tone,
}: {
  text: string;
  label?: string;
  tone?: 'error';
}) {
  const { locale, pick } = useI18n();
  const [all, setAll] = useState(false);
  const safeText = typeof text === 'string' ? text : outputText(text, locale);
  const lines = safeText.replace(/\n$/, '').split('\n');
  const shown = all ? lines : lines.slice(0, OUTPUT_LINES);
  return (
    <div>
      {label && (
        <div
          className={cn(
            'mb-0.5 font-sans text-2xs font-medium',
            tone === 'error' ? 'text-destructive' : 'text-muted-foreground',
          )}
        >
          {label}
        </div>
      )}
      <div className="overflow-x-auto whitespace-pre">{shown.join('\n')}</div>
      {lines.length > OUTPUT_LINES && (
        <button
          type="button"
          onClick={() => {
            setAll(!all);
          }}
          className="mt-1 font-sans text-2xs whitespace-nowrap text-link underline underline-offset-2"
        >
          {all
            ? pick({ zh: '收起', en: 'Collapse' })
            : pick({
                zh: `显示全部（${lines.length} 行）`,
                en: `Show all (${lines.length} lines)`,
              })}
        </button>
      )}
    </div>
  );
}

function BashBody({
  command,
  stdout,
  stderr,
  exitCode,
}: {
  command: string;
  stdout: string;
  stderr: string;
  exitCode: number;
}) {
  const { pick } = useI18n();
  return (
    <ToolPanel className="flex flex-col gap-2">
      <div className="overflow-x-auto whitespace-pre">
        <span className="text-muted-foreground select-none">$ </span>
        {command}
      </div>
      {stdout && <Clipped text={stdout} />}
      {stderr && <Clipped text={stderr} label="stderr" tone="error" />}
      {exitCode !== 0 && (
        <div className="font-sans text-2xs text-destructive">
          {pick({
            zh: `退出码 ${exitCode}`,
            en: `Exit code ${exitCode}`,
          })}
        </div>
      )}
    </ToolPanel>
  );
}

function GrepBody({
  output,
}: {
  output: NonNullable<Extract<BuiltinView, { name: 'grep' }>['output']>;
}) {
  const { pick } = useI18n();
  if ('lines' in output) {
    return (
      <ToolPanel>
        {output.lines.slice(0, OUTPUT_LINES).map((line, index) => (
          <div key={index} className="whitespace-pre">
            <span className="text-muted-foreground">
              {line.path}:{line.line}
              {line.is_match ? ':' : '-'}
            </span>{' '}
            <span className={cn(line.is_match && 'font-semibold')}>
              {line.text}
            </span>
          </div>
        ))}
      </ToolPanel>
    );
  }
  if ('counts' in output) {
    return (
      <ToolPanel>
        {output.counts.slice(0, OUTPUT_LINES).map((count) => (
          <div key={count.path}>
            {count.path}{' '}
            <span className="text-muted-foreground">×{count.count}</span>
          </div>
        ))}
      </ToolPanel>
    );
  }
  return (
    <ToolPanel>
      {output.paths.slice(0, OUTPUT_LINES).map((path) => (
        <div key={path}>{path}</div>
      ))}
      {output.total > OUTPUT_LINES && (
        <div className="text-muted-foreground">
          {pick({
            zh: `共 ${output.total} 个文件`,
            en: `${output.total} files total`,
          })}
        </div>
      )}
    </ToolPanel>
  );
}

function GenericBody({ view, call }: { view: ToolView; call: ToolCall }) {
  const { locale, pick } = useI18n();
  const pretty = formatToolArguments(call.arguments);
  const clip = (text: unknown) => {
    const safe = typeof text === 'string' ? text : outputText(text, locale);
    return safe.split('\n').slice(0, GENERIC_LINES).join('\n');
  };
  return (
    <ToolPanel className="flex flex-col gap-2">
      <div>
        <div className="mb-0.5 font-sans text-2xs font-medium text-muted-foreground">
          {pick({ zh: '参数', en: 'Arguments' })}
        </div>
        <div className="overflow-x-auto whitespace-pre">{clip(pretty)}</div>
      </div>
      <div>
        <div
          className={cn(
            'mb-0.5 font-sans text-2xs font-medium',
            view.error ? 'text-destructive' : 'text-muted-foreground',
          )}
        >
          {pick({ zh: '结果', en: 'Result' })}
        </div>
        <div className="overflow-x-auto whitespace-pre">
          {view.error
            ? `${view.error.message}${
                view.error.code
                  ? pick({
                      zh: `（${view.error.code}）`,
                      en: ` (${view.error.code})`,
                    })
                  : ''
              }`
            : clip(outputText(call.output, locale))}
        </div>
      </div>
    </ToolPanel>
  );
}
