import { Fact, Facts, Page, WhereToChange } from './SettingsParts';

import { Button } from '@/components/ui/button';
import { useObservabilityStatus } from '@/features/connection';
import type { Health } from '@/lib/api';
import { healthReasons, openReason } from '@/lib/health';
import { shellSelectors, useShellStore } from '@/store/shell';
import { getUiState } from '@/store/ui';

/** 设置里的“服务状态”：展示 v2 控制面健康度、数据库、运行中任务、在线连接器与 Langfuse 可观测状态。 */
export function StatusSection() {
  const health = useShellStore(shellSelectors.health);
  const phase = useShellStore((state) => state.connection.phase);
  const { data: obs } = useObservabilityStatus(phase === 'live');

  return (
    <Page
      title="服务状态"
      intro="Ello v2 控制面运行状态、活跃任务计数与可观测性导出健康度。"
    >
      {!health ? (
        <p className="text-muted-foreground">
          {phase === 'live'
            ? '正在读取服务状态…'
            : '现在没有连上服务，读不到它的状态。'}
        </p>
      ) : (
        <>
          <Verdict health={health} />
          <Facts>
            <Fact label="版本">{health.version}</Fact>
            <Fact label="API 协议">v{health.api_schema_version}</Fact>
            <Fact label="数据库">{health.db_ok ? '正常 (WAL)' : '异常'}</Fact>
            <Fact label="进行中的任务">{health.active_runs}</Fact>
            <Fact label="在线连接器">{health.connectors_connected}</Fact>
            <Fact label="桌面 Host">
              {health.desktop_host_online ? '在线' : '离线 / 纯 Web 模式'}
            </Fact>
            <Fact label="可观测性导出">
              {obs
                ? `${obs.exporter} (${obs.export_health.exported_spans} spans / ${obs.export_health.failed_exports} failed)`
                : `${health.observability.exporter} (${health.observability.exported_spans} spans)`}
            </Fact>
            {(obs?.langfuse_base_url ??
              health.observability.langfuse_base_url) && (
              <Fact label="Langfuse 端点" mono>
                {obs?.langfuse_base_url ??
                  health.observability.langfuse_base_url}
              </Fact>
            )}
          </Facts>
        </>
      )}
      <WhereToChange>
        基础引导与追踪配置位于服务所在机器的 $ELLO_HOME/config.toml。
      </WhereToChange>
    </Page>
  );
}

function Verdict({ health }: { health: Health }) {
  const reasons = healthReasons(health);
  if (health.status === 'ok')
    return (
      <p className="flex items-center gap-2 font-medium">
        <span aria-hidden className="size-2 rounded-full bg-success" />
        一切正常
      </p>
    );
  return (
    <section aria-label="异常项" className="flex flex-col gap-2">
      <p className="flex items-center gap-2 font-medium text-warning">
        <span aria-hidden className="size-2 rounded-full bg-warning" />
        {health.status === 'draining' ? '服务正在停止' : '服务异常'}
      </p>
      {!reasons.length && (
        <p className="text-muted-foreground">
          服务报告了异常，但没有说明是哪一项。
        </p>
      )}
      <ul className="flex flex-col gap-2">
        {reasons.map((reason) => (
          <li
            key={reason.id}
            className="flex flex-col gap-1 rounded-lg border border-warning/40 px-3 py-2.5"
          >
            <p className="font-medium">{reason.short}</p>
            <p>{reason.detail}</p>
            <p className="text-muted-foreground">{reason.todo}</p>
            {!(
              reason.target.kind === 'settings' &&
              reason.target.tab === 'status'
            ) && (
              <div>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    const ui = getUiState();
                    openReason(reason.target, {
                      openSettings: ui.openSettings,
                      closeDialogs: () => {
                        ui.openDialog(null);
                      },
                    });
                  }}
                >
                  {reason.target.kind === 'messages' ? '去主页' : '去模型配置'}
                </Button>
              </div>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}
