import { Fact, Facts, Page, WhereToChange } from './SettingsParts';

import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import type { Health } from '@/lib/api';
import { healthReasons, openReason } from '@/lib/health';
import { shellSelectors, useShellStore } from '@/store/shell';
import { getUiState } from '@/store/ui';
import { elapsed, timeOfDay } from '@/utils/format';

/** 设置里的“服务状态”：版本、运行了多久、飞书、各项计数；`degraded` 时一条条列出原因。 */
export function StatusSection() {
  const health = useShellStore(shellSelectors.health);
  const phase = useShellStore((state) => state.connection.phase);
  return (
    <Page
      title="服务状态"
      intro="Ello 服务运行状态。侧栏底部的状态区是这一页的入口，两处的说法一致。"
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
            <Fact label="已运行">
              {elapsed(health.started_at) ? (
                <RelativeTime value={health.started_at} mode="elapsed" />
              ) : (
                '未知'
              )}
            </Fact>
            <Fact label="时区">{health.timezone}</Fact>
            <Fact label="飞书">
              {connectorText(health.connectors.feishu, '飞书')}
            </Fact>
            <Fact label="QQ">{connectorText(health.connectors.qq, 'QQ')}</Fact>
            <Fact label="进行中的任务">{health.counts.running_runs}</Fact>
            <Fact label="等待处理的事件">{health.counts.pending_events}</Fact>
            <Fact label="消息投递">
              {health.counts.outbox_pending} 条待发送 ·{' '}
              {health.counts.outbox_dead} 条失败 ·{' '}
              {health.counts.outbox_uncertain} 条不确定
            </Fact>
            <Fact label="待审批">
              {health.counts.approvals_pending ?? '当前服务版本不支持此功能'}
            </Fact>
            <Fact label="免打扰时段">{quietText(health)}</Fact>
          </Facts>
        </>
      )}
      <WhereToChange>
        这里只读。时区、免打扰时段、飞书与 QQ 都在服务所在机器的
        config.toml（默认
        ~/.ello/config.toml）里改：timezone、[quiet_hours]、[connectors.feishu]、[connectors.qq]。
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
        服务异常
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
            {/* 目标就是这一页的（飞书）不需要按钮。 */}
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
                  {reason.target.kind === 'messages'
                    ? '去主动消息'
                    : '去模型配置'}
                </Button>
              </div>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}

function connectorText(
  connector: Health['connectors']['feishu'] | undefined,
  label: string,
): string {
  if (!connector) return `服务没有报告${label}渠道`;
  if (!connector.enabled) return '没启用';
  if (connector.connected) return '已连上';
  return `启用了，但没有连上${connector.error ? `：${connector.error}` : ''}`;
}

function quietText(health: Health): string {
  const quiet = health.quiet_hours;
  if (!quiet) return '当前服务版本不支持此功能';
  if (!quiet.active) return '现在不在免打扰时段';
  const until = quiet.until ? timeOfDay(quiet.until) : '';
  return until ? `现在是免打扰时段，到 ${until}` : '现在是免打扰时段';
}
