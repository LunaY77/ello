import { Users } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { toast } from 'sonner';

import {
  resolveEffectiveGroupReplyPolicy,
  useBotGroupsStore,
} from '../model/bot-groups';
import { botDisplayName } from '../model/workbench-sessions';

import { BotGroupFaces } from './BotGroupFaces';
import {
  BotGroupMembersDialog,
  DeleteGroupDialog,
} from './BotGroupMembersDialog';

import { BotAvatar } from '@/components/bot-avatar';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { useBots } from '@/features/connection';
import { Composer } from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import { navigate } from '@/lib/navigation';
import { usePrefsStore } from '@/store/prefs';

export interface BotGroupRoomViewProps {
  groupId: string;
  /** 仅用于 Storybook/测试默认展开群聊 Replies 选单。 */
  defaultRepliesOpen?: boolean;
}

/**
 * 本地 Mock 群聊房间视图（为后续 BE-Wave 3 真实 `/v1/bot-groups` 预留清晰交互壳层）。
 * - 展示群头叠放头像、成员列表与 Manage members 快捷入口；
 * - 彻底复用核心对话 `Composer`（含 `@` 提及、`/` 指令与 Skills、图片粘贴、模型选择器、发送键偏好）+ 群聊专属 `Replies` 回复路由选择器；
 * - 发送消息按 `replyPolicy` 及 `@` 提及诚实路由响应方并实时同步左侧栏摘要。
 */
export function BotGroupRoomView({
  groupId,
  defaultRepliesOpen = false,
}: BotGroupRoomViewProps) {
  const { t } = useI18n();
  const teamFolders = usePrefsStore((s) => s.teamFolders);
  const setTeamFolders = usePrefsStore((s) => s.setTeamFolders);
  const mutedFolderIds = usePrefsStore((s) => s.notifications.mutedFolderIds);
  const setMutedFolderIds = usePrefsStore((s) => s.setMutedFolderIds);

  const { bots } = useBots({ include_paused: true });
  const messages = useBotGroupsStore((s) => s.messagesByGroupId[groupId]);
  const storedReplyPolicy = useBotGroupsStore(
    (s) => s.replyPolicyByGroupId[groupId],
  );
  const setReplyPolicy = useBotGroupsStore((s) => s.setReplyPolicy);
  const sendMessage = useBotGroupsStore((s) => s.sendMessage);
  const markGroupRead = useBotGroupsStore((s) => s.markGroupRead);
  const clearGroup = useBotGroupsStore((s) => s.clearGroup);

  const [manageOpen, setManageOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);

  const group = useMemo(
    () => teamFolders.find((f) => f.id === groupId) ?? null,
    [groupId, teamFolders],
  );

  const visibleBots = useMemo(() => bots.filter((b) => !b.archived_at), [bots]);

  const botsById = useMemo(
    () => new Map(visibleBots.map((b) => [b.id, b])),
    [visibleBots],
  );

  const members = useMemo(() => {
    if (!group) return [];
    return group.botIds
      .map((id) => botsById.get(id))
      .filter((b): b is Bot => b !== undefined);
  }, [botsById, group]);

  const effectiveReplyPolicy = useMemo(
    () => resolveEffectiveGroupReplyPolicy(storedReplyPolicy, members),
    [members, storedReplyPolicy],
  );

  const userHistory = useMemo(
    () =>
      (messages ?? [])
        .filter((msg) => msg.senderKind === 'user')
        .map((msg) => msg.content),
    [messages],
  );

  useEffect(() => {
    markGroupRead(groupId);
  }, [groupId, markGroupRead]);

  if (!group) {
    return (
      <div
        data-slot="bot-group-room"
        className="flex h-full items-center justify-center bg-background p-6 text-sm text-muted-foreground"
      >
        {t('group.roomNotFound')}
      </div>
    );
  }

  return (
    <div
      data-slot="bot-group-room"
      data-group-id={group.id}
      className="flex h-full min-h-0 flex-col bg-background text-foreground"
    >
      {/* 群聊房间顶栏 */}
      <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-border px-4">
        <div className="flex min-w-0 items-center gap-2.5">
          <BotGroupFaces members={members} size={32} ringBg="background" />
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h1 className="truncate text-[13.5px] font-semibold text-foreground">
                {group.name}
              </h1>
              <span className="inline-flex h-[18px] shrink-0 items-center rounded-[4px] bg-secondary px-1.5 text-[10.5px] font-medium text-muted-foreground">
                {t('group.roomLocalBadge')}
              </span>
            </div>
            <p className="truncate text-[11.5px] text-muted-foreground">
              {t('group.memberCount', { count: String(members.length) })}
              {members.length > 0
                ? ` · ${members.map((b) => botDisplayName(b)).join(', ')}`
                : ''}
            </p>
          </div>
        </div>

        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => {
            setManageOpen(true);
          }}
          className="h-7 shrink-0 gap-1.5 px-2.5 text-xs"
        >
          <Users aria-hidden="true" className="size-3.5" />
          {t('group.manageMembersTitle')}
        </Button>
      </header>

      {/* 群消息流 */}
      <div
        role="log"
        aria-label={group.name}
        className="min-h-0 flex-1 overflow-y-auto px-6 py-5"
      >
        <div className="mx-auto flex max-w-[680px] flex-col gap-4">
          {!messages || messages.length === 0 ? (
            <div className="rounded-[10px] border border-border bg-card px-4 py-4">
              <p className="text-[12.5px] leading-relaxed text-muted-foreground">
                {t('group.roomEmptyHint')}
              </p>
              {members.length > 0 ? (
                <div className="mt-3 flex flex-wrap gap-2">
                  {members.map((member) => {
                    const displayName = botDisplayName(member);
                    return (
                      <span
                        key={member.id}
                        className="inline-flex items-center gap-1.5 rounded-full border border-border bg-background py-0.5 pr-2.5 pl-1 text-xs text-foreground"
                      >
                        <BotAvatar
                          icon={member.icon}
                          color={member.color}
                          avatar={member.avatar_ref}
                          name={displayName}
                          size="xs"
                          className="rounded-full"
                        />
                        <span>{displayName}</span>
                      </span>
                    );
                  })}
                </div>
              ) : null}
            </div>
          ) : (
            messages.map((msg) => {
              const senderBot = msg.senderBotId
                ? botsById.get(msg.senderBotId)
                : undefined;
              return (
                <div key={msg.id} className="flex items-start gap-2.5">
                  {msg.senderKind === 'bot' ? (
                    <BotAvatar
                      icon={senderBot?.icon}
                      color={senderBot?.color}
                      avatar={senderBot?.avatar_ref}
                      name={msg.senderName}
                      size="sm"
                      className="mt-0.5 size-[26px] rounded-[7px]"
                    />
                  ) : (
                    <span
                      aria-hidden="true"
                      className="mt-0.5 inline-grid size-[26px] shrink-0 place-items-center rounded-[7px] bg-secondary text-[11px] font-semibold text-foreground"
                    >
                      {Array.from(msg.senderName)[0]?.toUpperCase() ?? 'Y'}
                    </span>
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="mb-0.5 flex items-baseline gap-2">
                      <span className="text-[12.5px] font-semibold text-foreground">
                        {msg.senderName}
                      </span>
                      <RelativeTime
                        value={msg.createdAt}
                        className="text-[11px] text-muted-foreground tabular-nums"
                      />
                    </div>
                    <p className="text-[13px] leading-[1.55] break-words text-foreground">
                      {msg.content}
                    </p>
                  </div>
                </div>
              );
            })
          )}
        </div>
      </div>

      {/* 群聊输入区：彻底复用核心 Composer + Replies 路由选择器 */}
      <div className="shrink-0 pt-2">
        <Composer
          sessionId={null}
          draftKeyOverride={`group:${group.id}`}
          history={userHistory}
          mentionBots={members}
          placeholder={t('group.roomComposerPlaceholder')}
          groupReplies={{
            members,
            value: effectiveReplyPolicy,
            onChange: (next) => {
              setReplyPolicy(group.id, next);
            },
            defaultOpen: defaultRepliesOpen,
          }}
          onSubmit={(text, _attachments, meta) => {
            sendMessage(group.id, text, members, t('group.you'), {
              replyPolicy: effectiveReplyPolicy,
              mentionedBotIds: meta?.mentionedBotIds,
            });
          }}
        />
      </div>

      <BotGroupMembersDialog
        open={manageOpen}
        mode="edit"
        initialName={group.name}
        initialMemberIds={group.botIds}
        allBots={visibleBots}
        onOpenChange={setManageOpen}
        onSave={({ name, botIds }) => {
          setTeamFolders(
            teamFolders.map((f) =>
              f.id === group.id ? { ...f, name, botIds } : f,
            ),
          );
          setManageOpen(false);
        }}
        onRequestDelete={() => {
          setManageOpen(false);
          setDeleteOpen(true);
        }}
      />

      <DeleteGroupDialog
        open={deleteOpen}
        groupName={group.name}
        onCancel={() => {
          setDeleteOpen(false);
        }}
        onConfirm={() => {
          setTeamFolders(teamFolders.filter((f) => f.id !== group.id));
          setMutedFolderIds(mutedFolderIds.filter((id) => id !== group.id));
          clearGroup(group.id);
          setDeleteOpen(false);
          toast(t('group.deletedToast'));
          navigate(null);
        }}
      />
    </div>
  );
}
