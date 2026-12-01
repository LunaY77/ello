import { useState } from 'react';

import { Switch } from '@/components/ui/switch';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import type { SessionPermissionMode } from '@/lib/api';
import { usePrefsStore } from '@/store/prefs';
import { cn } from '@/utils/cn';

const PERM_OPTIONS: readonly {
  id: SessionPermissionMode;
  label: string;
  descKey: MessageKey;
}[] = [
  { id: 'ask', label: 'Ask', descKey: 'composer.permAsk' },
  { id: 'default', label: 'Default', descKey: 'composer.permDefault' },
  { id: 'turbo', label: 'Turbo', descKey: 'composer.permTurbo' },
];

/** 设置 · 通用：开机自启、系统通知总开关、默认权限模式。 */
export function GeneralSection() {
  const { t } = useI18n();
  const [autoStart, setAutoStart] = useState(true);
  const [defaultPerm, setDefaultPerm] =
    useState<SessionPermissionMode>('default');
  const notificationsEnabled = usePrefsStore(
    (state) => state.notifications.enabled,
  );
  const setNotification = usePrefsStore((state) => state.setNotification);

  const activePerm =
    PERM_OPTIONS.find((item) => item.id === defaultPerm) ?? PERM_OPTIONS[1];

  return (
    <div className="flex flex-col gap-5 text-sm">
      <h2 className="text-base font-medium text-foreground">
        {t('settings.general')}
      </h2>

      <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card">
        <div className="flex items-center justify-between gap-4 px-4 py-3">
          <span className="font-medium text-foreground">
            {t('settings.autoStart')}
          </span>
          <Switch
            checked={autoStart}
            aria-label={t('settings.autoStart')}
            onCheckedChange={setAutoStart}
          />
        </div>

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
                  aria-pressed={active}
                  onClick={() => {
                    setDefaultPerm(option.id);
                  }}
                  className={cn(
                    'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                    active
                      ? 'bg-background text-foreground shadow-sm'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {option.label}
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
