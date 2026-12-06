import { useParams } from 'react-router';

import { PageHeader } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { getUiState, SETTINGS_TABS, type SettingsTab } from '@/store/ui';

function isSettingsTab(value: string | undefined): value is SettingsTab {
  return Boolean(value && (SETTINGS_TABS as readonly string[]).includes(value));
}

/** 全页设置预留槽位路由（/settings/:tab?，Batch 9 接管；Batch 2 仍由 SettingsDialog 提供完整设置）。 */
export default function SettingsRoute() {
  const { tab } = useParams();
  const { t, pick } = useI18n();
  const targetTab: SettingsTab = isSettingsTab(tab) ? tab : 'general';

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-background">
      <PageHeader>
        <h1 className="text-[13px] font-medium text-foreground">
          {t('nav.settings')}
        </h1>
      </PageHeader>
      <div className="mx-auto flex w-full max-w-[560px] flex-1 flex-col items-center justify-center gap-3 px-5 py-12 text-center">
        <p className="text-sm text-muted-foreground">
          {pick({
            zh: '设置页槽位已预留，当前请通过设置弹窗管理全部偏好与 Skills。',
            en: 'Full-page settings slot reserved. Open the Settings dialog to manage preferences and Skills.',
          })}
        </p>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => {
            getUiState().openSettings(targetTab);
          }}
        >
          {t('nav.settings')}
        </Button>
      </div>
    </div>
  );
}
