import { act, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import type { SessionActivityStep } from '../../model/step-types';

import {
  SessionActivityRunGroup,
  SessionActivityStreamRow,
} from './SessionActivityRow';

import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function makeActivity(
  overrides: Partial<SessionActivityStep> = {},
): SessionActivityStep {
  return {
    kind: 'session.activity',
    key: 'r:1',
    turn: false,
    activityId: 'act_1',
    domain: 'work_item',
    verb: 'item_updated',
    entityId: 'wi_1',
    state: 'waiting',
    subjectLabel: '交付 Issue #357 七大交互模块',
    summary: '等待前端评审',
    targetKind: 'work_item',
    targetId: 'wi_1',
    callId: null,
    detailBody: null,
    at: '2026-12-20T14:20:00Z',
    ...overrides,
  };
}

describe('SessionActivityRow & SessionActivityRunGroup', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders a single activity directly as a frameless row with localized verbs in zh-CN and en', () => {
    const single = makeActivity({
      domain: 'mail',
      verb: 'asked',
      subjectLabel: 'reviewer',
      summary: '核对 PR #357 视觉规范',
      targetKind: 'session',
      targetId: 'ses_rev_1',
    });
    renderWithProviders(<SessionActivityRunGroup steps={[single]} />, {
      connection: null,
    });

    expect(screen.queryByTestId('session-activity-updates-group')).toBeNull();
    const row = screen.getByTestId('session-activity-row');
    expect(row).toHaveTextContent('询问了');
    expect(row).toHaveTextContent('reviewer');
    expect(row.textContent).not.toContain('@reviewer');
    expect(row).toHaveTextContent('核对 PR #357 视觉规范');

    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(row).toHaveTextContent('Asked');
  });

  it('folds >= 2 consecutive activities into "N updates" by default and expands with left rail', async () => {
    const user = userEvent.setup();
    const steps: SessionActivityStep[] = [
      makeActivity({
        key: 'r:10',
        activityId: 'act_10',
        domain: 'swarm',
        verb: 'spawned',
        state: 'running',
        subjectLabel: 'backend-dev',
        summary: '实现 GitHub Policy API',
        targetKind: 'session',
        targetId: 'ses_be',
      }),
      makeActivity({
        key: 'r:11',
        activityId: 'act_11',
        domain: 'watch',
        verb: 'watch_armed',
        subjectLabel: 'LunaY77/ello#357',
        summary: '监听 CI 与评审',
        targetKind: 'url',
        targetId: 'https://github.com/LunaY77/ello/pull/357',
      }),
      makeActivity({
        key: 'r:12',
        activityId: 'act_12',
        domain: 'work_item',
        verb: 'item_updated',
        state: 'waiting',
        subjectLabel: 'MacBook Pro 真机实证',
        summary: '',
        targetKind: 'work_item',
        targetId: 'wi_mac',
      }),
    ];

    renderWithProviders(<SessionActivityRunGroup steps={steps} />, {
      connection: null,
    });

    const toggle = screen.getByTestId('activity-updates-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveTextContent('3 条进展');
    expect(toggle).toHaveTextContent('MacBook Pro 真机实证 · 等待中');

    await user.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    const list = screen.getByTestId('activity-updates-rail');
    expect(list.className).toContain('border-l');
    expect(screen.getAllByTestId('session-activity-row')).toHaveLength(3);
    expect(list).toHaveTextContent('派发了');
    expect(list).toHaveTextContent('backend-dev');
    expect(list).toHaveTextContent('监听中 ·');
    expect(list).toHaveTextContent('LunaY77/ello#357');

    // 切换英文 locale 时应展示 "3 updates" 与英文动词
    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(screen.getByTestId('activity-updates-toggle')).toHaveTextContent(
      '3 updates',
    );
    expect(list).toHaveTextContent('Spawned');
    expect(list).toHaveTextContent('Watching ·');
  });

  it('renders work_item status variants cleanly and localizes handed/watch_over verbs', () => {
    const view1 = renderWithProviders(
      <SessionActivityStreamRow
        step={makeActivity({ state: 'planned', subjectLabel: '下周排期任务' })}
      />,
      { connection: null },
    );
    expect(screen.getByTestId('session-activity-row')).toHaveTextContent(
      /下周排期任务.*已规划/,
    );
    view1.unmount();

    const view2 = renderWithProviders(
      <SessionActivityStreamRow
        step={makeActivity({
          domain: 'mail',
          verb: 'handed',
          subjectLabel: 'developer-mac',
          summary: '接手前端修复',
          targetKind: 'session',
          targetId: 'ses_dev',
        })}
      />,
      { connection: null },
    );
    expect(screen.getByTestId('session-activity-row')).toHaveTextContent(
      /转交给.*developer-mac.*接手前端修复/,
    );
    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(screen.getByTestId('session-activity-row')).toHaveTextContent(
      /Handed to.*developer-mac/,
    );
    view2.unmount();
  });

  it('omits empty or redundant watch-pr summaries so Watching / Cancelled rows never duplicate PR labels', () => {
    const view1 = renderWithProviders(
      <SessionActivityStreamRow
        step={makeActivity({
          domain: 'watch',
          verb: 'watch_armed',
          state: 'running',
          subjectLabel: 'PR LunaY77/ello#241',
          summary: '',
          targetKind: 'url',
          targetId: 'https://github.com/LunaY77/ello/pull/241',
        })}
      />,
      { connection: null },
    );
    const row = screen.getByTestId('session-activity-row');
    expect(row).toHaveTextContent('监听中 ·');
    expect(row).toHaveTextContent('PR LunaY77/ello#241');
    expect(screen.queryByTestId('activity-summary')).toBeNull();
    view1.unmount();

    // Redundant historical summary ("Watching PR LunaY77/ello#241") must also be suppressed.
    const view2 = renderWithProviders(
      <SessionActivityStreamRow
        step={makeActivity({
          domain: 'watch',
          verb: 'watch_armed',
          state: 'running',
          subjectLabel: 'PR LunaY77/ello#241',
          summary: 'Watching PR LunaY77/ello#241',
          targetKind: 'url',
          targetId: 'https://github.com/LunaY77/ello/pull/241',
        })}
      />,
      { connection: null },
    );
    expect(screen.queryByTestId('activity-summary')).toBeNull();
    view2.unmount();

    // Redundant watch_cancelled summary ("Watch cancelled") must also be suppressed.
    const view3 = renderWithProviders(
      <SessionActivityStreamRow
        step={makeActivity({
          domain: 'watch',
          verb: 'watch_cancelled',
          state: 'cancelled',
          subjectLabel: 'PR LunaY77/ello#241',
          summary: 'Watch cancelled',
          targetKind: 'url',
          targetId: 'https://github.com/LunaY77/ello/pull/241',
        })}
      />,
      { connection: null },
    );
    expect(screen.getByTestId('session-activity-row')).toHaveTextContent(
      /已取消监听 ·.*PR LunaY77\/ello#241/,
    );
    expect(screen.queryByTestId('activity-summary')).toBeNull();
    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(screen.getByTestId('session-activity-row')).toHaveTextContent(
      /Cancelled ·.*PR LunaY77\/ello#241/,
    );
    view3.unmount();

    // Meaningful non-redundant watch_over summary still renders cleanly.
    getPrefsActions().setLocale('zh-CN');
    renderWithProviders(
      <SessionActivityStreamRow
        step={makeActivity({
          domain: 'watch',
          verb: 'watch_over',
          state: 'done',
          subjectLabel: 'PR LunaY77/ello#241',
          summary: 'All checks passed',
          targetKind: 'url',
          targetId: 'https://github.com/LunaY77/ello/pull/241',
        })}
      />,
      { connection: null },
    );
    expect(screen.getByTestId('session-activity-row')).toHaveTextContent(
      '等待结束 ·',
    );
    expect(screen.getByTestId('activity-summary')).toHaveTextContent(
      '· All checks passed',
    );
  });

  it('renders commented work_item activity cleanly without mislabeling as In progress and folds into N updates', () => {
    const commentedStep = makeActivity({
      key: 'r:20',
      activityId: 'act_20',
      domain: 'work_item',
      verb: 'commented',
      state: 'in_progress',
      subjectLabel: '全栈契约升级',
      summary: '补充了 L1 实测结果',
      targetKind: 'work_item',
      targetId: 'wi_20',
    });

    const zhView = renderWithProviders(
      <SessionActivityStreamRow step={commentedStep} />,
      { connection: null },
    );
    const zhRow = screen.getByTestId('session-activity-row');
    expect(zhRow).toHaveTextContent('评论了');
    expect(zhRow).toHaveTextContent('全栈契约升级');
    expect(zhRow).toHaveTextContent('补充了 L1 实测结果');
    expect(zhRow.textContent).not.toContain('进行中');
    zhView.unmount();

    getPrefsActions().setLocale('en');
    const enView = renderWithProviders(
      <SessionActivityStreamRow step={commentedStep} />,
      { connection: null },
    );
    const enRow = screen.getByTestId('session-activity-row');
    expect(enRow).toHaveTextContent('Commented on');
    expect(enRow.textContent).not.toContain('In progress');
    enView.unmount();

    // Folds automatically into "N updates" when adjacent to another activity.
    getPrefsActions().setLocale('zh-CN');
    renderWithProviders(
      <SessionActivityRunGroup
        steps={[
          makeActivity({
            key: 'r:19',
            activityId: 'act_19',
            verb: 'item_updated',
            state: 'in_progress',
            subjectLabel: '全栈契约升级',
          }),
          commentedStep,
        ]}
      />,
      { connection: null },
    );
    const toggle = screen.getByTestId('activity-updates-toggle');
    expect(toggle).toHaveTextContent('2 条进展');
    expect(toggle).toHaveTextContent('评论了 全栈契约升级');
    expect(toggle.textContent).not.toContain('进行中');
  });
});
