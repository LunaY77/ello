import { afterEach, describe, expect, it } from 'vitest';

import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from './overlays';

const appSources = import.meta.glob<string>(
  [
    '/src/**/*.{ts,tsx}',
    '!/src/**/*.test.{ts,tsx}',
    '!/src/**/*.stories.{ts,tsx}',
    '!/src/testing/**',
  ],
  {
    eager: true,
    query: '?raw',
    import: 'default',
  },
);

const ELLO_CUSTOM_EVENT_DISPATCH_RE =
  /dispatchEvent\(\s*new\s+(?:Custom)?Event\(\s*['"]ello:/;

describe('store/overlays typed command requests and zero ello:* DOM event bus guard', () => {
  afterEach(() => {
    resetOverlaysState();
  });

  it('increments typed request sequences for closeActiveTab, focusComposer, and openWorktreePicker and resets cleanly', () => {
    const actions = getOverlaysActions();
    expect(getOverlaysState().closeActiveTabRequestSeq).toBe(0);
    expect(getOverlaysState().focusComposerRequestSeq).toBe(0);
    expect(getOverlaysState().openWorktreePickerRequestSeq).toBe(0);

    actions.requestCloseActiveTab();
    actions.requestCloseActiveTab();
    actions.requestFocusComposer();
    actions.requestOpenWorktreePicker();

    expect(getOverlaysState().closeActiveTabRequestSeq).toBe(2);
    expect(getOverlaysState().focusComposerRequestSeq).toBe(1);
    expect(getOverlaysState().openWorktreePickerRequestSeq).toBe(1);

    resetOverlaysState();

    expect(getOverlaysState().closeActiveTabRequestSeq).toBe(0);
    expect(getOverlaysState().focusComposerRequestSeq).toBe(0);
    expect(getOverlaysState().openWorktreePickerRequestSeq).toBe(0);
    expect(getOverlaysState().browserNavRequest).toBeNull();
  });

  it('has zero residual window.dispatchEvent("ello:*") calls across production app sources', () => {
    const entries = Object.entries(appSources);
    expect(entries.length).toBeGreaterThan(0);

    const violations: string[] = [];
    for (const [filePath, source] of entries) {
      if (ELLO_CUSTOM_EVENT_DISPATCH_RE.test(source)) {
        violations.push(filePath);
      }
    }

    expect(
      violations,
      violations.length > 0
        ? `Residual ello:* CustomEvent dispatch found in:\n${violations.join('\n')}`
        : undefined,
    ).toEqual([]);
  });
});
