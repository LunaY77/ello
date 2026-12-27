import { ChevronRight, ExternalLink, RefreshCw } from 'lucide-react';
import { useEffect, useState } from 'react';
import { toast } from 'sonner';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import {
  SettingsGroup,
  SettingsRow,
  SettingsSectionHeader,
  SettingsStatusBadge,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import { Kbd } from '@/components/ui/kbd';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { env } from '@/config/env';
import { queryKeys, useSettings, useShell } from '@/features/connection';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type {
  AppSettings,
  AppSettingsPatch,
  SessionPermissionMode,
} from '@/lib/api';
import {
  desktopCheckForUpdates,
  desktopGetUpdateStatus,
  desktopOpenExternalUrl,
  desktopSetKeepAwake,
  desktopSetQuitHold,
  isElectronDesktop,
  subscribeDesktopUpdateStatus,
  type DesktopUpdateStatus,
} from '@/lib/desktop';
import { describeError, isConflict } from '@/lib/errors';
import { isDesktop, isMac } from '@/lib/platform';
import { getOverlaysActions } from '@/store/overlays';
import {
  type SendKeyMode,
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

/** 通用设置：实时读写 `GET / PATCH /v1/settings`（乐观锁）、发送键偏好、桌面防休眠/长按退出守卫与快捷键入口。 */
export function GeneralSection({ desktopOverride }: GeneralSectionProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: settings, refetch } = useSettings();
  const { query, sectionMatched } = useSettingsSearch();
  const [saving, setSaving] = useState(false);
  const [updateStatus, setUpdateStatus] = useState<DesktopUpdateStatus | null>(
    null,
  );
  const [checkingUpdates, setCheckingUpdates] = useState(false);

  useEffect(() => {
    if (!isElectronDesktop()) return undefined;
    let cancelled = false;
    const unsubscribe = subscribeDesktopUpdateStatus((next) => {
      if (!cancelled) {
        setUpdateStatus(next);
      }
    });
    void desktopGetUpdateStatus().then((next) => {
      if (!cancelled && next) {
        setUpdateStatus(next);
      }
    });
    return () => {
      cancelled = true;
      unsubscribe();
    };
  }, []);

  const handleManualUpdateCheck = async () => {
    if (checkingUpdates || !isElectronDesktop()) return;
    setCheckingUpdates(true);
    try {
      const next = await desktopCheckForUpdates();
      if (next) {
        setUpdateStatus(next);
      }
    } finally {
      setCheckingUpdates(false);
    }
  };

  const showShortcutsEntry =
    query.trim().length === 0 ||
    sectionMatched ||
    matchesSettingsQuery(
      query,
      '查看全部快捷键 View all shortcuts keyboard keymap kbd 键位 快捷键',
    );

  const mac = isMac();
  const showDesktopGuards =
    desktopOverride ?? (isElectronDesktop() || isDesktop());
  const sendKeyMode = useSendKeyMode();
  const setSendKeyMode = usePrefsActions().setSendKeyMode;

  const defaultPerm: SessionPermissionMode =
    settings?.default_permission_mode ?? 'accept_edits';
  const stripCoauthors = settings?.strip_agent_coauthors ?? true;
  const continueAfterRestart =
    settings?.continue_threads_after_restart ?? false;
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

  const sendKeyTooltip =
    sendKeyMode === 'enter'
      ? pick({
          zh: '按 Enter 发送，⇧Enter 换行',
          en: 'Enter sends, ⇧Enter inserts a newline',
        })
      : pick({
          zh: `按 ${mac ? '⌘Enter' : 'Ctrl+Enter'} 发送，Enter 换行`,
          en: `${mac ? '⌘Enter' : 'Ctrl+Enter'} sends, Enter inserts a newline`,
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
      <SettingsSectionHeader title={t('settings.general')} />

      <SettingsGroup title={pick({ zh: '输入框', en: 'Composer' })}>
        <SettingsRow
          data-testid="general-send-key-row"
          title={pick({ zh: '消息发送快捷键', en: 'Send message shortcut' })}
          tooltip={sendKeyTooltip}
          searchText="sendKeyMode enter cmd-enter 发送 快捷键"
          control={
            <div
              role="group"
              aria-label={pick({
                zh: '消息发送快捷键',
                en: 'Send message shortcut',
              })}
              className="inline-flex rounded-[var(--radius-sm)] border border-border bg-muted/50 p-0.5"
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
                      'h-6 rounded-[var(--radius-xs)] px-2.5 text-xs font-medium transition-colors',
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
        title={pick({ zh: '执行与会话', en: 'Execution & sessions' })}
      >
        <SettingsRow
          title={t('settings.defPermMode')}
          tooltip={activePerm ? t(activePerm.descKey) : undefined}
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
          title={pick({
            zh: 'Git 提交时自动移除 AI 署名行',
            en: 'Strip AI co-author trailers on Git commit',
          })}
          searchText="strip_agent_coauthors git commit trailer 署名"
          control={
            <Switch
              checked={stripCoauthors}
              disabled={saving}
              aria-label={pick({
                zh: 'Git 提交时自动移除 AI 署名行',
                en: 'Strip AI co-author trailers on Git commit',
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

      <SettingsGroup title={pick({ zh: '快捷键', en: 'Shortcuts' })}>
        {showShortcutsEntry && (
          <div data-testid="general-shortcuts-row">
            <button
              type="button"
              data-testid="general-open-shortcuts-btn"
              onClick={() => {
                getOverlaysActions().openDialog('shortcuts');
              }}
              className="flex min-h-[44px] w-full items-center justify-between gap-4 px-4 py-2.5 text-left transition-colors hover:bg-accent/40 focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span className="text-sm font-medium text-foreground">
                {pick({ zh: '查看全部快捷键', en: 'View all shortcuts' })}
              </span>
              <span className="inline-flex shrink-0 items-center gap-1.5 text-muted-foreground">
                <Kbd aria-hidden="true">{mac ? '⌘/' : 'Ctrl+/'}</Kbd>
                <ChevronRight aria-hidden="true" className="size-3.5" />
              </span>
            </button>
          </div>
        )}
      </SettingsGroup>

      <SettingsGroup title={pick({ zh: '关于', en: 'About' })}>
        <SettingsRow
          data-testid="general-about-version-row"
          title={pick({ zh: '当前版本', en: 'Version' })}
          searchText="about version update release 关于 版本 更新 下载 ello"
          control={
            <div className="flex flex-wrap items-center gap-2">
              <span
                data-testid="general-about-current-version"
                className="font-mono text-xs text-muted-foreground"
              >
                {`v${(updateStatus?.currentVersion ?? env.appVersion).replace(/^[vV]/, '')}`}
              </span>
              {updateStatus?.updateAvailable &&
              updateStatus.latestVersion &&
              updateStatus.releaseUrl ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="general-about-update-link"
                  className="h-7 gap-1.5 text-xs"
                  onClick={() => {
                    if (!updateStatus.releaseUrl) return;
                    if (isElectronDesktop()) {
                      void desktopOpenExternalUrl(
                        updateStatus.releaseUrl,
                      ).catch(() => undefined);
                    } else if (typeof window !== 'undefined') {
                      window.open(
                        updateStatus.releaseUrl,
                        '_blank',
                        'noopener,noreferrer',
                      );
                    }
                  }}
                >
                  <span>
                    {pick({
                      zh: `发现可用更新 v${updateStatus.latestVersion.replace(/^[vV]/, '')} · 查看下载`,
                      en: `v${updateStatus.latestVersion.replace(/^[vV]/, '')} available · View download`,
                    })}
                  </span>
                  <ExternalLink aria-hidden="true" className="size-3.5" />
                </Button>
              ) : updateStatus?.checkedAt ? (
                <SettingsStatusBadge tone="neutral">
                  {pick({ zh: '已是最新', en: 'Up to date' })}
                </SettingsStatusBadge>
              ) : null}
              {isElectronDesktop() && !updateStatus?.updateAvailable && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  data-testid="general-about-check-updates-btn"
                  disabled={checkingUpdates}
                  className="h-7 gap-1.5 text-xs"
                  onClick={() => void handleManualUpdateCheck()}
                >
                  <RefreshCw
                    aria-hidden="true"
                    className={cn('size-3', checkingUpdates && 'animate-spin')}
                  />
                  <span>
                    {checkingUpdates
                      ? pick({ zh: '正在检查…', en: 'Checking…' })
                      : pick({ zh: '检查更新', en: 'Check for updates' })}
                  </span>
                </Button>
              )}
            </div>
          }
        />
      </SettingsGroup>
    </div>
  );
}
