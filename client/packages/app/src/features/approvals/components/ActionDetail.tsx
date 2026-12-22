import { BASH_DEFAULT_TIMEOUT, type ActionView } from '../model/action';

import {
  Extras,
  Field,
  Folded,
  Missing,
  Path,
  SessionLink,
  Side,
  Tag,
  Val,
} from './ActionPrimitives';

import { useI18n } from '@/hooks/use-i18n';

export { Folded };

/** 一条审批“要做的事”，按工具渲染：命令、改动前后、路径加内容、人话；未知的工具显示格式化的参数。 */
export function ActionDetail({
  view,
  hideBashTimeout = false,
}: {
  view: ActionView;
  hideBashTimeout?: boolean;
}) {
  const extra = 'extra' in view ? view.extra : [];
  return (
    <div className="flex flex-col gap-2">
      <Main view={view} hideBashTimeout={hideBashTimeout} />
      <Extras items={extra} />
    </div>
  );
}

function Main({
  view,
  hideBashTimeout,
}: {
  view: ActionView;
  hideBashTimeout: boolean;
}) {
  const { t, pick } = useI18n();

  switch (view.kind) {
    case 'bash': {
      const showMeta =
        view.background !== null || view.timeoutListed || !hideBashTimeout;
      return (
        <div className="flex flex-col gap-1.5">
          {showMeta && (
            <div className="flex flex-wrap items-center gap-2 text-2xs text-muted-foreground">
              {view.background === true && (
                <Tag>
                  {pick({
                    zh: '想放到后台执行，批准后会改为等它跑完',
                    en: 'Requested background run; after approval it will wait to finish',
                  })}
                </Tag>
              )}
              {view.background === false && (
                <span>
                  {pick({
                    zh: '明确写了不放后台',
                    en: 'Explicitly set to run in foreground',
                  })}
                </span>
              )}
              {view.timeoutListed ? (
                <span>
                  {pick({
                    zh: '超时的写法不标准，见下面“其他参数”',
                    en: 'Non-standard timeout format; see "Other arguments" below',
                  })}
                </span>
              ) : !hideBashTimeout ? (
                <span>
                  {view.timeout !== null
                    ? pick({
                        zh: `超时 ${view.timeout} 秒，超时会被结束`,
                        en: `Times out after ${view.timeout}s`,
                      })
                    : pick({
                        zh: `超时 ${BASH_DEFAULT_TIMEOUT} 秒（默认），超时会被结束`,
                        en: `Times out after ${BASH_DEFAULT_TIMEOUT}s (default)`,
                      })}
                </span>
              ) : null}
            </div>
          )}
          {view.command !== null ? (
            <Folded text={view.command} label={t('approval.toolBash')} />
          ) : (
            <Missing
              view={view}
              arg="command"
              what={pick({ zh: '命令', en: 'command' })}
            />
          )}
        </div>
      );
    }
    case 'edit':
      return (
        <div className="flex flex-col gap-2">
          {view.path !== null ? (
            <Path path={view.path} />
          ) : (
            <Missing
              view={view}
              arg="file_path"
              what={pick({ zh: '文件路径', en: 'file path' })}
            />
          )}
          {view.replaceAll === true && (
            <Tag>
              {pick({
                zh: '替换文件里的每一处',
                en: 'Replace all occurrences in file',
              })}
            </Tag>
          )}
          {view.replaceAll === false && (
            <span className="text-2xs text-muted-foreground">
              {pick({
                zh: '只替换一处，改动前的文字不唯一会失败',
                en: 'Replaces a single match; fails if the original text is not unique',
              })}
            </span>
          )}
          {view.before !== null ? (
            <Side
              label={pick({ zh: '改动前', en: 'Before' })}
              text={view.before}
              sign="-"
            />
          ) : (
            <Missing
              view={view}
              arg="old_string"
              what={pick({ zh: '改动前的文字', en: 'original text' })}
            />
          )}
          {view.after !== null ? (
            <Side
              label={pick({ zh: '改动后', en: 'After' })}
              text={view.after}
              sign="+"
            />
          ) : (
            <Missing
              view={view}
              arg="new_string"
              what={pick({ zh: '改动后的文字', en: 'replacement text' })}
            />
          )}
          <p className="text-2xs text-muted-foreground">
            {pick({
              zh: '执行时如果文件在这之后又变了，会失败而不是覆盖。',
              en: 'If the file changes before execution, this edit will fail instead of overwriting.',
            })}
          </p>
        </div>
      );
    case 'write':
      return (
        <div className="flex flex-col gap-1.5">
          {view.path !== null ? (
            <Path path={view.path} />
          ) : (
            <Missing
              view={view}
              arg="file_path"
              what={pick({ zh: '文件路径', en: 'file path' })}
            />
          )}
          {view.content !== null ? (
            <Folded
              text={view.content}
              label={pick({ zh: '文件内容', en: 'file content' })}
            />
          ) : (
            <Missing
              view={view}
              arg="content"
              what={pick({ zh: '文件内容', en: 'file content' })}
            />
          )}
        </div>
      );
    case 'message':
      return view.text === null ? (
        <Missing
          view={view}
          arg="text"
          what={pick({ zh: '消息内容', en: 'message text' })}
        />
      ) : (
        <p className="text-sm">
          <Val text={view.text} />
        </p>
      );
    case 'delegate':
      return (
        <dl className="flex flex-col gap-1">
          {view.action !== null && (
            <Field label={pick({ zh: '动作', en: 'Action' })}>
              {view.action === 'cancel'
                ? pick({ zh: '取消任务', en: 'Cancel task' })
                : pick({ zh: '开始任务', en: 'Start task' })}
            </Field>
          )}
          {view.agent !== null && (
            <Field label={pick({ zh: '分派给', en: 'Delegate to' })}>
              <Val text={view.agent} />
            </Field>
          )}
          {view.cwd !== null && (
            <Field label={pick({ zh: '目录', en: 'Directory' })}>
              <Val text={view.cwd} mono />
            </Field>
          )}
          {view.continueSession !== null && (
            <Field label={pick({ zh: '追加指令', en: 'Follow-up' })}>
              <SessionLink id={view.continueSession} />
            </Field>
          )}
          {view.sessionId !== null && (
            <Field label={pick({ zh: '子会话', en: 'Sub-session' })}>
              <SessionLink id={view.sessionId} />
            </Field>
          )}
          {view.task !== null && (
            <Field label={pick({ zh: '任务', en: 'Task' })}>
              <Val text={view.task} />
            </Field>
          )}
        </dl>
      );
    case 'timer':
      return (
        <dl className="flex flex-col gap-1">
          {view.action === null && (
            <Missing
              view={view}
              arg="action"
              what={pick({ zh: '动作', en: 'action' })}
            />
          )}
          {view.name !== null && (
            <Field label={pick({ zh: '名称', en: 'Name' })}>
              <Val text={view.name} />
            </Field>
          )}
          {view.at !== null && (
            <Field label={pick({ zh: '时间', en: 'Time' })}>
              <Val text={view.at} />
            </Field>
          )}
          {view.cron !== null && (
            <Field label={pick({ zh: '重复', en: 'Repeat' })}>
              <Val text={view.cron} mono />
            </Field>
          )}
          {view.timezone !== null && (
            <Field label={pick({ zh: '时区', en: 'Timezone' })}>
              <Val text={view.timezone} />
            </Field>
          )}
          {view.timerId !== null && (
            <Field label={t('approval.toolTimer')}>#{view.timerId}</Field>
          )}
          {view.prompt !== null && (
            <Field label={pick({ zh: '内容', en: 'Prompt' })}>
              <Val text={view.prompt} />
            </Field>
          )}
        </dl>
      );
    case 'generic':
      return (
        <div className="flex flex-col gap-1">
          <Folded
            text={view.pretty}
            label={pick({
              zh: `${view.tool} 的参数`,
              en: `${view.tool} arguments`,
            })}
          />
          {view.inexact && (
            <span className="text-2xs text-warning">
              {t('approval.inexactIntWarning')}
            </span>
          )}
        </div>
      );
    case 'raw':
      return (
        <div className="flex flex-col gap-1">
          <span className="text-2xs text-muted-foreground">
            {pick({
              zh: '参数不是合法的 JSON，按原文显示',
              en: 'Arguments are not valid JSON; showing raw text',
            })}
          </span>
          <Folded
            text={view.text}
            label={pick({ zh: '参数原文', en: 'raw arguments' })}
          />
        </div>
      );
  }
}
