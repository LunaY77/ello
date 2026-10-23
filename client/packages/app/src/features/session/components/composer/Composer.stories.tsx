import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect, useState } from 'react';

import { useSessionState } from '../../api/use-session';

import { Composer } from './Composer';

import { hostFor } from '@/features/commands';
import { ConnectionProvider, type ConnectionEnv } from '@/features/connection';
import { FakeServer } from '@/testing/fake-server';
import {
  openLiveSession,
  serveSession,
  SESSION_ID,
} from '@/testing/live-session';
import { createTestEnv } from '@/testing/RenderWithProviders';

/** 接 FakeServer 的真实 ElloClient：订阅一个会话后渲染 composer。 */
function LiveComposer({ running }: { running: boolean }) {
  const [env] = useState<ConnectionEnv>(
    () =>
      createTestEnv(
        serveSession(
          new FakeServer(),
          running
            ? {
                status: { run_id: 'r1', state: 'running' },
                queue: [
                  {
                    id: 'q1',
                    kind: 'steer',
                    content: '顺便检查 refresh token',
                  },
                ],
              }
            : {},
        ),
      ).env,
  );
  const entry = env.registry.get('local')!;
  useEffect(() => {
    location.hash = `#/c/local/s/${SESSION_ID}`;
    void openLiveSession(entry.client);
  }, [entry]);
  return (
    <ConnectionProvider env={env}>
      <Inner entryId={entry.id} env={env} />
    </ConnectionProvider>
  );
}

function Inner({ entryId, env }: { entryId: string; env: ConnectionEnv }) {
  const entry = env.registry.get(entryId)!;
  const session = useSessionState(entryId, SESSION_ID);
  return session ? (
    <Composer connectionId={entryId} host={hostFor(entry)} session={session} />
  ) : null;
}

const meta = {
  title: 'Session/Composer',
  component: LiveComposer,
  args: { running: false },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="flex h-[420px] flex-col justify-end">{Story()}</div>
    ),
  ],
} satisfies Meta<typeof LiveComposer>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 空闲：输入 `/` 查看命令，`@` 引用文件，`$` 引用 skill，`!` 运行命令。 */
export const Idle: Story = {};

/** 运行中：中断与发送并排，上方是排队的消息。 */
export const Running: Story = { args: { running: true } };
