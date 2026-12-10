import { GroupComposer } from './GroupComposer';
import { SessionComposer, type SessionComposerProps } from './SessionComposer';

import type { ComposerGroupRepliesConfig } from '@/lib/composer';

export {
  GroupComposer,
  type GroupComposerProps,
  type GroupComposerSubmitMeta,
} from './GroupComposer';
export { SessionComposer, type SessionComposerProps } from './SessionComposer';

export interface ComposerProps extends SessionComposerProps {
  /**
   * 兼容字段：若调用方仍经 `<Composer groupReplies={...} />` 渲染群聊输入器，
   * 自动转发至显式变体 `<GroupComposer />`。新代码请直接消费 `<GroupComposer />` 或 `<SessionComposer />`。
   */
  groupReplies?: ComposerGroupRepliesConfig;
}

/**
 * 单聊默认输入器导出（向后兼容别名）：
 * - 单聊直接装配 `<SessionComposer />`；
 * - 群聊显式走 `<GroupComposer />`，彻底隔离附件/单聊命令/模型/权限/工作目录等无效控件。
 */
export function Composer({ groupReplies, ...props }: ComposerProps) {
  if (groupReplies) {
    const groupId = props.draftKeyOverride?.replace(/^group:/, '') ?? 'group';
    return (
      <GroupComposer
        groupId={groupId}
        draftKeyOverride={props.draftKeyOverride}
        members={props.mentionBots ?? groupReplies.members}
        groupReplies={groupReplies}
        history={props.history}
        disabled={props.disabled}
        flush={props.flush}
        placeholder={props.placeholder}
        busy={props.busy}
        onSubmit={(text, meta) => {
          props.onSubmit(text, [], {
            segments: meta?.segments ?? [],
            apiSegments: [],
            mentionedBotIds: meta?.mentionedBotIds ?? [],
            permissionMode: 'ask',
          });
        }}
      />
    );
  }
  return <SessionComposer {...props} />;
}
