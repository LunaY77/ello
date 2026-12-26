import { describe, expect, it } from 'vitest';

import { parseDeckInlineMarkdown, parseDeckMarkdown } from './deck-markdown';
import {
  clearDeckDraft,
  createEmptyDeckDraft,
  createLockedDeckQueue,
  DEFAULT_VISIBLE_ACTIVITY_COUNT,
  formatDeckStatusLabel,
  getDeckQueueProgress,
  getDeckStackDepth,
  getNextDeckItemId,
  hasUnsavedDeckDraft,
  isDeckOpenable,
  isDeckQueueActionable,
  makeDeckDraftKey,
  readDeckDraft,
  reconcileDeckQueue,
  resolveAnchoredTranscriptMessageIds,
  sliceDeckActivities,
  sortNeedsYouByWaitOrder,
  stripLeadingAtPrefix,
  toBotItemIconStatus,
  writeDeckDraft,
  type DeckItem,
  type DeckTranscriptMessage,
} from './deck-types';

function makeItem(id: string, overrides: Partial<DeckItem> = {}): DeckItem {
  return {
    id,
    title: `Task ${id}`,
    status: 'needs_you',
    waitStartedAt: 1_000,
    bot: { id: `bot-${id}`, name: `Bot ${id}` },
    activities: [],
    ...overrides,
  };
}

describe('Approvals/Deck pure queue, draft, and anchor logic', () => {
  it('excludes command approvals from both Deck queue and direct opening', () => {
    const cmdApproval = makeItem('cmd-1', {
      kind: 'command_approval',
      status: 'needs_you',
      waitStartedAt: 100,
    });
    const workItem = makeItem('wi-1', {
      kind: 'work_item',
      status: 'needs_you',
      waitStartedAt: 500,
    });

    expect(isDeckQueueActionable(cmdApproval)).toBe(false);
    expect(isDeckOpenable(cmdApproval)).toBe(false);
    expect(isDeckQueueActionable(workItem)).toBe(true);
    expect(isDeckOpenable(workItem)).toBe(true);

    const queue = createLockedDeckQueue([cmdApproval, workItem], 'cmd-1');
    expect(queue.lockedOrder).toEqual(['wi-1']);
    expect(queue.currentItemId).toBe('wi-1');
  });

  it('locks cross-Bot queue order by longest wait on open and appends newcomers strictly to tail', () => {
    const oldest = makeItem('a', { waitStartedAt: 1_000 });
    const middle = makeItem('b', { waitStartedAt: 2_000 });
    const newest = makeItem('c', { waitStartedAt: 3_000 });

    const initial = createLockedDeckQueue([newest, oldest, middle]);
    expect(initial.lockedOrder).toEqual(['a', 'b', 'c']);
    expect(initial.currentItemId).toBe('a');

    // Even if an existing item's waitStartedAt mutates OR a newcomer has an earlier timestamp,
    // locked items keep their order and newcomers append to the tail.
    const urgentNewcomer = makeItem('d', { waitStartedAt: 500 });
    const mutatedC = makeItem('c', { waitStartedAt: 100 });
    const cmdApproval = makeItem('cmd-x', {
      kind: 'command_approval',
      waitStartedAt: 10,
    });

    const reconciled = reconcileDeckQueue(initial, [
      urgentNewcomer,
      mutatedC,
      middle,
      oldest,
      cmdApproval,
    ]);
    expect(reconciled.lockedOrder).toEqual(['a', 'b', 'c', 'd']);
    expect(reconciled.currentItemId).toBe('a');
  });

  it('skips closed/cancelled non-current items while keeping current item visible after answering', () => {
    const a = makeItem('a', { waitStartedAt: 1_000 });
    const b = makeItem('b', { waitStartedAt: 2_000 });
    const c = makeItem('c', { waitStartedAt: 3_000 });

    const queue = createLockedDeckQueue([a, b, c]);
    // User answers 'a' (transitions to in_progress) while 'b' is cancelled elsewhere
    const latest = [
      makeItem('a', { status: 'in_progress', waitStartedAt: 1_000 }),
      makeItem('b', { status: 'cancelled', waitStartedAt: 2_000 }),
      c,
    ];
    const answeredQueue = { ...queue, answeredIds: ['a'] };

    const reconciled = reconcileDeckQueue(answeredQueue, latest);
    expect(reconciled.lockedOrder).toEqual(['a', 'c']);
    expect(reconciled.currentItemId).toBe('a');
    expect(getNextDeckItemId(answeredQueue, latest)).toBe('c');

    const progress = getDeckQueueProgress(answeredQueue, latest);
    expect(progress.remainingOthersCount).toBe(1);
    expect(progress.remainingTotalCount).toBe(1);
  });

  it('supports opening a non-needs_you item while preserving locked needs_you queue behind it', () => {
    const active = makeItem('review-1', { status: 'in_progress' });
    const wait1 = makeItem('n-1', { waitStartedAt: 100 });
    const wait2 = makeItem('n-2', { waitStartedAt: 200 });

    const queue = createLockedDeckQueue([wait2, active, wait1], 'review-1');
    expect(queue.currentItemId).toBe('review-1');
    expect(queue.lockedOrder).toEqual(['review-1', 'n-1', 'n-2']);
    expect(getNextDeckItemId(queue, [wait2, active, wait1])).toBe('n-1');
  });

  it('wraps around cleanly when skipping items and returns null once all are resolved', () => {
    const a = makeItem('a', { waitStartedAt: 100 });
    const b = makeItem('b', { waitStartedAt: 200 });
    const c = makeItem('c', { waitStartedAt: 300 });
    const all = [a, b, c];

    let queue = createLockedDeckQueue(all);
    expect(getNextDeckItemId(queue, all)).toBe('b');

    // Skip to b, then c, then wrap back to a
    queue = { ...queue, currentItemId: 'b', skippedIds: ['a'] };
    expect(getNextDeckItemId(queue, all)).toBe('c');

    queue = { ...queue, currentItemId: 'c', skippedIds: ['a', 'b'] };
    expect(getNextDeckItemId(queue, all)).toBe('a');

    // Answer all three -> next is null
    const finished = { ...queue, answeredIds: ['a', 'b', 'c'] };
    expect(getNextDeckItemId(finished, all)).toBeNull();
  });

  it('computes stack depth accurately (0 for <=1, 1 for 2, 2 for >=3)', () => {
    expect(getDeckStackDepth(0)).toBe(0);
    expect(getDeckStackDepth(1)).toBe(0);
    expect(getDeckStackDepth(2)).toBe(1);
    expect(getDeckStackDepth(3)).toBe(2);
    expect(getDeckStackDepth(9)).toBe(2);
  });

  it('isolates drafts strictly by item:<id> key without cross-item bleed', () => {
    expect(makeDeckDraftKey('abc')).toBe('item:abc');
    expect(hasUnsavedDeckDraft(createEmptyDeckDraft())).toBe(false);

    let store = writeDeckDraft({}, 'item-1', {
      text: 'Draft for one',
      selectedOptionIds: ['opt-a'],
    });
    store = writeDeckDraft(store, 'item-2', {
      mode: 'note',
      followUpText: 'Follow up for two',
    });

    const d1 = readDeckDraft(store, 'item-1');
    const d2 = readDeckDraft(store, 'item-2');
    const d3 = readDeckDraft(store, 'item-3');

    expect(d1.text).toBe('Draft for one');
    expect(d1.followUpText).toBe('');
    expect(d2.mode).toBe('note');
    expect(d2.text).toBe('');
    expect(d2.followUpText).toBe('Follow up for two');
    expect(hasUnsavedDeckDraft(d1)).toBe(true);
    expect(hasUnsavedDeckDraft(d2)).toBe(true);
    expect(hasUnsavedDeckDraft(d3)).toBe(false);

    store = clearDeckDraft(store, 'item-1');
    expect(hasUnsavedDeckDraft(readDeckDraft(store, 'item-1'))).toBe(false);
    expect(readDeckDraft(store, 'item-2').followUpText).toBe(
      'Follow up for two',
    );

    // Prototype property names must never leak or pollute Object.prototype
    const specialIds = ['__proto__', 'toString', 'constructor'];
    let protoSafeStore: Record<
      string,
      ReturnType<typeof createEmptyDeckDraft>
    > = {};
    for (const specialId of specialIds) {
      expect(
        hasUnsavedDeckDraft(readDeckDraft(protoSafeStore, specialId)),
      ).toBe(false);
      protoSafeStore = writeDeckDraft(protoSafeStore, specialId, {
        text: `draft-${specialId}`,
      });
      expect(readDeckDraft(protoSafeStore, specialId).text).toBe(
        `draft-${specialId}`,
      );
      protoSafeStore = clearDeckDraft(protoSafeStore, specialId);
      expect(
        hasUnsavedDeckDraft(readDeckDraft(protoSafeStore, specialId)),
      ).toBe(false);
    }
    expect(({} as Record<string, unknown>)['item:__proto__']).toBeUndefined();
  });

  it('resolves anchored transcript message IDs including same-run assistant reply and rejects unreachable anchors', () => {
    const messages: DeckTranscriptMessage[] = [
      { id: 'm1', nodeId: 'n1', seq: 1, role: 'user', content: 'hi' },
      {
        id: 'm2',
        nodeId: 'n2',
        seq: 2,
        runId: 'run-1',
        role: 'assistant',
        content: 'earlier reply',
      },
      {
        id: 'm3',
        nodeId: 'n3',
        seq: 4,
        runId: 'run-2',
        role: 'assistant',
        content: 'target assistant reply',
      },
      {
        id: 'm4',
        nodeId: 'n4',
        seq: 5,
        runId: 'run-2',
        role: 'needs_you_anchor',
        content: 'asked question',
      },
    ];

    // Needs-you anchor with runId highlights both the anchor strip and nearest preceding assistant reply in same run
    expect(
      resolveAnchoredTranscriptMessageIds(messages, {
        sessionId: 's1',
        nodeId: 'n4',
        seq: 5,
        runId: 'run-2',
        reachable: true,
      }),
    ).toEqual(['m4', 'm3']);

    // Activity node omitted from condensed excerpt still anchors nearest assistant reply in same runId
    expect(
      resolveAnchoredTranscriptMessageIds(messages.slice(0, 3), {
        sessionId: 's1',
        nodeId: 'n-omitted',
        seq: 6,
        runId: 'run-2',
        reachable: true,
      }),
    ).toEqual(['m3']);

    // User message anchor highlights only the user message itself
    expect(
      resolveAnchoredTranscriptMessageIds(messages, {
        sessionId: 's1',
        nodeId: 'n1',
        seq: 1,
        reachable: true,
      }),
    ).toEqual(['m1']);

    // Retracted (reachable: false) never anchors any message
    expect(
      resolveAnchoredTranscriptMessageIds(messages, {
        sessionId: 's1',
        nodeId: 'n3',
        seq: 4,
        runId: 'run-2',
        reachable: false,
      }),
    ).toEqual([]);
  });

  it('strips accidental leading @ prefixes and formats bilingual statuses cleanly', () => {
    expect(stripLeadingAtPrefix('@主控')).toBe('主控');
    expect(stripLeadingAtPrefix('@@backend-dev')).toBe('backend-dev');
    expect(stripLeadingAtPrefix('  前端  ')).toBe('前端');

    expect(toBotItemIconStatus('cancelled')).toBe('canceled');
    expect(toBotItemIconStatus('needs_you')).toBe('needs_you');

    expect(formatDeckStatusLabel('needs_you', 'zh-CN')).toBe('等你处理');
    expect(formatDeckStatusLabel('needs_you', 'en')).toBe('Needs you');
    expect(formatDeckStatusLabel('in_progress', 'zh-CN')).toBe('进行中');
    expect(formatDeckStatusLabel('in_progress', 'en')).toBe('In progress');
    expect(formatDeckStatusLabel('waiting', 'en')).toBe('Waiting');
    expect(formatDeckStatusLabel('done', 'en')).toBe('Done');
    expect(formatDeckStatusLabel('cancelled', 'en')).toBe('Cancelled');

    // sortNeedsYouByWaitOrder keeps stable tie-break order
    const tie1 = makeItem('t1', { waitStartedAt: 500 });
    const tie2 = makeItem('t2', { waitStartedAt: 500 });
    expect(sortNeedsYouByWaitOrder([tie1, tie2]).map((i) => i.id)).toEqual([
      't1',
      't2',
    ]);
  });

  it('slices long activity timelines to latest 4 by default and expands cleanly without data loss', () => {
    expect(DEFAULT_VISIBLE_ACTIVITY_COUNT).toBe(4);

    // 0, 1, 4 items -> never collapsible
    expect(sliceDeckActivities([], false)).toEqual({
      visibleActivities: [],
      hiddenCount: 0,
      isCollapsible: false,
    });
    const four = ['a1', 'a2', 'a3', 'a4'];
    expect(sliceDeckActivities(four, false)).toEqual({
      visibleActivities: four,
      hiddenCount: 0,
      isCollapsible: false,
    });

    // 5 items -> hides earliest 1, shows latest 4
    const five = ['a1', 'a2', 'a3', 'a4', 'a5'];
    expect(sliceDeckActivities(five, false)).toEqual({
      visibleActivities: ['a2', 'a3', 'a4', 'a5'],
      hiddenCount: 1,
      isCollapsible: true,
    });

    // 50 items collapsed vs expanded
    const fifty = Array.from({ length: 50 }, (_, idx) => `act-${idx + 1}`);
    const collapsed = sliceDeckActivities(fifty, false);
    expect(collapsed.isCollapsible).toBe(true);
    expect(collapsed.hiddenCount).toBe(46);
    expect(collapsed.visibleActivities).toEqual([
      'act-47',
      'act-48',
      'act-49',
      'act-50',
    ]);

    const expanded = sliceDeckActivities(fifty, true);
    expect(expanded.isCollapsible).toBe(true);
    expect(expanded.hiddenCount).toBe(0);
    expect(expanded.visibleActivities).toHaveLength(50);
    expect(expanded.visibleActivities[0]).toBe('act-1');
    expect(expanded.visibleActivities[49]).toBe('act-50');

    // Non-positive or NaN maxVisible clamps safely
    expect(sliceDeckActivities(five, false, 0).visibleActivities).toEqual([
      'a5',
    ]);
    expect(
      sliceDeckActivities(five, false, Number.NaN).visibleActivities,
    ).toEqual(['a2', 'a3', 'a4', 'a5']);
  });

  it('parses safe Deck Markdown AST across headings, tags, plain pipes, tables, fences, lists, quotes, and inline spans with zero dropped lines', () => {
    // 1. Headings #..#### (including C# suffix) vs #tag / non-heading lines
    const headingAndTags = [
      '# Level 1',
      '## Level 2',
      '### Level 3 C#',
      '#### Level 4 Detail',
      '#tag-release and ##not-a-heading',
      '####### seven hashes stays paragraph',
      '###   ',
    ].join('\n');
    const headingBlocks = parseDeckMarkdown(headingAndTags);
    expect(headingBlocks).toEqual([
      {
        type: 'heading',
        level: 1,
        inlines: [{ type: 'text', value: 'Level 1' }],
      },
      {
        type: 'heading',
        level: 2,
        inlines: [{ type: 'text', value: 'Level 2' }],
      },
      {
        type: 'heading',
        level: 3,
        inlines: [{ type: 'text', value: 'Level 3 C#' }],
      },
      {
        type: 'heading',
        level: 4,
        inlines: [{ type: 'text', value: 'Level 4 Detail' }],
      },
      {
        type: 'paragraph',
        lines: [
          [{ type: 'text', value: '#tag-release and ##not-a-heading' }],
          [{ type: 'text', value: '####### seven hashes stays paragraph' }],
          [{ type: 'text', value: '###   ' }],
        ],
      },
    ]);

    // 2. Non-table plain '|' lines stay in paragraph and are NEVER silently dropped
    const plainPipes = [
      'Run `go test ./...` | grep FAIL',
      '| standalone pipe text without separator |',
      'status: ok | pending',
    ].join('\n');
    const plainPipeBlocks = parseDeckMarkdown(plainPipes);
    expect(plainPipeBlocks).toHaveLength(1);
    expect(plainPipeBlocks[0]?.type).toBe('paragraph');
    if (plainPipeBlocks[0]?.type === 'paragraph') {
      expect(plainPipeBlocks[0].lines).toHaveLength(3);
    }

    // 3. Valid GFM table with alignments, escaped pipes, inline code pipes, and uneven row lengths
    const tableMd = [
      '| Name | Alignment | Notes |',
      '| :--- | :---: | ---: |',
      '| **Go** | `a | b` | escaped \\| pipe |',
      '| Short | only-two |',
      '| Extra | col2 | col3 | col4 |',
      'Paragraph immediately after table',
    ].join('\n');
    const tableBlocks = parseDeckMarkdown(tableMd);
    expect(tableBlocks).toHaveLength(2);
    const table = tableBlocks[0];
    expect(table?.type).toBe('table');
    if (table?.type === 'table') {
      expect(table.alignments).toEqual(['left', 'center', 'right']);
      expect(table.headers).toHaveLength(3);
      expect(table.rows).toHaveLength(3);
      // Row 0 keeps inline code with `|` and unescapes `\|`
      expect(table.rows[0]?.[0]).toEqual([
        { type: 'strong', children: [{ type: 'text', value: 'Go' }] },
      ]);
      expect(table.rows[0]?.[1]).toEqual([{ type: 'code', value: 'a | b' }]);
      expect(table.rows[0]?.[2]).toEqual([
        { type: 'text', value: 'escaped | pipe' },
      ]);
      // Row 1 pads missing trailing cell cleanly
      expect(table.rows[1]?.[2]).toEqual([]);
      // Row 2 merges overflow cell into last column without dropping content
      expect(table.rows[2]?.[2]).toEqual([
        { type: 'text', value: 'col3 | col4' },
      ]);
    }
    expect(tableBlocks[1]).toEqual({
      type: 'paragraph',
      lines: [[{ type: 'text', value: 'Paragraph immediately after table' }]],
    });

    // 4. Closed & unclosed fenced code blocks (zero dropped lines on unclosed EOF fence)
    const fencesMd = [
      '```go',
      'fmt.Println("ok")',
      '```',
      '',
      '```ts',
      'const unclosed = true;',
      'export default unclosed;',
    ].join('\n');
    expect(parseDeckMarkdown(fencesMd)).toEqual([
      { type: 'code', lang: 'go', code: 'fmt.Println("ok")' },
      {
        type: 'code',
        lang: 'ts',
        code: 'const unclosed = true;\nexport default unclosed;',
      },
    ]);

    // 5. Blockquotes + unordered & ordered lists split cleanly
    const listsAndQuotes = [
      '> First **quoted** line',
      '> Second `quoted` line',
      '- Bullet one',
      '  wrapped continuation',
      '- Bullet two',
      '1. Step one',
      '2) Step two',
    ].join('\n');
    expect(parseDeckMarkdown(listsAndQuotes)).toEqual([
      {
        type: 'blockquote',
        lines: [
          [
            { type: 'text', value: 'First ' },
            { type: 'strong', children: [{ type: 'text', value: 'quoted' }] },
            { type: 'text', value: ' line' },
          ],
          [
            { type: 'text', value: 'Second ' },
            { type: 'code', value: 'quoted' },
            { type: 'text', value: ' line' },
          ],
        ],
      },
      {
        type: 'list',
        ordered: false,
        items: [
          [{ type: 'text', value: 'Bullet one wrapped continuation' }],
          [{ type: 'text', value: 'Bullet two' }],
        ],
      },
      {
        type: 'list',
        ordered: true,
        items: [
          [{ type: 'text', value: 'Step one' }],
          [{ type: 'text', value: 'Step two' }],
        ],
      },
    ]);

    // 6. Inline parser edge cases: code takes precedence over bold; unclosed delimiters stay literal
    expect(
      parseDeckInlineMarkdown(
        '**bold** and `**literal**` and **unclosed and `tick and <script>x</script>',
      ),
    ).toEqual([
      { type: 'strong', children: [{ type: 'text', value: 'bold' }] },
      { type: 'text', value: ' and ' },
      { type: 'code', value: '**literal**' },
      {
        type: 'text',
        value: ' and **unclosed and `tick and <script>x</script>',
      },
    ]);
  });

  it('guarantees linear O(N) heading parsing, safe empty/nested inline delimiters, and strict table body boundaries (P1-1/2/3)', () => {
    // P1-1: 50k trailing spaces on an ATX heading must complete in linear time (zero regex ReDoS)
    const hugeTrailingSpaces = `# Benchmark${' '.repeat(50_000)}`;
    const hugeClosedHashes = `## Heading${' '.repeat(50_000)}###   `;
    const start = performance.now();
    const res1 = parseDeckMarkdown(hugeTrailingSpaces);
    const res2 = parseDeckMarkdown(hugeClosedHashes);
    const elapsedMs = performance.now() - start;

    expect(res1).toEqual([
      {
        type: 'heading',
        level: 1,
        inlines: [{ type: 'text', value: 'Benchmark' }],
      },
    ]);
    expect(res2).toEqual([
      {
        type: 'heading',
        level: 2,
        inlines: [{ type: 'text', value: 'Heading' }],
      },
    ]);
    expect(elapsedMs).toBeLessThan(200);

    // P1-2a: Empty delimiters (`` and ****) must be consumed as whole pairs without inverting later spans
    expect(parseDeckInlineMarkdown('`` hello `code`')).toEqual([
      { type: 'text', value: '`` hello ' },
      { type: 'code', value: 'code' },
    ]);
    expect(parseDeckInlineMarkdown('**** hello **bold**')).toEqual([
      { type: 'text', value: '**** hello ' },
      { type: 'strong', children: [{ type: 'text', value: 'bold' }] },
    ]);

    // P1-2b: Inline code inside bold (including `**` inside backticks) keeps code precedence & renders cleanly
    expect(parseDeckInlineMarkdown('**run `go test` now**')).toEqual([
      {
        type: 'strong',
        children: [
          { type: 'text', value: 'run ' },
          { type: 'code', value: 'go test' },
          { type: 'text', value: ' now' },
        ],
      },
    ]);
    expect(parseDeckInlineMarkdown('**foo `a ** b` bar**')).toEqual([
      {
        type: 'strong',
        children: [
          { type: 'text', value: 'foo ' },
          { type: 'code', value: 'a ** b' },
          { type: 'text', value: ' bar' },
        ],
      },
    ]);
    expect(parseDeckInlineMarkdown('**unclosed `ok` tail')).toEqual([
      { type: 'text', value: '**unclosed ' },
      { type: 'code', value: 'ok' },
      { type: 'text', value: ' tail' },
    ]);

    // P1-2 linear safety on adversarial repeated unclosed delimiters
    const advStart = performance.now();
    parseDeckInlineMarkdown('** a ` '.repeat(2_000));
    expect(performance.now() - advStart).toBeLessThan(200);

    // P1-3: Table body loop stops at piped unordered/ordered lists and adjacent second tables
    const tableBoundaryMd = [
      '| Col A | Col B |',
      '| --- | --- |',
      '| r1 | r2 |',
      '- run `go test` | grep FAIL',
      '1. verify a | b',
      '| T2 H1 | T2 H2 |',
      '| :--- | ---: |',
      '| x | y |',
      '| T3 H1 | T3 H2 |',
      '| --- | --- |',
      '| m | n |',
    ].join('\n');

    const blocks = parseDeckMarkdown(tableBoundaryMd);
    expect(blocks.map((b) => b.type)).toEqual([
      'table',
      'list',
      'list',
      'table',
      'table',
    ]);
    if (blocks[0]?.type === 'table') {
      expect(blocks[0].rows).toHaveLength(1);
    }
    if (blocks[1]?.type === 'list') {
      expect(blocks[1].ordered).toBe(false);
      expect(blocks[1].items).toHaveLength(1);
    }
    if (blocks[2]?.type === 'list') {
      expect(blocks[2].ordered).toBe(true);
      expect(blocks[2].items).toHaveLength(1);
    }
    if (blocks[3]?.type === 'table') {
      expect(blocks[3].rows).toHaveLength(1);
    }
    if (blocks[4]?.type === 'table') {
      expect(blocks[4].rows).toHaveLength(1);
    }
  });
});
