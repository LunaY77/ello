import { useState } from 'react';
import { toast } from 'sonner';

import { Switch } from '@/components/ui/switch';
import { queryKeys, useSettings, useShell } from '@/features/connection';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type { AppSettingsPatch, SessionPermissionMode } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { usePrefsStore } from '@/store/prefs';
import { cn } from '@/utils/cn';

const PERM_OPTIONS: readonly {
  id: SessionPermissionMode;
  labelKey: MessageKey;
  descKey: MessageKey;
}[] = [
  {
    id: 'ask',
    labelKey: 'composer.permAskShort',
    descKey: 'composer.permAskDesc',
  },
  {
    id: 'accept_edits',
    labelKey: 'composer.permAcceptEditsShort',
    descKey: 'composer.permAcceptEditsDesc',
  },
  {
    id: 'smart_auto',
    labelKey: 'composer.permSmartAutoShort',
    descKey: 'composer.permSmartAutoDesc',
  },
  {
    id: 'full_access',
    labelKey: 'composer.permFullAccessShort',
    descKey: 'composer.permFullAccessDesc',
  },
];

/** 设置 · 通用：实时读写 `GET / PATCH /v1/settings`（带乐观锁 `expected_revision`）。 */
export function GeneralSection() {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: settings, refetch } = useSettings();
  const [saving, setSaving] = useState(false);

  const notificationsEnabled = usePrefsStore(
    (state) => state.notifications.enabled,
  );
  const setNotification = usePrefsStore((state) => state.setNotification);

  const defaultPerm: SessionPermissionMode =
    settings?.default_permission_mode ?? 'accept_edits';
  const stripCoauthors = settings?.strip_agent_coauthors ?? true;
  const continueAfterRestart =
    settings?.continue_threads_after_restart ?? false;
  const suppressFocused =
    settings?.suppress_notifications_while_focused ?? true;

  const activePerm =
    PERM_OPTIONS.find((item) => item.id === defaultPerm) ?? PERM_OPTIONS[1];

  const patchSettings = async (
    patch: Omit<AppSettingsPatch, 'expected_revision'>,
  ) => {
    if (!shell || saving) return;
    setSaving(true);
    try {
      const rev =
        settings?.revision ?? (await shell.api.getSettings()).revision;
      const updated = await shell.api.patchSettings({
        ...patch,
        expected_revision: rev,
      });
      shell.queryClient.setQueryData(queryKeys.settings(), updated);
      void shell.queryClient.invalidateQueries({
        queryKey: queryKeys.bootstrap(),
      });
    } catch (error) {
      if (isConflict(error)) {
        await refetch();
        toast.error(
          pick({
            zh: '全局设置已被其他端修改，已刷新最新值',
            en: 'Settings changed concurrently; refreshed latest values',
          }),
        );
      } else {
        toast.error(describeError(error).text);
      }
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="flex flex-col gap-5 text-sm">
      <h2 className="text-base font-medium text-foreground">
        {t('settings.general')}
      </h2>

      <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
        <div className="flex items-center justify-between gap-4 px-4 py-3">
          <div className="min-w-0">
            <div className="font-medium text-foreground">
              {t('settings.notifications')}
            </div>
            <div className="text-xs text-muted-foreground">
              {t('settings.notifHint')}
            </div>
          </div>
          <Switch
            checked={notificationsEnabled}
            aria-label={t('settings.notifications')}
            onCheckedChange={(checked) => {
              setNotification('enabled', checked);
            }}
          />
        </div>

        <div className="flex items-center justify-between gap-4 px-4 py-3">
          <div className="min-w-0">
            <div className="font-medium text-foreground">
              {pick({
                zh: '窗口聚焦时静默通知',
                en: 'Suppress notifications while focused',
              })}
            </div>
            <div className="text-xs text-muted-foreground">
              {pick({
                zh: '控制面设置：应用在前台时不弹出重复系统通知',
                en: 'Avoid duplicate OS alerts while Ello is active',
              })}
            </div>
          </div>
          <Switch
            checked={suppressFocused}
            disabled={saving}
            aria-label={pick({
              zh: '窗口聚焦时静默通知',
              en: 'Suppress notifications while focused',
            })}
            onCheckedChange={(checked) => {
              void patchSettings({
                suppress_notifications_while_focused: checked,
              });
            }}
          />
        </div>

        <div className="flex items-center justify-between gap-4 px-4 py-3">
          <div className="min-w-0">
            <div className="font-medium text-foreground">
              {pick({
                zh: '提交时自动剥离 AI 署名行',
                en: 'Strip agent Co-Authored-By trailers',
              })}
            </div>
            <div className="text-xs text-muted-foreground">
              {pick({
                zh: 'Git 提交与合并时自动移除模型 Co-Authored-By 行',
                en: 'Remove agent co-author trailers during git commit/merge',
              })}
            </div>
          </div>
          <Switch
            checked={stripCoauthors}
            disabled={saving}
            aria-label={pick({
              zh: '提交时自动剥离 AI 署名行',
              en: 'Strip agent Co-Authored-By trailers',
            })}
            onCheckedChange={(checked) => {
              void patchSettings({ strip_agent_coauthors: checked });
            }}
          />
        </div>

        <div className="flex items-center justify-between gap-4 px-4 py-3">
          <div className="min-w-0">
            <div className="font-medium text-foreground">
              {pick({
                zh: '重启后自动续跑中断会话',
                en: 'Continue interrupted threads after restart',
              })}
            </div>
            <div className="text-xs text-muted-foreground">
              {pick({
                zh: '关闭时仅在会话顶部提供手动一键续跑按钮',
                en: 'When off, interrupted threads show a manual Resume banner',
              })}
            </div>
          </div>
          <Switch
            checked={continueAfterRestart}
            disabled={saving}
            aria-label={pick({
              zh: '重启后自动续跑中断会话',
              en: 'Continue interrupted threads after restart',
            })}
            onCheckedChange={(checked) => {
              void patchSettings({ continue_threads_after_restart: checked });
            }}
          />
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
          <div className="min-w-0">
            <div className="font-medium text-foreground">
              {t('settings.defPermMode')}
            </div>
            {activePerm && (
              <div className="text-xs text-muted-foreground">
                {t(activePerm.descKey)}
              </div>
            )}
          </div>
          <div
            role="group"
            aria-label={t('settings.defPermMode')}
            className="inline-flex rounded-md border border-border bg-muted/50 p-0.5"
          >
            {PERM_OPTIONS.map((option) => {
              const active = defaultPerm === option.id;
              return (
                <button
                  key={option.id}
                  type="button"
                  disabled={saving}
                  aria-pressed={active}
                  onClick={() => {
                    void patchSettings({ default_permission_mode: option.id });
                  }}
                  className={cn(
                    'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                    active
                      ? 'bg-background text-foreground shadow-sm'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {t(option.labelKey)}
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
