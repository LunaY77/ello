import { Search, Sparkles } from 'lucide-react';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import {
  SettingsGroup,
  SettingsSectionHeader,
  SettingsStatusBadge,
  WhereToChange,
} from './SettingsParts';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

type ProviderId = 'gemini' | 'deepseek';

interface ProviderSpec {
  id: ProviderId;
  name: { zh: string; en: string };
  model: string;
  envKey: string;
  tier: 'primary' | 'fallback';
}

const PROVIDERS: readonly ProviderSpec[] = [
  {
    id: 'gemini',
    name: { zh: 'Google Gemini Grounding', en: 'Google Gemini Grounding' },
    model: 'gemini-2.5-flash',
    envKey: 'GEMINI_API_KEY',
    tier: 'primary',
  },
  {
    id: 'deepseek',
    name: { zh: 'DeepSeek 联网搜索', en: 'DeepSeek web search' },
    model: 'deepseek-chat',
    envKey: 'DEEPSEEK_API_KEY',
    tier: 'fallback',
  },
];

/**
 * 联网搜索说明（只读诚实视图）：
 * 当前控制面 `/v1/settings` 尚未暴露联网搜索密钥读写与实时探活端点，
 * 因此以只读形式诚实展示服务端支持的环境变量与路由优先级，绝不提供假 Key 或假连通性测试。
 */
export function SearchSection() {
  const { t, pick } = useI18n();
  const { query, sectionMatched } = useSettingsSearch();

  const visibleProviders =
    query.trim().length > 0 && !sectionMatched
      ? PROVIDERS.filter((provider) =>
          matchesSettingsQuery(
            query,
            provider.name.zh,
            provider.name.en,
            provider.model,
            provider.envKey,
            'search 联网搜索 grounding',
          ),
        )
      : PROVIDERS;

  return (
    <div className="flex flex-col gap-5 text-sm">
      <SettingsSectionHeader
        title={t('settings.search')}
        description={pick({
          zh: '联网检索由控制面服务端按环境变量托管，此处展示已支持的搜索提供方与优先级。',
          en: 'Web search credentials are managed via control-plane server environment variables. Supported providers and priority are shown below.',
        })}
      />

      <SettingsGroup title={pick({ zh: '搜索提供方', en: 'Search providers' })}>
        {visibleProviders.map((provider) => (
          <div
            key={provider.id}
            data-testid={`search-provider-${provider.id}`}
            className="flex flex-wrap items-center justify-between gap-3 px-4 py-3"
          >
            <div className="flex min-w-0 flex-1 items-center gap-3">
              <span
                aria-hidden="true"
                className="flex size-7 shrink-0 items-center justify-center rounded-[6px] border border-border bg-muted/60 text-muted-foreground"
              >
                {provider.id === 'gemini' ? (
                  <Sparkles className="size-3.5 text-foreground" />
                ) : (
                  <Search className="size-3.5" />
                )}
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="truncate text-[13px] font-medium text-foreground">
                    {pick(provider.name)}
                  </span>
                  <span
                    className={cn(
                      'rounded-[5px] px-1.5 py-0.5 text-[11px] font-medium',
                      provider.tier === 'primary'
                        ? 'bg-accent text-foreground'
                        : 'border border-border text-muted-foreground',
                    )}
                  >
                    {provider.tier === 'primary'
                      ? pick({ zh: '主用', en: 'Primary' })
                      : pick({ zh: '备用', en: 'Fallback' })}
                  </span>
                </div>
                <div className="mt-0.5 flex flex-wrap items-center gap-2 font-mono text-[11px] text-muted-foreground">
                  <span>{provider.model}</span>
                  <span aria-hidden="true">·</span>
                  <span>{provider.envKey}</span>
                </div>
              </div>
            </div>

            <SettingsStatusBadge tone="neutral">
              {pick({ zh: '环境变量托管', en: 'Server env' })}
            </SettingsStatusBadge>
          </div>
        ))}
      </SettingsGroup>

      <WhereToChange>
        {pick({
          zh: '联网检索密钥仅在运行 Ello 控制面的主机环境变量中配置（GEMINI_API_KEY / DEEPSEEK_API_KEY），修改后重启控制面即可生效。当前客户端不存储也不明文读取搜索 API Key。',
          en: 'Web search API keys are configured exclusively in the control-plane host environment (GEMINI_API_KEY / DEEPSEEK_API_KEY) and take effect after restarting the service. The client never stores or reads search API keys.',
        })}
      </WhereToChange>
    </div>
  );
}
