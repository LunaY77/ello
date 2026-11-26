import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useMemo, useState } from 'react';

import { NotificationSinkContext } from '../model/context';

import { NotificationHost } from './NotificationHost';

import { ConnectionProvider, type Credentials } from '@/features/connection';
import type {
  NotificationPermission,
  NotificationSink,
  SystemNotification,
} from '@/lib/notify';
import { getPrefsState } from '@/store/prefs';
import { brokenModels, FakeBackend } from '@/testing/fake-backend';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

interface HarnessProps {
  foreground?: boolean;
  connected?: boolean;
  permission?: NotificationPermission;
  seedItems?: SystemNotification[];
  triggerDegraded?: boolean;
  emptyLabel?: string;
}

function NotificationHarness({
  foreground = false,
  connected = true,
  permission = 'granted',
  seedItems = [],
  triggerDegraded = false,
  emptyLabel = '暂无系统通知',
}: HarnessProps) {
  const [shown, setShown] = useState<SystemNotification[]>(seedItems);

  const testShell = useMemo(() => {
    const backend = new FakeBackend();
    if (triggerDegraded) backend.modelSource = brokenModels();
    return createTestShell(backend);
  }, [triggerDegraded]);

  useEffect(() => {
    getPrefsState().saveConnection({
      source: 'local',
      baseUrl: TEST_BASE_URL,
    });
  }, []);

  const credentials = useMemo<Credentials>(
    () =>
      connected
        ? testShell.credentials
        : {
            localAvailable: false,
            load: () => Promise.resolve(null),
            save: () => Promise.resolve(),
            clear: () => Promise.resolve(),
          },
    [connected, testShell.credentials],
  );

  const sink = useMemo<NotificationSink>(
    () => ({
      permission: () => Promise.resolve(permission),
      request: () => Promise.resolve(permission),
      show: (notification) => {
        setShown((prev) => [...prev, notification]);
        return Promise.resolve();
      },
    }),
    [permission],
  );

  return (
    <ConnectionProvider
      credentials={credentials}
      shellOptions={testShell.shellOptions}
    >
      <NotificationSinkContext.Provider value={sink}>
        <NotificationHost isForeground={() => foreground} />
        <div className="flex w-[420px] flex-col gap-3 rounded-lg border border-border bg-card p-4 text-sm">
          <div className="flex items-center justify-between">
            <span className="font-medium">系统通知宿主</span>
            <span className="text-xs text-muted-foreground">
              {!connected ? '连接中' : foreground ? '窗口在前台' : '窗口在后台'}
              {' · '}权限 {permission}
            </span>
          </div>
          {shown.length === 0 ? (
            <p className="text-xs text-muted-foreground">{emptyLabel}</p>
          ) : (
            <ul
              aria-label="系统通知列表"
              tabIndex={0}
              className="flex max-h-56 flex-col gap-2 overflow-y-auto focus-visible:outline-2 focus-visible:outline-ring"
            >
              {shown.map((item, idx) => (
                <li
                  key={`${item.title}-${idx}`}
                  className="rounded-md border border-border bg-background px-3 py-2"
                >
                  <div className="truncate font-medium">{item.title}</div>
                  {item.body && (
                    <div className="mt-0.5 line-clamp-2 text-xs text-muted-foreground">
                      {item.body}
                    </div>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      </NotificationSinkContext.Provider>
    </ConnectionProvider>
  );
}

const meta = {
  title: 'Notifications/NotificationHost',
  component: NotificationHost,
} satisfies Meta<typeof NotificationHost>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：窗口在后台且权限已授予，收到待发消息后投递系统通知。 */
export const Default: Story = {
  render: () => (
    <NotificationHarness
      seedItems={[
        {
          tag: 'outbox:1',
          title: '整理发票',
          body: '4 月份的 12 张电子发票已经归档完成。',
        },
      ]}
    />
  ),
};

/** 空态：窗口位于前台，不触发系统通知。 */
export const Empty: Story = {
  render: () => (
    <NotificationHarness
      foreground
      emptyLabel="窗口在前台时静默，不发送系统通知。"
    />
  ),
};

/** 加载态：服务尚未就绪，Notifier 暂未启动。 */
export const Loading: Story = {
  render: () => (
    <NotificationHarness
      connected={false}
      emptyLabel="等待服务连接就绪后启动通知监听…"
    />
  ),
};

/** 异常态：系统通知权限被拒绝或服务健康降级。 */
export const Error: Story = {
  render: () => (
    <NotificationHarness
      permission="denied"
      triggerDegraded
      seedItems={[
        {
          tag: 'health:degraded',
          title: '模型配置出错',
          body: '请打开设置检查模型配置（通知权限当前为 denied）。',
        },
      ]}
    />
  ),
};

/** 溢出边界：多条超长标题与正文的通知在固定高度列表内滚动与截断。 */
export const Overflow: Story = {
  render: () => (
    <NotificationHarness
      seedItems={Array.from({ length: 6 }, (_, index) => ({
        tag: `overflow:${index + 1}`,
        title: `长任务通知 ${index + 1}：自动化文档归档与多仓库依赖巡检结果汇总`,
        body: '这是一段很长的系统通知正文，用于验证在窄宽度与固定最大高度容器中，多条通知同时到达时的截断、换行与滚动行为是否正常。',
      }))}
    />
  ),
};
