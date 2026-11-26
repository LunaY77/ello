import { Fact, Facts, Page, WhereToChange } from './SettingsParts';

import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import type { Health } from '@/lib/api';
import { healthReasons, openReason } from '@/lib/health';
import { shellSelectors, useShellStore } from '@/store/shell';
import { getUiState } from '@/store/ui';
import { elapsed, timeOfDay } from '@/utils/format';

/** 设置里的“外壳状态”：版本、运行了多久、飞书、各项计数；`degraded` 时一条条列出原因。 */
export function StatusSection() {
  const health = useShellStore(shellSelectors.health);
  const phase = useShellStore((state) => state.connection.phase);
  return (
    <Page
      title="外壳状态"
      intro="Ello 外壳现在好不好。侧栏底部的状态区是这一页的入口，两处的说法一致。"
    >
      {!health ? (
        <p className="text-muted-foreground">
          {phase === 'live'
            ? '正在读取外壳的状态…'
            : '现在没有连上外壳，读不到它的状态。'}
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
            <Fact label="飞书">{feishuText(health)}</Fact>
            <Fact label="进行中的运行">{health.counts.running_runs}</Fact>
            <Fact label="等待处理的事件">{health.counts.pending_events}</Fact>
            <Fact label="消息投递">
              {health.counts.outbox_pending} 条待发送 ·{' '}
              {health.counts.outbox_dead} 条失败 ·{' '}
              {health.counts.outbox_uncertain} 条不确定
            </Fact>
            <Fact label="待回答的审批">
              {health.counts.approvals_pending ?? '外壳还没有这项能力'}
            </Fact>
            <Fact label="安静时段">{quietText(health)}</Fact>
          </Facts>
        </>
      )}
      <WhereToChange>
        这里只读。时区、安静时段、飞书都在外壳所在机器的 config.toml（默认
        ~/.ello/config.toml）里改：timezone、[quiet_hours]、[channels.feishu]。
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
    <section aria-label="需要注意的事" className="flex flex-col gap-2">
      <p className="flex items-center gap-2 font-medium text-warning">
        <span aria-hidden className="size-2 rounded-full bg-warning" />
        外壳需要注意
      </p>
      {!reasons.length && (
        <p className="text-muted-foreground">
          外壳报告了异常，但没有说明是哪一项。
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
                    : '去模型来源'}
                </Button>
              </div>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}

function feishuText(health: Health): string {
  const feishu = health.channels.feishu;
  if (!feishu) return '外壳没有报告飞书渠道';
  if (!feishu.enabled) return '没启用';
  if (feishu.connected) return '已连上';
  return `启用了，但没有连上${feishu.error ? `：${feishu.error}` : ''}`;
}

function quietText(health: Health): string {
  const quiet = health.quiet_hours;
  if (!quiet) return '外壳还没有这项能力';
  if (!quiet.active) return '现在不在安静时段';
  const until = quiet.until ? timeOfDay(quiet.until) : '';
  return until ? `现在是安静时段，到 ${until}` : '现在是安静时段';
}
