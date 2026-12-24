import { describe, expect, it } from 'vitest';

import {
  formatSessionActivitySummary,
  formatSessionActivityVerb,
  formatWatchSubject,
  formatWorkItemStateLabel,
} from './session-activity';

describe('session-activity formatter', () => {
  it('localizes canonical Go work_item creation and transition metadata into Chinese and English', () => {
    const createdMeta = {
      domain: 'work_item',
      verb: 'item_updated',
      entity_id: 'wi_uat_1',
      state: 'planned',
      subject_label: '[UAT 专项] 长会话默认落底',
      summary: 'Created (Planned)',
    };

    expect(
      formatSessionActivitySummary(
        createdMeta,
        '[UAT 专项] 长会话默认落底: Created (Planned)',
        'zh-CN',
      ),
    ).toBe('[UAT 专项] 长会话默认落底 · 已创建（已规划）');
    expect(
      formatSessionActivitySummary(
        createdMeta,
        '[UAT 专项] 长会话默认落底: Created (Planned)',
        'en',
      ),
    ).toBe('[UAT 专项] 长会话默认落底 · Created (Planned)');

    const transitionMeta = {
      domain: 'work_item',
      verb: 'item_updated',
      entity_id: 'wi_uat_1',
      state: 'in_progress',
      subject_label: '[UAT 专项] 长会话默认落底',
      summary: 'Planned -> In progress',
    };
    expect(formatSessionActivitySummary(transitionMeta, '', 'zh-CN')).toBe(
      '[UAT 专项] 长会话默认落底 · 已规划 → 进行中',
    );
    expect(formatSessionActivitySummary(transitionMeta, '', 'en')).toBe(
      '[UAT 专项] 长会话默认落底 · Planned → In progress',
    );

    const waitingNoteMeta = {
      domain: 'work_item',
      verb: 'item_updated',
      state: 'waiting',
      subject_label: '发布验证',
      summary: 'Waiting: 等待 CI 通过',
    };
    expect(formatSessionActivitySummary(waitingNoteMeta, '', 'zh-CN')).toBe(
      '发布验证 · 等待中：等待 CI 通过',
    );
    expect(formatSessionActivitySummary(waitingNoteMeta, '', 'en')).toBe(
      '发布验证 · Waiting: 等待 CI 通过',
    );
  });

  it('supports structured kind/action/from_status/to_status metadata fields', () => {
    expect(
      formatSessionActivitySummary(
        {
          kind: 'work_item',
          action: 'created',
          to_status: 'planned',
          subject_label: '构建脚本',
        },
        'fallback',
        'zh-CN',
      ),
    ).toBe('构建脚本 · 已创建（已规划）');

    expect(
      formatSessionActivitySummary(
        {
          kind: 'work_item',
          action: 'status_changed',
          from_status: 'in_progress',
          to_status: 'done',
          subject_label: '构建脚本',
        },
        'fallback',
        'zh-CN',
      ),
    ).toBe('构建脚本 · 进行中 → 已完成');
  });

  it('localizes mail, handoff, swarm, comment, and watch activity verbs without @ prefixes or duplicate PR labels', () => {
    expect(
      formatSessionActivitySummary(
        {
          domain: 'mail',
          verb: 'asked',
          subject_label: '@reviewer',
          summary: '请核对视觉规范',
        },
        '',
        'zh-CN',
      ),
    ).toBe('询问了 reviewer · 请核对视觉规范');

    expect(
      formatSessionActivitySummary(
        {
          domain: 'mail',
          verb: 'handed',
          subject_label: '@developer-mac',
          summary: '交付车道 E',
        },
        '',
        'zh-CN',
      ),
    ).toBe('转交给 developer-mac · 交付车道 E');

    expect(
      formatSessionActivitySummary(
        {
          domain: 'swarm',
          verb: 'spawned',
          subject_label: 'worker-1',
          summary: '跑全量单测',
        },
        '',
        'zh-CN',
      ),
    ).toBe('派发了 worker-1 · 跑全量单测');

    expect(
      formatSessionActivitySummary(
        {
          domain: 'watch',
          verb: 'watch_armed',
          subject_label: 'LunaY77/ello#436',
          summary: 'Watching PR LunaY77/ello#436',
        },
        '',
        'zh-CN',
      ),
    ).toBe('监听中 · PR LunaY77/ello#436');

    expect(
      formatSessionActivitySummary(
        {
          domain: 'watch',
          verb: 'watch_cancelled',
          subject_label: 'PR LunaY77/ello#436',
          summary: 'Watch cancelled',
        },
        '',
        'zh-CN',
      ),
    ).toBe('已取消监听 · PR LunaY77/ello#436');

    expect(
      formatSessionActivitySummary(
        {
          domain: 'work_item',
          verb: 'commented',
          subject_label: '全栈契约',
          summary: '补充了实测日志',
        },
        '',
        'en',
      ),
    ).toBe('Commented on 全栈契约 · 补充了实测日志');
  });

  it('falls back cleanly when metadata is missing and formats state/verb helpers directly', () => {
    expect(formatSessionActivitySummary(null, '  raw notice  ', 'zh-CN')).toBe(
      'raw notice',
    );
    expect(formatWorkItemStateLabel('needs_you', 'zh-CN')).toBe('待你处理');
    expect(formatWorkItemStateLabel('cancelled', 'en')).toBe('Cancelled');
    expect(formatSessionActivityVerb('watch_over', 'zh-CN')).toBe('等待结束 ·');
    expect(formatSessionActivityVerb('watch_over', 'en')).toBe('Wait over ·');
    expect(formatWatchSubject('LunaY77/ello#10')).toBe('PR LunaY77/ello#10');
  });
});
