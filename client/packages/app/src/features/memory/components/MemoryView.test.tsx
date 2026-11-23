import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Link, Route, Routes } from 'react-router';
import { describe, expect, it, vi } from 'vitest';

import { MemoryTopicView, NewTopicView } from './MemoryPages';
import { MemoryView } from './MemoryView';

import { paths, type MemoryTab } from '@/config/paths';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

vi.mock('sonner', () => ({
  toast: Object.assign(vi.fn(), {
    error: vi.fn(),
    info: vi.fn(),
    success: vi.fn(),
  }),
}));

/** 变化通知的长轮询挂上之后再在外面改东西。 */
const listening = (backend: FakeBackend) =>
  waitFor(() => expect(backend.pollsWaiting).toBe(1));

function openTab(backend: FakeBackend, tab: MemoryTab) {
  return renderWithProviders(<MemoryView tab={tab} />, {
    route: paths.memory.getHref(tab),
    shell: createTestShell(backend),
  });
}

/** 一条记忆的页，外加一个离开它的链接。 */
function openTopic(backend: FakeBackend, name: string) {
  return renderWithProviders(
    <Routes>
      <Route
        path={paths.memory.topicPath}
        element={
          <>
            <MemoryTopicView name={name} />
            <Link to={paths.memory.getHref()}>去列表</Link>
          </>
        }
      />
      <Route path={paths.memory.tabPath} element={<p>列表页</p>} />
    </Routes>,
    { route: paths.memory.getTopicHref(name), shell: createTestShell(backend) },
  );
}

describe('memory list', () => {
  it('groups topics by type with a one-line explanation, and filters by text', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({
      name: 'commit-prefix',
      type: 'feedback',
      description: '提交信息用中文',
    });
    backend.memory.seed({
      name: 'owner-role',
      type: 'user',
      description: '后端工程师',
    });
    const user = userEvent.setup();
    openTab(backend, 'topics');
    const feedback = await screen.findByRole('region', { name: '你的纠正' });
    expect(
      within(feedback).getByText('你纠正过 Ello 的地方，每次都会带上。'),
    ).toBeInTheDocument();
    expect(within(feedback).getByText('提交信息用中文')).toBeInTheDocument();
    expect(screen.getByRole('region', { name: '关于你' })).toBeInTheDocument();
    expect(
      within(feedback).getByRole('link', { name: /commit-prefix/ }),
    ).toHaveAttribute('href', paths.memory.getTopicHref('commit-prefix'));

    await user.type(screen.getByRole('searchbox'), '后端');
    expect(screen.queryByText('commit-prefix')).not.toBeInTheDocument();
    expect(screen.getByText('owner-role')).toBeInTheDocument();
    await user.clear(screen.getByRole('searchbox'));
    await user.type(screen.getByRole('searchbox'), '不存在的词');
    expect(screen.getByText(/没有名字或描述里带「不存在的词」/)).toBeVisible();
  });

  it('lists unreadable files separately with their error', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role' });
    backend.memory.setProblems([
      { file: 'broken.md', message: 'missing required field', revision: 'r' },
    ]);
    openTab(backend, 'topics');
    const problems = await screen.findByRole('region', {
      name: '读不出来的文件',
    });
    expect(within(problems).getByText('broken.md')).toBeInTheDocument();
    expect(
      within(problems).getByText('missing required field'),
    ).toBeInTheDocument();
  });

  it('shows how memory comes about when empty', async () => {
    openTab(new FakeBackend(), 'topics');
    expect(await screen.findByText('Ello 还没有记住什么')).toBeInTheDocument();
    expect(screen.getByText(/会自己记下来/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '新建记忆' })).toBeVisible();
  });

  it('shows the error with a retry', async () => {
    const backend = new FakeBackend();
    backend.failNext((request) => request.path === '/v1/memory', {
      status: 500,
      code: 'A0001',
    });
    const user = userEvent.setup();
    openTab(backend, 'topics');
    expect(await screen.findByRole('alert')).toHaveTextContent('读取记忆失败');
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByText('Ello 还没有记住什么')).toBeVisible();
  });

  it('follows changes made elsewhere', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'first-one' });
    openTab(backend, 'topics');
    await screen.findByText('first-one');
    await listening(backend);
    backend.memory.seed({ name: 'late-one', description: '后来加的' });
    expect(await screen.findByText('后来加的')).toBeInTheDocument();
  });
});

describe('one memory', () => {
  it('renders the body as Markdown', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '## 小标题\n\n正文' });
    openTopic(backend, 'owner-role');
    expect(
      await screen.findByRole('heading', { name: '小标题' }),
    ).toBeInTheDocument();
  });

  it('edits and saves with the revision', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '旧正文' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    const body = screen.getByLabelText('正文');
    await user.clear(body);
    await user.type(body, '新正文');
    await user.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() =>
      expect(backend.memory.topic('owner-role')?.body).toBe('新正文'),
    );
    expect(await screen.findByRole('button', { name: '编辑' })).toBeVisible();
  });

  it('on a conflict keeps what the owner wrote and shows the latest', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '旧正文' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    const body = screen.getByLabelText('正文');
    await user.clear(body);
    await user.type(body, '主人写的');
    backend.memory.edit('owner-role', { body: 'Ello 刚改的' });
    const alert = await screen.findByRole('alert', {
      name: '这条记忆刚被改过',
    });
    expect(within(alert).getByText('Ello 刚改的')).toBeInTheDocument();
    expect(screen.getByLabelText('正文')).toHaveValue('主人写的');
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled();
    // 外壳上的内容没被动过。
    expect(backend.memory.topic('owner-role')?.body).toBe('Ello 刚改的');

    await user.click(screen.getByRole('button', { name: '用我的覆盖' }));
    await waitFor(() =>
      expect(backend.memory.topic('owner-role')?.body).toBe('主人写的'),
    );
  });

  it('on a conflict the owner can discard their edits', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '旧正文' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    await user.type(screen.getByLabelText('正文'), '多写一点');
    backend.memory.edit('owner-role', { body: 'Ello 刚改的' });
    await screen.findByRole('alert', { name: '这条记忆刚被改过' });
    await user.click(screen.getByRole('button', { name: '放弃我的修改' }));
    expect(await screen.findByText('Ello 刚改的')).toBeInTheDocument();
    expect(backend.memory.topic('owner-role')?.body).toBe('Ello 刚改的');
  });

  it('when saving races the change notice, shows the conflict without losing text', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '旧正文' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    const body = screen.getByLabelText('正文');
    await user.clear(body);
    await user.type(body, '主人写的');
    // 变化通知还没到就点保存：外壳返回 409，界面换成冲突提示。
    backend.memory.edit('owner-role', { body: '别处改的' }, false);
    await user.click(screen.getByRole('button', { name: '保存' }));
    await screen.findByRole('alert', { name: '这条记忆刚被改过' });
    expect(screen.getByLabelText('正文')).toHaveValue('主人写的');
    expect(backend.memory.topic('owner-role')?.body).toBe('别处改的');
  });

  it('auto-adopts the latest version when the owner has not changed anything', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '旧正文' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    backend.memory.edit('owner-role', { body: '别处改的' });
    await waitFor(() =>
      expect(screen.getByLabelText('正文')).toHaveValue('别处改的'),
    );
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('tells the owner when the memory is deleted while editing', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role', body: '旧正文' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    await user.type(screen.getByLabelText('正文'), '多写一点');
    await listening(backend);
    backend.memory.remove('owner-role');
    const alert = await screen.findByRole('alert', {
      name: '这条记忆刚被改过',
    });
    expect(alert).toHaveTextContent('这条记忆刚被删掉了');
    expect(screen.getByLabelText('正文')).toHaveValue('旧正文多写一点');
  });

  it('shows B2303 in plain language and keeps the text', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role' });
    backend.failNext(
      (request) => request.method === 'PUT' && request.path.includes('memory'),
      { status: 400, code: 'B2303' },
    );
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    await user.type(screen.getByLabelText('正文'), '追加');
    await user.click(screen.getByRole('button', { name: '保存' }));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      '描述要是一行，正文不能是空的',
    );
    expect(screen.getByLabelText('正文')).toHaveValue('owner-role 的正文追加');
  });

  it('asks before leaving with unsaved changes', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: '编辑' }));
    await user.type(screen.getByLabelText('正文'), '追加');
    await user.click(screen.getByRole('link', { name: '去列表' }));
    expect(await screen.findByText('有修改还没保存')).toBeVisible();
    await user.click(screen.getByRole('button', { name: '先不了' }));
    expect(screen.getByLabelText('正文')).toHaveValue('owner-role 的正文追加');
    await user.click(screen.getByRole('link', { name: '去列表' }));
    await user.click(
      await screen.findByRole('button', { name: '离开，不保存' }),
    );
    expect(await screen.findByText('列表页')).toBeVisible();
  });

  it('deletes after confirming, with the revision', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'owner-role' });
    const user = userEvent.setup();
    openTopic(backend, 'owner-role');
    await user.click(await screen.findByRole('button', { name: /删除/ }));
    expect(backend.memory.topic('owner-role')).toBeDefined();
    const dialog = await screen.findByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: '删除' }));
    expect(await screen.findByText('列表页')).toBeVisible();
    expect(backend.memory.topic('owner-role')).toBeUndefined();
  });

  it('says so when the memory does not exist', async () => {
    openTopic(new FakeBackend(), 'nothing-here');
    expect(await screen.findByText(/没有找到这条记忆/)).toBeVisible();
  });
});

describe('new memory', () => {
  const open = (backend: FakeBackend) =>
    renderWithProviders(
      <Routes>
        <Route path={paths.memory.newPath} element={<NewTopicView />} />
        <Route path={paths.memory.topicPath} element={<p>已跳到这条记忆</p>} />
      </Routes>,
      { route: paths.memory.getNewHref(), shell: createTestShell(backend) },
    );

  it('blocks the reserved name before sending anything', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    open(backend);
    await user.type(await screen.findByLabelText('名字'), 'memory');
    expect(screen.getByText(/「memory」是记忆索引的保留名/)).toBeVisible();
    await user.type(screen.getByLabelText('描述'), '描述');
    await user.type(screen.getByLabelText('正文'), '正文');
    await user.click(screen.getByRole('button', { name: '创建' }));
    expect(backend.requests.some((request) => request.method === 'PUT')).toBe(
      false,
    );
  });

  it('creates a memory and opens it', async () => {
    const backend = new FakeBackend();
    const user = userEvent.setup();
    open(backend);
    await user.type(await screen.findByLabelText('名字'), 'commit-prefix');
    await user.type(screen.getByLabelText('描述'), '提交前缀');
    await user.type(screen.getByLabelText('正文'), '用中文');
    await user.click(screen.getByRole('button', { name: '创建' }));
    expect(await screen.findByText('已跳到这条记忆')).toBeVisible();
    expect(backend.memory.topic('commit-prefix')).toMatchObject({
      description: '提交前缀',
      body: '用中文',
    });
  });

  it('says the name is taken instead of overwriting', async () => {
    const backend = new FakeBackend();
    backend.memory.seed({ name: 'commit-prefix', body: '已有的' });
    const user = userEvent.setup();
    open(backend);
    await user.type(await screen.findByLabelText('名字'), 'commit-prefix');
    await user.type(screen.getByLabelText('描述'), '提交前缀');
    await user.type(screen.getByLabelText('正文'), '新的');
    await user.click(screen.getByRole('button', { name: '创建' }));
    expect(await screen.findByText(/已经有一条叫这个名字的记忆/)).toBeVisible();
    expect(backend.memory.topic('commit-prefix')?.body).toBe('已有的');
  });

  it('explains B2304 when memory is full', async () => {
    const backend = new FakeBackend();
    backend.memory.maxTopics = 0;
    const user = userEvent.setup();
    open(backend);
    await user.type(await screen.findByLabelText('名字'), 'one-more');
    await user.type(screen.getByLabelText('描述'), '描述');
    await user.type(screen.getByLabelText('正文'), '正文');
    await user.click(screen.getByRole('button', { name: '创建' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('记忆已经满了');
  });
});
