import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';
import { fn } from 'storybook/test';

import { Composer } from './Composer';

import type { ComposerSegment } from '@/lib/composer';
import { draftKey, getComposerDraftsActions } from '@/store/composer-drafts';
import { getPrefsActions } from '@/store/prefs';

/** 低对比中性构图 SVG Data URI（base64 编码，Light/Dark 均无纯白刺眼块且零硬编码字面量）。 */
const NEUTRAL_DIAGRAM_DATA_URL =
  'data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSI1NiIgaGVpZ2h0PSI1NiIgdmlld0JveD0iMCAwIDU2IDU2Ij48cmVjdCB3aWR0aD0iNTYiIGhlaWdodD0iNTYiIGZpbGw9InJnYmEoMTI4LDEyOCwxMjgsMC4xNCkiLz48cmVjdCB4PSI4IiB5PSIxMCIgd2lkdGg9IjQwIiBoZWlnaHQ9IjE0IiByeD0iMyIgZmlsbD0icmdiYSgxMjgsMTI4LDEyOCwwLjI4KSIvPjxyZWN0IHg9IjgiIHk9IjMwIiB3aWR0aD0iMTgiIGhlaWdodD0iMTYiIHJ4PSIzIiBmaWxsPSJyZ2JhKDEyOCwxMjgsMTI4LDAuMjIpIi8+PHJlY3QgeD0iMzAiIHk9IjMwIiB3aWR0aD0iMTgiIGhlaWdodD0iMTYiIHJ4PSIzIiBmaWxsPSJyZ2JhKDEyOCwxMjgsMTI4LDAuMjIpIi8+PC9zdmc+';

const MIXED_IMAGE_SEGMENTS: readonly ComposerSegment[] = [
  { type: 'text', text: '对比 ' },
  { type: 'image_ref', index: 1, attachment_id: 'story-img-1' },
  { type: 'text', text: ' 与 ' },
  { type: 'image_ref', index: 2, attachment_id: 'story-img-2' },
  { type: 'text', text: ' 以及失效引用 ' },
  { type: 'image_ref', index: 0, attachment_id: 'story-img-missing' },
];

const meta = {
  title: 'Session/Composer',
  component: Composer,
  args: {
    sessionId: 's-demo',
    history: ['把 notes.md 里本周的待办整理成清单'],
    onSubmit: fn(),
    onStop: fn(),
  },
  decorators: [
    (Story) => <div className="w-[740px] max-w-full pt-12">{Story()}</div>,
  ],
} satisfies Meta<typeof Composer>;

export default meta;
type Story = StoryObj<typeof meta>;

/** Default（充实态）：多 `@bot`、`@file`、`$` Skill、`/` 命令内联保序混排，无顶部悬浮 Bot 栏。 */
export const Default: Story = {
  args: {
    sessionId: 's-default',
    initialSegments: [
      { type: 'slash_command', command: '/plan', source: 'builtin' },
      { type: 'text', text: ' Ask ' },
      { type: 'bot_mention', bot_id: 'dev-lead', name: 'dev-lead' },
      { type: 'text', text: ' to audit ' },
      {
        type: 'file_mention',
        path: 'python/ello/agents/permissions.py',
        label: 'permissions.py',
      },
      { type: 'text', text: ' with ' },
      {
        type: 'skill_ref',
        skill_id: 'code-review',
        name: 'code-review',
        source: 'project',
      },
      { type: 'text', text: ' then ' },
      {
        type: 'bot_mention',
        bot_id: 'qa-watch',
        name: 'qa-watch',
        session_id: 's-auth',
        session_title: 'wt-auth',
      },
      { type: 'text', text: ' run tests' },
    ],
  },
};

/** Empty（空态）：展示 `@`/`$`/`/` 三触发器轻量占位提示与四级权限条。 */
export const Empty: Story = {
  args: {
    sessionId: 's-empty',
  },
};

/** Loading / Streaming（运行中）：空输入展示红色 Stop，带行内待发队列条与 ⌘↩ 反转提示。 */
export const LoadingStreaming: Story = {
  args: {
    sessionId: 's-running',
    running: true,
    initialQueuedItems: [
      {
        id: 'q-1',
        segments: [
          { type: 'bot_mention', bot_id: 'qa-watch', name: 'qa-watch' },
          { type: 'text', text: ' 顺便补齐边界单测并复核权限回退' },
        ],
        plainText: '@qa-watch 顺便补齐边界单测并复核权限回退',
        attachments: [],
        deliveryMode: 'queue',
        createdAt: 1764580000000,
      },
    ],
  },
};

/** Streaming Steer（运行中输入态）：键入内容后主按钮平滑变形为钴蓝 Steer（↱）。 */
export const StreamingSteer: Story = {
  args: {
    sessionId: 's-steer',
    running: true,
    initialSegments: [
      { type: 'text', text: '优先处理权限校验边界并保留 ' },
      {
        type: 'file_mention',
        path: 'python/ello/agents/__init__.py',
        label: '__init__.py',
      },
    ],
  },
};

/** Error（异常态）：附件超限错误提示与用户草稿保留（绝不清空用户输入）。 */
export const ErrorState: Story = {
  args: {
    sessionId: 's-error',
    initialSegments: [
      { type: 'text', text: '请帮我分析这张架构图里的权限流转路径' },
    ],
    initialError: '图片超过 10 MB 限制，请压缩后再上传。',
  },
};

/** Overflow / Edge（窄视口边界态）：模拟 1024×720 窄列 + 超长中英混排与多个原子块 + 外部引用条。 */
export const OverflowEdge: Story = {
  args: {
    sessionId: 's-overflow',
    initialSegments: [
      {
        type: 'slash_command',
        command: '/security-review',
        source: 'provider',
      },
      { type: 'text', text: ' 请 ' },
      { type: 'bot_mention', bot_id: 'dev-lead', name: 'dev-lead' },
      { type: 'text', text: ' 与 ' },
      { type: 'bot_mention', bot_id: 'researcher', name: 'researcher' },
      { type: 'text', text: ' 协同检查超长标识符 ' },
      {
        type: 'file_mention',
        path: 'python/ello/agents/very_long_permission_analyzer_implementation.py',
        label: 'very_long_permission_analyzer_implementation.py',
      },
      { type: 'text', text: ' 并参考 ' },
      {
        type: 'chat_mention',
        session_id: 's-acl',
        bot_id: 'dev-lead',
        title: 'AgentCatalog 权限边界审查与兼容性复盘长标题',
      },
      { type: 'text', text: ' 应用 ' },
      {
        type: 'skill_ref',
        skill_id: 'interface-design',
        name: 'interface-design',
        source: 'personal',
      },
      {
        type: 'text',
        text: ' 验证 internationalization-and-narrow-viewport-resilience-without-clipping。',
      },
    ],
  },
  decorators: [
    (Story) => {
      useEffect(() => {
        const key = draftKey('s-overflow');
        getComposerDraftsActions().addComposerChip(key, {
          id: 'file:init',
          type: 'file',
          label: '__init__.py#L14-20',
        });
        return () => {
          getComposerDraftsActions().clearComposerChips(key);
        };
      }, []);
      return <div className="w-[460px] max-w-full pt-12">{Story()}</div>;
    },
  ],
};

/** WorstCase · 320px 窄容器（C13 容器查询四档 + 底部工作目录条防挤爆 + Model/Send 永不收起）。 */
export const Narrow320pxWorstCase: Story = {
  args: {
    sessionId: 's-narrow-320',
    running: true,
    initialSegments: [
      {
        type: 'text',
        text: '验证 320px 窄屏分屏下底部工作目录条与 Steer/Stop 防挤爆',
      },
    ],
  },
  decorators: [
    (Story) => <div className="w-[320px] max-w-full pt-12">{Story()}</div>,
  ],
};

/** WorstCase · 多图与普通文件混排 + 失效 Image (missing) 芯片发送阻断态（C14）。 */
export const MixedImagesAndMissingRef: Story = {
  args: {
    sessionId: 's-mixed-images',
    initialSegments: MIXED_IMAGE_SEGMENTS,
    initialError: '存在失效图片引用，请点击重新绑定或移除后再发送',
  },
  decorators: [
    (Story) => {
      useEffect(() => {
        const key = draftKey('s-mixed-images');
        getComposerDraftsActions().setDraft(key, {
          text: '对比 [Image #1] 与 [Image #2] 以及失效引用 [Image]',
          segments: MIXED_IMAGE_SEGMENTS,
          attachments: [
            {
              id: 'story-img-1',
              kind: 'image',
              name: 'architecture-v1.png',
              mediaType: 'image/png',
              url: NEUTRAL_DIAGRAM_DATA_URL,
              bytes: 24_000,
            },
            {
              id: 'story-file-1',
              kind: 'file',
              name: 'permissions-audit-report-2026.md',
              mediaType: 'text/markdown',
              url: 'data:text/plain;base64,aGVsbG8=',
              bytes: 8_200,
            },
            {
              id: 'story-img-2',
              kind: 'image',
              name: 'architecture-v2.png',
              mediaType: 'image/png',
              url: NEUTRAL_DIAGRAM_DATA_URL,
              bytes: 31_500,
            },
          ],
        });
        return () => {
          getComposerDraftsActions().clearDraft(key);
        };
      }, []);
      return <div className="w-[640px] max-w-full pt-12">{Story()}</div>;
    },
  ],
};

/** WorstCase · cmd-enter 防误发模式 + /Users/foo/bar 路径静默无误弹（C13/C15）。 */
export const CmdEnterAndPathSilent: Story = {
  args: {
    sessionId: 's-cmd-enter',
    initialSegments: [
      {
        type: 'text',
        text: '检查 /Users/foo/bar/src/index.ts 与 $100 $PATH 环境变量',
      },
    ],
  },
  decorators: [
    (Story) => {
      useEffect(() => {
        getPrefsActions().setSendKeyMode('cmd-enter');
        return () => {
          getPrefsActions().setSendKeyMode('enter');
        };
      }, []);
      return <div className="w-[640px] max-w-full pt-12">{Story()}</div>;
    },
  ],
};

/** 诚实排队与打断（supportsLiveSteer=false，如 Antigravity：移除假插队切换，暴露打断并立即发送与置顶优先）。 */
export const HonestQueueNonLiveSteer: Story = {
  args: {
    sessionId: 's-agy-honest-queue',
    running: true,
    supportsLiveSteerOverride: false,
    initialQueuedItems: [
      {
        id: 'q-honest-1',
        segments: [{ type: 'text', text: '补跑全量 Storybook 与无障碍巡检' }],
        plainText: '补跑全量 Storybook 与无障碍巡检',
        attachments: [],
        deliveryMode: 'queue',
        createdAt: 1,
      },
      {
        id: 'q-honest-2',
        segments: [{ type: 'text', text: '优先排查 Electron 40 下载拦截归属' }],
        plainText: '优先排查 Electron 40 下载拦截归属',
        attachments: [],
        deliveryMode: 'queue',
        createdAt: 2,
      },
    ],
  },
  decorators: [
    (Story) => <div className="w-[640px] max-w-full pt-12">{Story()}</div>,
  ],
};
