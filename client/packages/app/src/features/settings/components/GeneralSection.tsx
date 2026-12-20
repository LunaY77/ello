import { useEffect, useState } from 'react';
import { toast } from 'sonner';

import {
  SettingsGroup,
  SettingsRow,
  SettingsSectionHeader,
} from './SettingsParts';

import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { queryKeys, useSettings, useShell } from '@/features/connection';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type {
  AppSettings,
  AppSettingsPatch,
  SessionPermissionMode,
} from '@/lib/api';
import {
  desktopSetKeepAwake,
  desktopSetQuitHold,
  isElectronDesktop,
} from '@/lib/desktop';
import { describeError, isConflict } from '@/lib/errors';
import { isDesktop, isMac } from '@/lib/platform';
import {
  type SendKeyMode,
  useNotificationPrefs,
  usePrefsActions,
  useSendKeyMode,
} from '@/store/prefs';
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

export interface GeneralSectionProps {
  /** 仅用于测试/Storybook 覆盖桌面环境可见性。 */
  desktopOverride?: boolean;
}

/** C30 · 通用设置：实时读写 `GET / PATCH /v1/settings`（乐观锁）、桌面防休眠/长按退出守卫 + Q4 发送键偏好。 */
export function GeneralSection({ desktopOverride }: GeneralSectionProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: settings, refetch } = useSettings();
  const [saving, setSaving] = useState(false);

  const mac = isMac();
  const showDesktopGuards =
    desktopOverride ?? (isElectronDesktop() || isDesktop());
  const sendKeyMode = useSendKeyMode();
  const setSendKeyMode = usePrefsActions().setSendKeyMode;
  const notificationsEnabled = useNotificationPrefs().enabled;
  const setNotification = usePrefsActions().setNotification;

  const defaultPerm: SessionPermissionMode =
    settings?.default_permission_mode ?? 'accept_edits';
  const stripCoauthors = settings?.strip_agent_coauthors ?? true;
  const continueAfterRestart =
    settings?.continue_threads_after_restart ?? false;
  const suppressFocused =
    settings?.suppress_notifications_while_focused ?? true;
  const keepAwake = settings?.keep_awake ?? false;
  const quitHold = settings?.quit_hold ?? false;

  useEffect(() => {
    if (!settings || !isElectronDesktop()) return;
    void desktopSetKeepAwake(settings.keep_awake).catch(() => undefined);
    void desktopSetQuitHold(settings.quit_hold).catch(() => undefined);
  }, [settings]);

  const activePerm =
    PERM_OPTIONS.find((item) => item.id === defaultPerm) ?? PERM_OPTIONS[1];

  const sendKeyOptions: readonly { value: SendKeyMode; label: string }[] = [
    {
      value: 'enter',
      label: pick({ zh: 'Enter 发送', en: 'Enter to send' }),
    },
    {
      value: 'cmd-enter',
      label: mac
        ? pick({ zh: '⌘Enter 发送', en: '⌘Enter to send' })
        : pick({ zh: 'Ctrl+Enter 发送', en: 'Ctrl+Enter to send' }),
    },
  ];

  const sendKeyHint =
    sendKeyMode === 'enter'
      ? pick({
          zh: `按 Enter 发送、⇧Enter 换行；运行中按 ${mac ? '⌘Enter' : 'Ctrl+Enter'} 反转 Steer ↔ Queue`,
          en: `Enter sends, ⇧Enter inserts newline; while running, ${mac ? '⌘Enter' : 'Ctrl+Enter'} reverses Steer ↔ Queue`,
        })
      : pick({
          zh: `按 ${mac ? '⌘Enter' : 'Ctrl+Enter'} 发送、Enter 换行；运行中按 ${mac ? '⌥⌘Enter' : 'Ctrl+Alt+Enter'} 反转 Steer ↔ Queue`,
          en: `${mac ? '⌘Enter' : 'Ctrl+Enter'} sends, Enter inserts newline; while running, ${mac ? '⌥⌘Enter' : 'Ctrl+Alt+Enter'} reverses Steer ↔ Queue`,
        });

  const patchSettings = async (
    patch: Omit<AppSettingsPatch, 'expected_revision'>,
  ): Promise<AppSettings | null> => {
    if (!shell || saving) return null;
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
      return updated;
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
      return null;
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="flex flex-col gap-5 text-sm">
      <SettingsSectionHeader
        title={t('settings.general')}
        description={pick({
          zh: '管理输入框发送键、默认执行权限、通知静默与会话恢复行为。',
          en: 'Configure composer send keys, default permission mode, focus muting, and thread resume.',
        })}
      />

      <SettingsGroup title={pick({ zh: '输入框', en: 'Composer' })}>
        <SettingsRow
          data-testid="general-send-key-row"
          title={pick({ zh: '消息发送快捷键', en: 'Send message shortcut' })}
          description={sendKeyHint}
          searchText="sendKeyMode enter cmd-enter steer queue 发送 快捷键"
          control={
            <div
              role="group"
              aria-label={pick({
                zh: '消息发送快捷键',
                en: 'Send message shortcut',
              })}
              className="inline-flex rounded-[6px] border border-border bg-muted/50 p-0.5"
            >
              {sendKeyOptions.map((option) => {
                const active = sendKeyMode === option.value;
                return (
                  <button
                    key={option.value}
                    type="button"
                    aria-pressed={active}
                    onClick={() => {
                      setSendKeyMode(option.value);
                    }}
                    className={cn(
                      'h-6 rounded-[4px] px-2.5 text-[12px] font-medium transition-colors',
                      active
                        ? 'bg-background text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {option.label}
                  </button>
                );
              })}
            </div>
          }
        />
      </SettingsGroup>

      <SettingsGroup
        title={pick({ zh: '控制面行为与权限', en: 'Control plane & behavior' })}
      >
        <SettingsRow
          title={t('settings.defPermMode')}
          description={activePerm ? t(activePerm.descKey) : undefined}
          searchText="permission mode ask accept_edits smart_auto full_access 权限"
          control={
            <Select
              value={defaultPerm}
              disabled={saving}
              onValueChange={(value) => {
                const matched = PERM_OPTIONS.find((item) => item.id === value);
                if (matched) {
                  void patchSettings({ default_permission_mode: matched.id });
                }
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label={t('settings.defPermMode')}
                className="min-w-[144px]"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {PERM_OPTIONS.map((option) => (
                  <SelectItem key={option.id} value={option.id}>
                    {t(option.labelKey)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          }
        />

        <SettingsRow
          title={t('settings.notifications')}
          description={t('settings.notifHint')}
          searchText="notifications 系统通知"
          control={
            <Switch
              checked={notificationsEnabled}
              aria-label={t('settings.notifications')}
              onCheckedChange={(checked) => {
                setNotification('enabled', checked);
              }}
            />
          }
        />

        <SettingsRow
          title={pick({
            zh: '窗口聚焦时静默通知',
            en: 'Suppress notifications while focused',
          })}
          description={pick({
            zh: '控制面设置：应用在前台时不弹出重复系统通知',
            en: 'Avoid duplicate OS alerts while Ello is active',
          })}
          searchText="suppress_notifications_while_focused focus mute 前台 静默"
          control={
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
          }
        />

        <SettingsRow
          title={pick({
            zh: '提交时自动剥离 AI 署名行',
            en: 'Strip agent Co-Authored-By trailers',
          })}
          description={pick({
            zh: 'Git 提交与合并时自动移除模型 Co-Authored-By 行',
            en: 'Remove agent co-author trailers during git commit/merge',
          })}
          searchText="strip_agent_coauthors git commit trailer 署名"
          control={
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
          }
        />

        <SettingsRow
          title={pick({
            zh: '重启后自动续跑中断会话',
            en: 'Continue interrupted threads after restart',
          })}
          description={pick({
            zh: '关闭时仅在会话顶部提供手动一键续跑按钮',
            en: 'When off, interrupted threads show a manual Resume banner',
          })}
          searchText="continue_threads_after_restart resume 重启 续跑"
          control={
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
          }
        />

        {showDesktopGuards && (
          <>
            <SettingsRow
              data-testid="general-keep-awake-row"
              title={pick({
                zh: '防休眠（保持系统唤醒）',
                en: 'Prevent system sleep',
              })}
              searchText="keep_awake sleep awake 防休眠 息屏 唤醒"
              control={
                <Switch
                  data-testid="general-keep-awake-switch"
                  checked={keepAwake}
                  disabled={saving}
                  aria-label={pick({
                    zh: '防休眠（保持系统唤醒）',
                    en: 'Prevent system sleep',
                  })}
                  onCheckedChange={(checked) => {
                    void patchSettings({ keep_awake: checked }).then(
                      (updated) => {
                        if (updated) {
                          void desktopSetKeepAwake(updated.keep_awake).catch(
                            () => undefined,
                          );
                        }
                      },
                    );
                  }}
                />
              }
            />

            <SettingsRow
              data-testid="general-quit-hold-row"
              title={pick({
                zh: `长按 ${mac ? '⌘Q' : 'Ctrl+Q'} 退出`,
                en: `Hold ${mac ? '⌘Q' : 'Ctrl+Q'} to quit`,
              })}
              searchText="quit_hold quit cmd+q ctrl+q 长按 退出 防误触"
              control={
                <Switch
                  data-testid="general-quit-hold-switch"
                  checked={quitHold}
                  disabled={saving}
                  aria-label={pick({
                    zh: `长按 ${mac ? '⌘Q' : 'Ctrl+Q'} 退出`,
                    en: `Hold ${mac ? '⌘Q' : 'Ctrl+Q'} to quit`,
                  })}
                  onCheckedChange={(checked) => {
                    void patchSettings({ quit_hold: checked }).then(
                      (updated) => {
                        if (updated) {
                          void desktopSetQuitHold(updated.quit_hold).catch(
                            () => undefined,
                          );
                        }
                      },
                    );
                  }}
                />
              }
            />
          </>
        )}
      </SettingsGroup>
    </div>
  );
}
