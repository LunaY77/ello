import { useQueryClient } from '@tanstack/react-query';
import { AlertCircle, Users } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  fromApiReplyPolicy,
  patchBotGroupAfterSend,
  PENDING_GROUP_REPLY_TIMEOUT_MS,
  removeBotGroupFromCache,
  resolveWaitingBotIds,
  toApiReplyPolicy,
  upsertBotGroupInCache,
  upsertBotGroupMessageInCache,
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
import { Skeleton } from '@/components/ui/skeleton';
import {
  queryKeys,
  useBotGroup,
  useBotGroupMessages,
  useBotGroups,
  useBots,
  useShell,
} from '@/features/connection';
import { GroupComposer } from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import { ApiError, type Bot, type BotGroupView } from '@/lib/api';
import type { GroupReplyPolicy } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { usePrefsActions } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';

export interface BotGroupRoomViewProps {
  groupId: string;
  /** 仅用于 Storybook/测试默认展开群聊 Replies 选单。 */
  defaultRepliesOpen?: boolean;
}

/**
 * 真实多 Bot 群聊房间视图（接入 `/v1/bot-groups` REST API 与 Global Delta SSE 实时推送）：
 * - 展示群头叠放头像、成员列表与 Manage members 快捷入口；
 * - 彻底复用核心对话 `Composer`（`<Composer key={group.id}>` 切群自动重置补全状态）+ 群聊专属 `Replies` 回复路由选择器；
 * - 发送消息走 `POST /v1/bot-groups/{group_id}/messages`，清晰展示单色克制的等待回复活态指示与单条 `status === 'failed'` 失败态。
 */
export function BotGroupRoomView({
  groupId,
  defaultRepliesOpen = false,
}: BotGroupRoomViewProps) {
  const { t, locale } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const setGroupCollapsed = usePrefsActions().setGroupCollapsed;

  const { bots } = useBots({ include_paused: true });
  const groupsQuery = useBotGroups();
  const groupQuery = useBotGroup(groupId);
  const messagesQuery = useBotGroupMessages(groupId);

  const pendingBatch = useBotGroupsStore((s) => s.pendingByGroupId[groupId]);
  const setPendingBatch = useBotGroupsStore((s) => s.setPendingBatch);
  const setManuallyUnread = useBotGroupsStore((s) => s.setManuallyUnread);
  const clearPending = useBotGroupsStore((s) => s.clearPending);
  const clearGroup = useBotGroupsStore((s) => s.clearGroup);

  const [manageOpen, setManageOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [sending, setSending] = useState(false);

  const group: BotGroupView | null = useMemo(() => {
    if (groupQuery.data) return groupQuery.data;
    return groupsQuery.groups.find((g) => g.id === groupId) ?? null;
  }, [groupId, groupQuery.data, groupsQuery.groups]);

  const messages = messagesQuery.messages;

  const visibleBots = useMemo(() => bots.filter((b) => !b.archived_at), [bots]);

  const botsById = useMemo(
    () => new Map(visibleBots.map((b) => [b.id, b])),
    [visibleBots],
  );

  const members = useMemo(() => {
    if (!group) return [];
    return group.member_bot_ids
      .map((id) => botsById.get(id))
      .filter((b): b is Bot => b !== undefined);
  }, [botsById, group]);

  const effectiveReplyPolicy = useMemo(
    () => fromApiReplyPolicy(group?.reply_policy, members),
    [group?.reply_policy, members],
  );

  const userHistory = useMemo(
    () =>
      messages
        .filter((msg) => msg.sender_kind === 'user')
        .map((msg) => msg.content),
    [messages],
  );

  const waitingBotIds = useMemo(
    () => resolveWaitingBotIds(pendingBatch, messages),
    [messages, pendingBatch],
  );

  const waitingNames = useMemo(() => {
    return waitingBotIds
      .map((id) => {
        const bot = botsById.get(id);
        return bot ? botDisplayName(bot) : null;
      })
      .filter((name): name is string => name !== null);
  }, [botsById, waitingBotIds]);

  // 收到 404 RESOURCE_NOT_FOUND 时自动关闭失效群聊 Tab 并回退首页，杜绝删群后持续刷 404
  const handledMissingGroupRef = useRef<string | null>(null);
  useEffect(() => {
    const err = groupQuery.error ?? messagesQuery.error;
    const isNotFound =
      err instanceof ApiError &&
      (err.status === 404 || err.code === 'RESOURCE_NOT_FOUND');
    if (!isNotFound || handledMissingGroupRef.current === groupId) return;
    handledMissingGroupRef.current = groupId;
    removeBotGroupFromCache(queryClient, groupId);
    setGroupCollapsed(groupId, false);
    clearGroup(groupId);
    getWorkbenchActions().closeMainTab(`group:${groupId}`);
    navigate(null, true);
  }, [
    clearGroup,
    groupId,
    groupQuery.error,
    messagesQuery.error,
    queryClient,
    setGroupCollapsed,
  ]);

  // 切群或卸载时清理等待态，避免残留旧批次指示
  useEffect(() => {
    return () => {
      clearPending(groupId);
    };
  }, [clearPending, groupId]);

  // 全部目标 Bot 回复落盘后主动清理等待态；未落盘时在 90s 超时后自动兜底清理
  useEffect(() => {
    if (!pendingBatch) return;
    if (waitingBotIds.length === 0) {
      clearPending(groupId);
      return;
    }
    const elapsed = Date.now() - pendingBatch.startedAt;
    const remainingMs = Math.max(0, PENDING_GROUP_REPLY_TIMEOUT_MS - elapsed);
    const timer = window.setTimeout(() => {
      clearPending(groupId);
    }, remainingMs);
    return () => {
      window.clearTimeout(timer);
    };
  }, [clearPending, groupId, pendingBatch, waitingBotIds.length]);

  // 仅在进入群聊或当前群收到新消息时自动标已读，避免覆盖用户在当前群主动右键点的「标为未读」
  const enteredGroupIdRef = useRef<string | null>(null);
  const lastSeenMessageIdRef = useRef<string | null>(null);
  useEffect(() => {
    if (!shell || !group) return;
    const latestMessageId = group.last_message?.id ?? null;
    const justEntered = enteredGroupIdRef.current !== group.id;
    const hasNewMessage =
      !justEntered &&
      latestMessageId !== null &&
      latestMessageId !== lastSeenMessageIdRef.current;

    if (justEntered) {
      enteredGroupIdRef.current = group.id;
      lastSeenMessageIdRef.current = latestMessageId;
    } else if (hasNewMessage) {
      lastSeenMessageIdRef.current = latestMessageId;
    }

    if ((!justEntered && !hasNewMessage) || !group.unread) return;

    setManuallyUnread(group.id, false);
    const previous = group;
    upsertBotGroupInCache(queryClient, { ...group, unread: false });
    void shell.api
      .markBotGroupRead(group.id, { unread: false })
      .then((updated) => {
        upsertBotGroupInCache(queryClient, updated);
      })
      .catch(() => {
        // 静默回滚，不打断浏览
        upsertBotGroupInCache(queryClient, previous);
      });
  }, [group, queryClient, setManuallyUnread, shell]);

  const handleChangeReplyPolicy = useCallback(
    async (next: GroupReplyPolicy) => {
      if (!shell || !group) return;
      const previous = group;
      const apiPolicy = toApiReplyPolicy(next);
      upsertBotGroupInCache(queryClient, {
        ...group,
        reply_policy: apiPolicy,
      });
      try {
        const updated = await shell.api.updateBotGroup(group.id, {
          reply_policy: apiPolicy,
        });
        upsertBotGroupInCache(queryClient, updated);
      } catch (error: unknown) {
        upsertBotGroupInCache(queryClient, previous);
        toast.error(describeError(error).text);
      }
    },
    [group, queryClient, shell],
  );

  const handleSubmitMessage = useCallback(
    async (text: string, mentionedBotIds?: readonly string[]) => {
      const trimmed = text.trim();
      if (!shell || !group || !trimmed || sending) return;
      setSending(true);
      try {
        const res = await shell.api.sendBotGroupMessage(group.id, {
          content: trimmed,
          reply_policy: toApiReplyPolicy(effectiveReplyPolicy),
          mentioned_bot_ids: mentionedBotIds ? [...mentionedBotIds] : [],
          sender_name: t('group.you'),
        });
        upsertBotGroupMessageInCache(queryClient, group.id, res.message);
        patchBotGroupAfterSend(queryClient, group.id, res);
        setManuallyUnread(group.id, false);
        setPendingBatch(group.id, res.message.id, res.dispatched_bot_ids);
      } catch (error: unknown) {
        toast.error(describeError(error).text);
      } finally {
        setSending(false);
      }
    },
    [
      effectiveReplyPolicy,
      group,
      queryClient,
      sending,
      setManuallyUnread,
      setPendingBatch,
      shell,
      t,
    ],
  );

  const handleSaveMembers = useCallback(
    async ({ name, botIds }: { name: string; botIds: string[] }) => {
      if (!shell || !group) return;
      const previous = group;
      upsertBotGroupInCache(queryClient, {
        ...group,
        name,
        member_bot_ids: botIds,
      });
      setManageOpen(false);
      try {
        const updated = await shell.api.updateBotGroup(group.id, {
          name,
          member_bot_ids: botIds,
        });
        upsertBotGroupInCache(queryClient, updated);
      } catch (error: unknown) {
        upsertBotGroupInCache(queryClient, previous);
        toast.error(describeError(error).text);
      }
    },
    [group, queryClient, shell],
  );

  const handleConfirmDelete = useCallback(async () => {
    if (!shell || !group) return;
    const previous = group;
    setDeleteOpen(false);
    removeBotGroupFromCache(queryClient, group.id);
    setGroupCollapsed(group.id, false);
    clearGroup(group.id);
    try {
      await shell.api.deleteBotGroup(group.id);
      getWorkbenchActions().closeMainTab(`group:${group.id}`);
      toast(t('group.deletedToast'));
      navigate(null);
    } catch (error: unknown) {
      upsertBotGroupInCache(queryClient, previous);
      void queryClient.invalidateQueries({ queryKey: queryKeys.botGroups() });
      toast.error(describeError(error).text);
    }
  }, [clearGroup, group, queryClient, setGroupCollapsed, shell, t]);

  const isInitialLoading =
    !group && (shell === null || groupQuery.isLoading || groupsQuery.isLoading);

  if (isInitialLoading) {
    return (
      <div
        data-slot="bot-group-room"
        className="flex h-full min-h-0 flex-col bg-background p-6"
      >
        <div className="mx-auto flex w-full max-w-[680px] flex-col gap-3">
          <Skeleton className="h-8 w-48 rounded-[6px]" />
          <Skeleton className="h-20 w-full rounded-[8px]" />
        </div>
      </div>
    );
  }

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
          {messages.length === 0 ? (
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
              const senderBot = msg.sender_bot_id
                ? botsById.get(msg.sender_bot_id)
                : undefined;
              const isFailed = msg.status === 'failed';
              return (
                <div
                  key={msg.id}
                  data-slot="bot-group-message"
                  data-message-id={msg.id}
                  data-status={msg.status}
                  className="flex items-start gap-2.5"
                >
                  {msg.sender_kind === 'bot' ? (
                    <BotAvatar
                      icon={senderBot?.icon}
                      color={senderBot?.color}
                      avatar={senderBot?.avatar_ref}
                      name={msg.sender_name}
                      size="sm"
                      className="mt-0.5 size-[26px] rounded-[7px]"
                    />
                  ) : (
                    <span
                      aria-hidden="true"
                      className="mt-0.5 inline-grid size-[26px] shrink-0 place-items-center rounded-[7px] bg-secondary text-[11px] font-semibold text-foreground"
                    >
                      {Array.from(msg.sender_name)[0]?.toUpperCase() ?? 'Y'}
                    </span>
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="mb-0.5 flex items-baseline gap-2">
                      <span className="text-[12.5px] font-semibold text-foreground">
                        {msg.sender_name}
                      </span>
                      <RelativeTime
                        value={msg.created_at}
                        className="text-[11px] text-muted-foreground tabular-nums"
                      />
                    </div>
                    {isFailed ? (
                      <div
                        role="status"
                        data-slot="bot-group-message-failed"
                        className="mt-1 inline-flex max-w-full items-start gap-2 rounded-[8px] border border-border bg-card px-3 py-2 text-[12.5px] leading-snug text-muted-foreground"
                      >
                        <AlertCircle
                          aria-hidden="true"
                          className="mt-0.5 size-3.5 shrink-0 text-destructive"
                        />
                        <span className="min-w-0 break-words">
                          {msg.error_message?.trim() ||
                            msg.content.trim() ||
                            t('group.replyFailed')}
                        </span>
                      </div>
                    ) : (
                      <p className="text-[13px] leading-[1.55] break-words text-foreground">
                        {msg.content}
                      </p>
                    )}
                  </div>
                </div>
              );
            })
          )}

          {waitingNames.length > 0 ? (
            <div
              role="status"
              aria-live="polite"
              data-slot="bot-group-waiting"
              className="flex items-center gap-2 pl-[36px] text-[12px] text-muted-foreground"
            >
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 animate-pulse rounded-full bg-foreground/45 motion-reduce:animate-none"
              />
              <span className="min-w-0 truncate">
                {t('group.waitingReplies', {
                  names: waitingNames.join(
                    locale.startsWith('zh') ? '、' : ', ',
                  ),
                })}
              </span>
            </div>
          ) : null}
        </div>
      </div>

      {/* 群聊输入区：显式装配 GroupComposer（仅编辑器 + @成员补全 + Replies 路由 + 发送） */}
      <div className="shrink-0 pt-2">
        <GroupComposer
          key={group.id}
          groupId={group.id}
          members={members}
          history={userHistory}
          placeholder={t('group.roomComposerPlaceholder')}
          groupReplies={{
            members,
            value: effectiveReplyPolicy,
            onChange: (next) => {
              void handleChangeReplyPolicy(next);
            },
            defaultOpen: defaultRepliesOpen,
          }}
          onSubmit={(text, meta) => {
            void handleSubmitMessage(text, meta?.mentionedBotIds);
          }}
        />
      </div>

      <BotGroupMembersDialog
        open={manageOpen}
        mode="edit"
        initialName={group.name}
        initialMemberIds={group.member_bot_ids}
        allBots={visibleBots}
        onOpenChange={setManageOpen}
        onSave={(payload) => {
          void handleSaveMembers(payload);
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
          void handleConfirmDelete();
        }}
      />
    </div>
  );
}
