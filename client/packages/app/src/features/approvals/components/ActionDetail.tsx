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
  switch (view.kind) {
    case 'bash': {
      const showMeta =
        view.background !== null || view.timeoutListed || !hideBashTimeout;
      return (
        <div className="flex flex-col gap-1.5">
          {showMeta && (
            <div className="flex flex-wrap items-center gap-2 text-2xs text-muted-foreground">
              {view.background === true && (
                <Tag>想放到后台执行，批准后会改为等它跑完</Tag>
              )}
              {view.background === false && <span>明确写了不放后台</span>}
              {view.timeoutListed ? (
                <span>超时的写法不标准，见下面“其他参数”</span>
              ) : !hideBashTimeout ? (
                <span>
                  {view.timeout !== null
                    ? `超时 ${view.timeout} 秒，超时会被结束`
                    : `超时 ${BASH_DEFAULT_TIMEOUT} 秒（默认），超时会被结束`}
                </span>
              ) : null}
            </div>
          )}
          {view.command !== null ? (
            <Folded text={view.command} label="命令" />
          ) : (
            <Missing view={view} arg="command" what="命令" />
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
            <Missing view={view} arg="file_path" what="文件路径" />
          )}
          {view.replaceAll === true && <Tag>替换文件里的每一处</Tag>}
          {view.replaceAll === false && (
            <span className="text-2xs text-muted-foreground">
              只替换一处，改动前的文字不唯一会失败
            </span>
          )}
          {view.before !== null ? (
            <Side label="改动前" text={view.before} sign="-" />
          ) : (
            <Missing view={view} arg="old_string" what="改动前的文字" />
          )}
          {view.after !== null ? (
            <Side label="改动后" text={view.after} sign="+" />
          ) : (
            <Missing view={view} arg="new_string" what="改动后的文字" />
          )}
          <p className="text-2xs text-muted-foreground">
            执行时如果文件在这之后又变了，会失败而不是覆盖。
          </p>
        </div>
      );
    case 'write':
      return (
        <div className="flex flex-col gap-1.5">
          {view.path !== null ? (
            <Path path={view.path} />
          ) : (
            <Missing view={view} arg="file_path" what="文件路径" />
          )}
          {view.content !== null ? (
            <Folded text={view.content} label="文件内容" />
          ) : (
            <Missing view={view} arg="content" what="文件内容" />
          )}
        </div>
      );
    case 'message':
      return view.text === null ? (
        <Missing view={view} arg="text" what="消息内容" />
      ) : (
        <p className="text-sm">
          <Val text={view.text} />
        </p>
      );
    case 'delegate':
      return (
        <dl className="flex flex-col gap-1">
          {view.action !== null && (
            <Field label="动作">
              {view.action === 'cancel' ? '取消任务' : '开始任务'}
            </Field>
          )}
          {view.agent !== null && (
            <Field label="分派给">
              <Val text={view.agent} />
            </Field>
          )}
          {view.cwd !== null && (
            <Field label="目录">
              <Val text={view.cwd} mono />
            </Field>
          )}
          {view.continueSession !== null && (
            <Field label="追加指令">
              <SessionLink id={view.continueSession} />
            </Field>
          )}
          {view.sessionId !== null && (
            <Field label="子会话">
              <SessionLink id={view.sessionId} />
            </Field>
          )}
          {view.task !== null && (
            <Field label="任务">
              <Val text={view.task} />
            </Field>
          )}
        </dl>
      );
    case 'timer':
      return (
        <dl className="flex flex-col gap-1">
          {view.action === null && (
            <Missing view={view} arg="action" what="动作" />
          )}
          {view.name !== null && (
            <Field label="名称">
              <Val text={view.name} />
            </Field>
          )}
          {view.at !== null && (
            <Field label="时间">
              <Val text={view.at} />
            </Field>
          )}
          {view.cron !== null && (
            <Field label="重复">
              <Val text={view.cron} mono />
            </Field>
          )}
          {view.timezone !== null && (
            <Field label="时区">
              <Val text={view.timezone} />
            </Field>
          )}
          {view.timerId !== null && (
            <Field label="定时器">#{view.timerId}</Field>
          )}
          {view.prompt !== null && (
            <Field label="内容">
              <Val text={view.prompt} />
            </Field>
          )}
        </dl>
      );
    case 'generic':
      return (
        <div className="flex flex-col gap-1">
          <Folded text={view.pretty} label={`${view.tool} 的参数`} />
          {view.inexact && (
            <span className="text-2xs text-warning">
              值里有超出安全整数的数，显示的数字可能不精确
            </span>
          )}
        </div>
      );
    case 'raw':
      return (
        <div className="flex flex-col gap-1">
          <span className="text-2xs text-muted-foreground">
            参数不是合法的 JSON，按原文显示
          </span>
          <Folded text={view.text} label="参数原文" />
        </div>
      );
  }
}
