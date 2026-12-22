import { describe, expect, it } from 'vitest';

import { boundaryText, childStatusText, doneText } from './delegation';

const CJK_RE = /[\u4e00-\u9fff]/;

describe('delegation bilingual helpers', () => {
  it('localizes doneText across statuses and empty agent fallback in zh-CN and en', () => {
    expect(doneText('coder', 'completed', 'zh-CN')).toBe('coder 已完成');
    expect(doneText('coder', 'failed', 'zh-CN')).toBe('coder 执行失败');
    expect(doneText('coder', 'cancelled', 'zh-CN')).toBe('coder 已停止');
    expect(doneText('coder', 'interrupted', 'zh-CN')).toBe('coder 被打断了');
    expect(doneText('', 'other', 'zh-CN')).toBe('子任务 结束了');

    expect(doneText('coder', 'completed', 'en')).toBe('coder completed');
    expect(doneText('coder', 'failed', 'en')).toBe('coder failed');
    expect(doneText('coder', 'cancelled', 'en')).toBe('coder stopped');
    expect(doneText('coder', 'interrupted', 'en')).toBe(
      'coder was interrupted',
    );
    expect(doneText('', 'other', 'en')).toBe('Subtask finished');

    for (const status of [
      'completed',
      'failed',
      'cancelled',
      'interrupted',
      'other',
    ]) {
      expect(doneText('', status, 'en')).not.toMatch(CJK_RE);
    }
  });

  it('localizes boundaryText and childStatusText in zh-CN and en', () => {
    expect(boundaryText('workspace', 'zh-CN')).toBe('只在工作目录内');
    expect(boundaryText('full', 'zh-CN')).toBe('不限目录');
    expect(boundaryText('workspace', 'en')).toBe('Workspace only');
    expect(boundaryText('full', 'en')).toBe('Full access');
    expect(boundaryText('custom-scope', 'en')).toBe('custom-scope');

    expect(childStatusText('waiting_for_user', 'zh-CN')).toBe('等待确认');
    expect(childStatusText('waiting_for_user', 'en')).toBe('Needs you');
  });
});
