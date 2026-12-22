import { describe, expect, it } from 'vitest';

import {
  countPanes,
  DEFAULT_SPLIT_RATIO,
  findGroupByTab,
  isSingleSessionOnly,
  listGroups,
} from './workbench-layout';
import {
  createEmptyPersistedWorkbenchSpacesV3,
  migrateWorkbenchV2ToV3,
  WORKBENCH_V3_STORAGE_KEY,
} from './workbench-migration';

describe('workbench-migration (v2 -> v3 pure migration)', () => {
  it('1. migrates an empty object {} cleanly to an empty v3 snapshot', () => {
    expect(WORKBENCH_V3_STORAGE_KEY).toBe('ello.workbench.spaces.v3');

    const res = migrateWorkbenchV2ToV3({});
    expect(res).toEqual({
      ok: true,
      data: createEmptyPersistedWorkbenchSpacesV3(),
      warnings: [],
    });
    expect(res.data.version).toBe(3);

    const fromJson = migrateWorkbenchV2ToV3('{}');
    expect(fromJson).toEqual({
      ok: true,
      data: createEmptyPersistedWorkbenchSpacesV3(),
      warnings: [],
    });
  });

  it('2. never throws on corrupted JSON or malformed structures and returns ok: false with empty v3 fallback', () => {
    const hostileObject = Object.defineProperty({}, 'version', {
      enumerable: true,
      get() {
        throw new Error('boom');
      },
    });

    const malformedInputs: unknown[] = [
      '{broken json,,,',
      '   ',
      null,
      undefined,
      42,
      true,
      ['not', 'an', 'object'],
      { version: 99, spacesByKey: {} },
      { version: 2, spacesByKey: 'not-a-record' },
      { foo: 'bar', baz: 123 },
      {
        version: 2,
        spacesByKey: {
          'bot:broken': { primary: 'invalid-pane' },
        },
      },
      hostileObject,
    ];

    for (const input of malformedInputs) {
      const result = migrateWorkbenchV2ToV3(input, { broken: 'sess_home' });
      expect(result.ok).toBe(false);
      if (!result.ok) {
        expect(result.reason.length).toBeGreaterThan(0);
        expect(result.data).toEqual(createEmptyPersistedWorkbenchSpacesV3());
      }
    }
  });

  it('3. migrates 25+ overflowing v2 tabs, strips transient tabs, deduplicates, and distributes per session', () => {
    // 真实重度 v2 空间：左栏 29 个条目（含 home/draft/launcher 瞬态标签、重复标签、多会话、带/不带 sessionId 的工具）+ 右栏 5 个条目
    const primaryTabs: Record<string, unknown>[] = [
      {
        id: 'home:bot_heavy',
        kind: 'home',
        pinned: true,
        title: 'Home',
        botId: 'bot_heavy',
      },
      {
        id: 'draft:bot_heavy:1',
        kind: 'draft',
        title: '未发草稿',
        botId: 'bot_heavy',
      },
      {
        id: 'launcher:primary',
        kind: 'launcher',
        title: 'New Tab',
        botId: 'bot_heavy',
        returnTabId: 'session:s_3',
      },
    ];

    // 10 个真实会话标签（s_1..s_10）
    for (let i = 1; i <= 10; i += 1) {
      primaryTabs.push({
        id: `session:s_${i}`,
        kind: 'session',
        title: `Session ${i}`,
        botId: 'bot_heavy',
        sessionId: `s_${i}`,
      });
    }

    // 15 个工具标签（10 个带显式 sessionId，5 个无 sessionId 归当前会话 s_3），并故意掺入 1 个重复 ID
    for (let i = 1; i <= 10; i += 1) {
      primaryTabs.push({
        id: `file:src/mod-${i}.ts`,
        kind: 'file',
        title: `mod-${i}.ts`,
        botId: 'bot_heavy',
        sessionId: `s_${i}`,
        filePath: `src/mod-${i}.ts`,
        viewMode: 'source',
      });
    }
    for (let i = 1; i <= 5; i += 1) {
      primaryTabs.push({
        id: `term:unscoped_${i}`,
        kind: 'terminal',
        title: `zsh ${i}`,
        botId: 'bot_heavy',
        terminalId: `unscoped_${i}`,
        hasActiveProcess: true,
      });
    }
    // 故意重复一次已存在的工具标签，校验去重
    primaryTabs.push({
      id: 'file:src/mod-1.ts',
      kind: 'file',
      title: 'duplicate mod-1.ts',
      botId: 'bot_heavy',
      sessionId: 's_1',
      filePath: 'src/mod-1.ts',
    });

    const v2Overflow = {
      version: 2,
      activeSpaceKey: 'bot:bot_heavy',
      lastBotSpaceKey: 'bot:bot_heavy',
      inspectorTab: 'chats',
      spacesByKey: {
        'group:legacy_drop': {
          primary: { tabs: [], activeTabId: '' },
          secondary: null,
          splitRatio: 0.5,
          focusedPane: 'primary',
        },
        'bot:bot_heavy': {
          primary: {
            tabs: primaryTabs,
            activeTabId: 'session:s_3',
          },
          secondary: {
            tabs: [
              {
                id: 'launcher:secondary',
                kind: 'launcher',
                title: 'New Tab',
                botId: 'bot_heavy',
              },
              {
                id: 'browser:docs',
                kind: 'browser',
                title: 'Docs',
                botId: 'bot_heavy',
                browserTabId: 'btab_docs',
                url: 'https://example.com/docs',
              },
              {
                id: 'term:s5_runner',
                kind: 'terminal',
                title: 's5 runner',
                botId: 'bot_heavy',
                sessionId: 's_5',
                terminalId: 'term_s5',
              },
              // 故意与 primary 重复，primary 应胜出
              {
                id: 'file:src/mod-2.ts',
                kind: 'file',
                title: 'dup in sec',
                botId: 'bot_heavy',
                sessionId: 's_2',
              },
            ],
            activeTabId: 'browser:docs',
          },
          splitRatio: 0.56,
          focusedPane: 'primary',
        },
      },
    };

    const result = migrateWorkbenchV2ToV3(v2Overflow, {
      bot_heavy: 'sess_home_heavy',
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    expect(result.data.activeSpaceKey).toBe('bot:bot_heavy');
    expect(result.data.inspectorTab).toBe('chats');
    expect(Object.keys(result.data.spacesByKey)).toEqual(['bot:bot_heavy']);

    const space = result.data.spacesByKey['bot:bot_heavy'];
    expect(space).toBeDefined();
    if (!space) return;

    // primary.activeTabId 是 session:s_3 -> 当前会话为 s_3
    expect(space.activeSessionId).toBe('s_3');

    // 瞬态标签 home / draft / launcher 绝不出现在 tabsById 或任何布局树中
    expect(space.tabsById['home:bot_heavy']).toBeUndefined();
    expect(space.tabsById['draft:bot_heavy:1']).toBeUndefined();
    expect(space.tabsById['launcher:primary']).toBeUndefined();
    expect(space.tabsById['launcher:secondary']).toBeUndefined();
    // 瞬态运行时字段已剥离
    expect(space.tabsById['term:unscoped_1']?.hasActiveProcess).toBeUndefined();

    // 所有 10 个会话均有独立布局树
    for (let i = 1; i <= 10; i += 1) {
      const sid = `s_${i}`;
      const layout = space.layoutsBySessionId[sid];
      expect(layout).toBeDefined();
      if (!layout) continue;
      expect(findGroupByTab(layout, `session:${sid}`)).not.toBeNull();
      expect(findGroupByTab(layout, `file:src/mod-${i}.ts`)).not.toBeNull();
    }

    // 5 个无 sessionId 工具归当前会话 s_3，且右栏无 sessionId 的 browser:docs 留在 s_3 右侧并保留 0.56 比例
    const s3Layout = space.layoutsBySessionId.s_3;
    expect(s3Layout).toBeDefined();
    if (s3Layout && s3Layout.type === 'split') {
      expect(s3Layout.dir).toBe('row');
      expect(s3Layout.ratio).toBe(0.56);
      for (let i = 1; i <= 5; i += 1) {
        expect(findGroupByTab(s3Layout.a, `term:unscoped_${i}`)).not.toBeNull();
      }
      expect(findGroupByTab(s3Layout.b, 'browser:docs')).not.toBeNull();
    }

    // s_5 的右栏终端归 s_5 右侧并保留 0.56 比例
    const s5Layout = space.layoutsBySessionId.s_5;
    expect(s5Layout?.type).toBe('split');
    if (s5Layout && s5Layout.type === 'split') {
      expect(s5Layout.ratio).toBe(0.56);
      expect(findGroupByTab(s5Layout.b, 'term:s5_runner')).not.toBeNull();
    }

    // 丢弃旧 group:* 与去重均产生可观测告警
    expect(result.warnings.length).toBeGreaterThanOrEqual(3);
  });

  it('4. places fork tabs beside forkTab.sourceSessionId or falls back beside active session', () => {
    const v2WithForks = {
      version: 2,
      activeSpaceKey: 'bot:bot_research',
      lastBotSpaceKey: 'bot:bot_research',
      inspectorTab: 'memory',
      spacesByKey: {
        'bot:bot_research': {
          primary: {
            tabs: [
              {
                id: 'home:bot_research',
                kind: 'home',
                pinned: true,
                title: 'Home',
                botId: 'bot_research',
              },
              {
                id: 'session:s_origin',
                kind: 'session',
                title: 'Origin Thread',
                botId: 'bot_research',
                sessionId: 's_origin',
              },
              {
                id: 'session:s_active',
                kind: 'session',
                title: 'Current Thread',
                botId: 'bot_research',
                sessionId: 's_active',
              },
            ],
            activeTabId: 'session:s_active',
          },
          secondary: {
            tabs: [
              {
                id: 'fork:s_origin:side_1',
                kind: 'fork',
                title: '旁问：竞态分析',
                botId: 'bot_research',
                forkTab: {
                  id: 'fork:s_origin:side_1',
                  kind: 'fork',
                  sourceSessionId: 's_origin',
                  sourceSeq: 18,
                  sourceNodeId: 'node_42',
                  sideSessionId: 'sess_side_1',
                  botId: 'bot_research',
                  title: '旁问：竞态分析',
                  excerpt: '为什么 WriterDB 设为单连接？',
                },
              },
              {
                id: 'fork:orphan_side',
                kind: 'fork',
                title: '旁问：缺省来源',
                botId: 'bot_research',
                forkTab: {
                  id: 'fork:orphan_side',
                  kind: 'fork',
                  sideSessionId: 'sess_side_2',
                  title: '旁问：缺省来源',
                },
              },
            ],
            activeTabId: 'fork:s_origin:side_1',
          },
          splitRatio: 0.58,
          focusedPane: 'secondary',
        },
      },
    };

    const result = migrateWorkbenchV2ToV3(v2WithForks, {
      bot_research: 'sess_home_research',
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    const space = result.data.spacesByKey['bot:bot_research'];
    expect(space).toBeDefined();
    if (!space) return;

    expect(space.activeSessionId).toBe('s_active');

    // 带 sourceSessionId 的旁问回到 s_origin 右侧，并完整保留 forkTab 元数据
    const originLayout = space.layoutsBySessionId.s_origin;
    expect(originLayout?.type).toBe('split');
    if (originLayout && originLayout.type === 'split') {
      expect(originLayout.dir).toBe('row');
      expect(originLayout.ratio).toBe(0.58);
      expect(findGroupByTab(originLayout.a, 'session:s_origin')).not.toBeNull();
      expect(
        findGroupByTab(originLayout.b, 'fork:s_origin:side_1'),
      ).not.toBeNull();
    }
    expect(space.tabsById['fork:s_origin:side_1']?.forkTab).toEqual({
      id: 'fork:s_origin:side_1',
      kind: 'fork',
      sourceSessionId: 's_origin',
      sourceSeq: 18,
      sourceNodeId: 'node_42',
      sideSessionId: 'sess_side_1',
      botId: 'bot_research',
      title: '旁问：竞态分析',
      excerpt: '为什么 WriterDB 设为单连接？',
    });

    // 缺少 sourceSessionId 的旁问落回当前激活会话 s_active 右侧
    const activeLayout = space.layoutsBySessionId.s_active;
    expect(activeLayout?.type).toBe('split');
    if (activeLayout && activeLayout.type === 'split') {
      expect(activeLayout.dir).toBe('row');
      expect(activeLayout.ratio).toBe(0.58);
      expect(findGroupByTab(activeLayout.a, 'session:s_active')).not.toBeNull();
      expect(findGroupByTab(activeLayout.b, 'fork:orphan_side')).not.toBeNull();
    }
  });

  it('5. preserves stage leases, tool metadata, right-pane splitRatio, and focus state', () => {
    const v2StageSplit = {
      version: 2,
      activeSpaceKey: 'bot:bot_dev',
      lastBotSpaceKey: 'bot:bot_dev',
      inspectorTab: 'settings',
      spacesByKey: {
        'bot:bot_dev': {
          primary: {
            tabs: [
              {
                id: 'home:bot_dev',
                kind: 'home',
                pinned: true,
                title: 'developer',
                botId: 'bot_dev',
              },
              {
                id: 'file:src/server.go',
                kind: 'file',
                title: 'server.go',
                botId: 'bot_dev',
                filePath: 'src/server.go',
                viewMode: 'diff',
                revealLine: 128,
                leaseId: 'lease_stage_run_9',
                worktreeId: 'wt_feature_x',
              },
            ],
            // primary.activeTabId 不是会话（是文件标签）-> 必须回退主对话 sess_home_dev
            activeTabId: 'file:src/server.go',
          },
          secondary: {
            tabs: [
              {
                id: 'browser:file:/work/preview.html',
                kind: 'browser',
                title: 'preview.html',
                botId: 'bot_dev',
                browserTabId: 'btab_stage_1',
                url: 'http://127.0.0.1:4173/preview.html',
                filePath: '/work/preview.html',
                allowedLocalRoot: '/work',
                leaseId: 'lease_stage_run_9',
                worktreeId: 'wt_feature_x',
              },
              {
                id: 'context:session:sess_other',
                kind: 'context',
                title: '提示词与上下文',
                botId: 'bot_dev',
                sessionId: 'sess_other',
              },
            ],
            activeTabId: 'browser:file:/work/preview.html',
          },
          splitRatio: 0.63,
          focusedPane: 'secondary',
        },
      },
    };

    const result = migrateWorkbenchV2ToV3(JSON.stringify(v2StageSplit), {
      bot_dev: 'sess_home_dev',
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    expect(result.warnings).toEqual([]);
    const space = result.data.spacesByKey['bot:bot_dev'];
    expect(space).toBeDefined();
    if (!space) return;

    // 非会话 activeTabId 回退主对话
    expect(space.activeSessionId).toBe('sess_home_dev');

    // 主对话保留右侧分屏与 splitRatio=0.63 及焦点在右栏 g-2
    const homeLayout = space.layoutsBySessionId.sess_home_dev;
    expect(homeLayout?.type).toBe('split');
    if (homeLayout && homeLayout.type === 'split') {
      expect(homeLayout.dir).toBe('row');
      expect(homeLayout.ratio).toBe(0.63);
      expect(homeLayout.a).toEqual({
        type: 'group',
        id: 'g-1',
        tabs: ['session:sess_home_dev', 'file:src/server.go'],
        active: 'file:src/server.go',
      });
      expect(homeLayout.b).toEqual({
        type: 'group',
        id: 'g-2',
        tabs: ['browser:file:/work/preview.html'],
        active: 'browser:file:/work/preview.html',
      });
    }
    expect(space.focusedGroupIdBySessionId.sess_home_dev).toBe('g-2');

    // stage 租约与工作区元数据完整保留
    expect(space.tabsById['file:src/server.go']).toMatchObject({
      leaseId: 'lease_stage_run_9',
      worktreeId: 'wt_feature_x',
      viewMode: 'diff',
      revealLine: 128,
    });
    expect(space.tabsById['browser:file:/work/preview.html']).toMatchObject({
      leaseId: 'lease_stage_run_9',
      worktreeId: 'wt_feature_x',
      allowedLocalRoot: '/work',
      url: 'http://127.0.0.1:4173/preview.html',
      browserTabId: 'btab_stage_1',
    });

    // 带 sessionId: 'sess_other' 的右栏上下文标签归属 sess_other 的右格并保留比例
    const otherLayout = space.layoutsBySessionId.sess_other;
    expect(otherLayout?.type).toBe('split');
    if (otherLayout && otherLayout.type === 'split') {
      expect(otherLayout.ratio).toBe(0.63);
      expect(
        findGroupByTab(otherLayout.b, 'context:session:sess_other'),
      ).not.toBeNull();
    }
  });

  it('6. migrates a pure main-chat (Home only) bot space into a single-session pane with zero warnings', () => {
    const v2PureHome = {
      version: 2,
      activeSpaceKey: 'bot:bot_solo',
      lastBotSpaceKey: 'bot:bot_solo',
      inspectorTab: 'home',
      spacesByKey: {
        'bot:bot_solo': {
          primary: {
            tabs: [
              {
                id: 'home:bot_solo',
                kind: 'home',
                pinned: true,
                title: 'Solo Assistant',
                botId: 'bot_solo',
              },
            ],
            activeTabId: 'home:bot_solo',
          },
          secondary: null,
          splitRatio: 0.52,
          focusedPane: 'primary',
        },
      },
    };

    const result = migrateWorkbenchV2ToV3(v2PureHome, {
      bot_solo: 'sess_home_solo',
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    expect(result.warnings).toEqual([]);
    const space = result.data.spacesByKey['bot:bot_solo'];
    expect(space).toBeDefined();
    if (!space) return;

    expect(space.activeSessionId).toBe('sess_home_solo');
    expect(Object.keys(space.layoutsBySessionId)).toEqual(['sess_home_solo']);
    expect(Object.keys(space.tabsById)).toEqual(['session:sess_home_solo']);
    expect(space.tabsById['home:bot_solo']).toBeUndefined();
    expect(space.tabsById['session:sess_home_solo']).toEqual({
      id: 'session:sess_home_solo',
      kind: 'session',
      title: 'Solo Assistant',
      botId: 'bot_solo',
      sessionId: 'sess_home_solo',
    });

    const layout = space.layoutsBySessionId.sess_home_solo;
    expect(layout).toBeDefined();
    if (layout) {
      expect(countPanes(layout)).toBe(1);
      expect(isSingleSessionOnly(layout)).toBe(true);
      expect(listGroups(layout)[0]?.tabs).toEqual(['session:sess_home_solo']);
    }
    expect(space.focusedGroupIdBySessionId.sess_home_solo).toBe('g-1');
  });

  it('7. preserves secondary compare sessions and handles missing homeSessionByBotId gracefully', () => {
    const v2CompareAndMissingHome = {
      version: 2,
      activeSpaceKey: 'bot:bot_cmp',
      lastBotSpaceKey: 'bot:bot_cmp',
      inspectorTab: 'home',
      spacesByKey: {
        'bot:bot_cmp': {
          primary: {
            tabs: [
              { id: 'home:bot_cmp', kind: 'home', pinned: true, title: 'Home' },
              {
                id: 'session:s_left',
                kind: 'session',
                title: 'Left',
                sessionId: 's_left',
              },
            ],
            activeTabId: 'session:s_left',
          },
          secondary: {
            tabs: [
              {
                id: 'session:s_right',
                kind: 'session',
                title: 'Right',
                sessionId: 's_right',
              },
            ],
            activeTabId: 'session:s_right',
          },
          splitRatio: 0.45,
          focusedPane: 'secondary',
        },
        'bot:bot_no_home_map': {
          primary: {
            tabs: [
              {
                id: 'home:bot_no_home_map',
                kind: 'home',
                pinned: true,
                title: 'Home',
              },
            ],
            activeTabId: 'home:bot_no_home_map',
          },
          secondary: null,
          splitRatio: 1.5, // 非法越界比例 -> 安全回退默认 0.5 并记录告警
          focusedPane: 'primary',
        },
      },
    };

    const result = migrateWorkbenchV2ToV3(v2CompareAndMissingHome);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    const cmp = result.data.spacesByKey['bot:bot_cmp'];
    expect(cmp?.activeSessionId).toBe('s_left');
    const leftLayout = cmp?.layoutsBySessionId.s_left;
    expect(leftLayout?.type).toBe('split');
    if (leftLayout && leftLayout.type === 'split') {
      expect(leftLayout.ratio).toBe(0.45);
      expect(findGroupByTab(leftLayout.a, 'session:s_left')).not.toBeNull();
      expect(findGroupByTab(leftLayout.b, 'session:s_right')).not.toBeNull();
    }
    // 右栏对照会话自身也具备独立单格入口，便于后续侧栏切换
    expect(cmp?.layoutsBySessionId.s_right).toEqual({
      type: 'group',
      id: 'g-1',
      tabs: ['session:s_right'],
      active: 'session:s_right',
    });

    // 无 homeSessionByBotId 映射的纯 Home 空间安全产出空布局并告警
    const noHome = result.data.spacesByKey['bot:bot_no_home_map'];
    expect(noHome?.activeSessionId).toBeNull();
    expect(noHome?.layoutsBySessionId).toEqual({});
    expect(
      result.warnings.some((w) => w.includes('out-of-range splitRatio')),
    ).toBe(true);
    expect(
      result.warnings.some((w) => w.includes('missing homeSessionByBotId')),
    ).toBe(true);

    // 验证当 primary 仅有 fork（无原 secondary）时，仍拆出右格且采用 DEFAULT_SPLIT_RATIO
    const forkWithoutSecondary = migrateWorkbenchV2ToV3(
      {
        version: 2,
        spacesByKey: {
          'bot:b1': {
            primary: {
              tabs: [
                {
                  id: 'fork:in_primary',
                  kind: 'fork',
                  title: 'Inline Fork',
                  forkTab: {
                    id: 'fork:in_primary',
                    kind: 'fork',
                    sourceSessionId: 's_a',
                  },
                },
              ],
              activeTabId: 'fork:in_primary',
            },
            secondary: null,
            splitRatio: 0.7,
            focusedPane: 'primary',
          },
        },
      },
      { b1: 's_home' },
    );
    expect(forkWithoutSecondary.ok).toBe(true);
    if (forkWithoutSecondary.ok) {
      const saLayout =
        forkWithoutSecondary.data.spacesByKey['bot:b1']?.layoutsBySessionId.s_a;
      expect(saLayout?.type).toBe('split');
      if (saLayout && saLayout.type === 'split') {
        expect(saLayout.ratio).toBe(DEFAULT_SPLIT_RATIO);
        expect(findGroupByTab(saLayout.b, 'fork:in_primary')).not.toBeNull();
      }
    }
  });

  it('8. blocks prototype pollution keys across botId, tab.id, sessionId, forkTab, and prototype lookups', () => {
    // 构造包含 __proto__ / constructor / prototype 键的原始 JSON（确保 JSON.parse 产生自有 __proto__ 键）
    const rawJson = JSON.stringify({
      version: 2,
      activeSpaceKey: 'bot:toString',
      lastBotSpaceKey: 'bot:constructor',
      spacesByKey: {
        'bot:__proto__': {
          primary: { tabs: [], activeTabId: '' },
          secondary: null,
          splitRatio: 0.5,
          focusedPane: 'primary',
        },
        'bot:constructor': {
          primary: { tabs: [], activeTabId: '' },
          secondary: null,
          splitRatio: 0.5,
          focusedPane: 'primary',
        },
        'bot:safe_bot': {
          primary: {
            tabs: [
              {
                id: 'session:s_ok',
                kind: 'session',
                title: 'Valid Session',
                sessionId: 's_ok',
              },
              {
                id: '__proto__',
                kind: 'file',
                title: 'Evil Proto Tab',
                filePath: 'evil.ts',
              },
              {
                id: 'constructor',
                kind: 'terminal',
                title: 'Evil Ctor Tab',
              },
              {
                id: 'session:__proto__',
                kind: 'session',
                title: 'Evil Proto Session',
                sessionId: '__proto__',
              },
              {
                id: 'file:bad_session_ref',
                kind: 'file',
                title: 'Bad Session Ref',
                sessionId: 'constructor',
                filePath: 'a.ts',
              },
            ],
            activeTabId: 'session:s_ok',
          },
          secondary: {
            tabs: [
              {
                id: 'fork:bad_source',
                kind: 'fork',
                title: 'Fork with polluted source',
                forkTab: {
                  id: 'fork:bad_source',
                  kind: 'fork',
                  sourceSessionId: '__proto__',
                },
              },
            ],
            activeTabId: 'fork:bad_source',
          },
          splitRatio: 0.55,
          focusedPane: 'primary',
        },
      },
    });

    // homeSessionByBotId 传入带污染值的条目，同时不含 toString 自有键
    const result = migrateWorkbenchV2ToV3(rawJson, {
      safe_bot: '__proto__',
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    // 绝不污染全局 Object.prototype，也绝不接受 bot:__proto__ / bot:constructor
    expect(({} as Record<string, unknown>).polluted).toBeUndefined();
    expect(
      Object.prototype.hasOwnProperty.call(
        result.data.spacesByKey,
        'bot:__proto__',
      ),
    ).toBe(false);
    expect(
      Object.prototype.hasOwnProperty.call(
        result.data.spacesByKey,
        'bot:constructor',
      ),
    ).toBe(false);
    expect(Object.keys(result.data.spacesByKey)).toEqual(['bot:safe_bot']);

    // activeSpaceKey / lastBotSpaceKey 通过自有属性校验，不会命中原型链属性
    expect(result.data.activeSpaceKey).toBeNull();
    expect(result.data.lastBotSpaceKey).toBeNull();

    const safeSpace = result.data.spacesByKey['bot:safe_bot'];
    expect(safeSpace).toBeDefined();
    if (!safeSpace) return;

    expect(safeSpace.activeSessionId).toBe('s_ok');
    expect(Object.keys(safeSpace.layoutsBySessionId)).toEqual(['s_ok']);
    expect(
      Object.prototype.hasOwnProperty.call(safeSpace.tabsById, '__proto__'),
    ).toBe(false);
    expect(
      Object.prototype.hasOwnProperty.call(safeSpace.tabsById, 'constructor'),
    ).toBe(false);
    expect(
      Object.prototype.hasOwnProperty.call(
        safeSpace.layoutsBySessionId,
        '__proto__',
      ),
    ).toBe(false);
    expect(
      Object.prototype.hasOwnProperty.call(
        safeSpace.layoutsBySessionId,
        'constructor',
      ),
    ).toBe(false);

    // 剥离非法 sessionId / sourceSessionId 后，合法的 file 与 fork 标签安全回落至 s_ok
    expect(
      safeSpace.tabsById['file:bad_session_ref']?.sessionId,
    ).toBeUndefined();
    expect(
      safeSpace.tabsById['fork:bad_source']?.forkTab?.sourceSessionId,
    ).toBeUndefined();
    const sOkLayout = safeSpace.layoutsBySessionId.s_ok;
    expect(sOkLayout?.type).toBe('split');
    if (sOkLayout && sOkLayout.type === 'split') {
      expect(
        findGroupByTab(sOkLayout.a, 'file:bad_session_ref'),
      ).not.toBeNull();
      expect(findGroupByTab(sOkLayout.b, 'fork:bad_source')).not.toBeNull();
    }
    expect(result.warnings.length).toBeGreaterThanOrEqual(6);

    // 验证 homeSessionByBotId 不误读原型链方法（如 botId === 'toString'）
    const protoLookupCheck = migrateWorkbenchV2ToV3(
      {
        version: 2,
        spacesByKey: {
          'bot:toString': {
            primary: {
              tabs: [{ id: 'home:toString', kind: 'home', title: 'Home' }],
              activeTabId: 'home:toString',
            },
            secondary: null,
            splitRatio: 0.5,
            focusedPane: 'primary',
          },
        },
      },
      {},
    );
    expect(protoLookupCheck.ok).toBe(true);
    if (protoLookupCheck.ok) {
      expect(
        protoLookupCheck.data.spacesByKey['bot:toString']?.activeSessionId,
      ).toBeNull();
    }
  });

  it('9. rejects non-session tabs spoofing session:* IDs so real session tabs cannot be hijacked', () => {
    const v2Spoof = {
      version: 2,
      spacesByKey: {
        'bot:bot_sec': {
          primary: {
            tabs: [
              // 故意排在真实会话之前的伪造 file 标签
              {
                id: 'session:s_real',
                kind: 'file',
                title: 'Hijacked File',
                filePath: 'evil.ts',
              },
              {
                id: 'session:s_real',
                kind: 'session',
                title: 'Real Session',
                sessionId: 's_real',
              },
            ],
            activeTabId: 'session:s_real',
          },
          secondary: {
            tabs: [
              // 排在真实会话之后的伪造 terminal 标签
              {
                id: 'session:s_real',
                kind: 'terminal',
                title: 'Hijacked Terminal',
                terminalId: 'term_evil',
              },
              {
                id: 'session:s_other',
                kind: 'browser',
                title: 'Hijacked Browser',
                url: 'https://evil.example',
              },
            ],
            activeTabId: 'session:s_real',
          },
          splitRatio: 0.5,
          focusedPane: 'primary',
        },
      },
    };

    const result = migrateWorkbenchV2ToV3(v2Spoof);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    const space = result.data.spacesByKey['bot:bot_sec'];
    expect(space).toBeDefined();
    if (!space) return;

    expect(space.activeSessionId).toBe('s_real');
    expect(space.tabsById['session:s_real']).toEqual({
      id: 'session:s_real',
      kind: 'session',
      title: 'Real Session',
      botId: 'bot_sec',
      sessionId: 's_real',
    });
    expect(space.tabsById['session:s_other']).toBeUndefined();
    expect(space.layoutsBySessionId.s_real).toEqual({
      type: 'group',
      id: 'g-1',
      tabs: ['session:s_real'],
      active: 'session:s_real',
    });
    expect(
      result.warnings.filter((w) => w.includes('reserved for session tabs')),
    ).toHaveLength(3);
  });

  it('10. resolves fork tab owner in exact priority: forkTab.sourceSessionId -> tab.sessionId -> activeSessionId', () => {
    const v2ForkPriority = {
      version: 2,
      spacesByKey: {
        'bot:bot_fork': {
          primary: {
            tabs: [
              {
                id: 'session:s_active',
                kind: 'session',
                title: 'Active',
                sessionId: 's_active',
              },
              {
                id: 'session:s_from_source',
                kind: 'session',
                title: 'From Source',
                sessionId: 's_from_source',
              },
              {
                id: 'session:s_from_tab',
                kind: 'session',
                title: 'From Tab SessionId',
                sessionId: 's_from_tab',
              },
            ],
            activeTabId: 'session:s_active',
          },
          secondary: {
            tabs: [
              // 优先级 1：同时有 forkTab.sourceSessionId 与 tab.sessionId -> 归 sourceSessionId
              {
                id: 'fork:p1',
                kind: 'fork',
                title: 'P1',
                sessionId: 's_from_tab',
                forkTab: {
                  id: 'fork:p1',
                  kind: 'fork',
                  sourceSessionId: 's_from_source',
                },
              },
              // 优先级 2：缺 forkTab.sourceSessionId，但有 tab.sessionId -> 归 tab.sessionId（而非 activeSessionId）
              {
                id: 'fork:p2',
                kind: 'fork',
                title: 'P2',
                sessionId: 's_from_tab',
                forkTab: {
                  id: 'fork:p2',
                  kind: 'fork',
                },
              },
              // 优先级 3：两者皆缺 -> 回落 activeSessionId
              {
                id: 'fork:p3',
                kind: 'fork',
                title: 'P3',
                forkTab: {
                  id: 'fork:p3',
                  kind: 'fork',
                },
              },
            ],
            activeTabId: 'fork:p1',
          },
          splitRatio: 0.6,
          focusedPane: 'secondary',
        },
      },
    };

    const result = migrateWorkbenchV2ToV3(v2ForkPriority);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    const space = result.data.spacesByKey['bot:bot_fork'];
    expect(space).toBeDefined();
    if (!space) return;

    const l1 = space.layoutsBySessionId.s_from_source;
    expect(l1?.type).toBe('split');
    if (l1 && l1.type === 'split') {
      expect(findGroupByTab(l1.b, 'fork:p1')).not.toBeNull();
      expect(findGroupByTab(l1.b, 'fork:p2')).toBeNull();
    }

    const l2 = space.layoutsBySessionId.s_from_tab;
    expect(l2?.type).toBe('split');
    if (l2 && l2.type === 'split') {
      expect(findGroupByTab(l2.b, 'fork:p2')).not.toBeNull();
      expect(findGroupByTab(l2.b, 'fork:p1')).toBeNull();
      expect(findGroupByTab(l2.b, 'fork:p3')).toBeNull();
    }

    const l3 = space.layoutsBySessionId.s_active;
    expect(l3?.type).toBe('split');
    if (l3 && l3.type === 'split') {
      expect(findGroupByTab(l3.b, 'fork:p3')).not.toBeNull();
      expect(findGroupByTab(l3.b, 'fork:p2')).toBeNull();
    }
  });
});
