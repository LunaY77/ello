import { mkdtempSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { describe, expect, it } from 'vitest';

import { exportFormat, writeExportFile } from './export-file';

describe('export file', () => {
  it('reads the format from the first word or the extension', () => {
    expect(exportFormat('')).toBeNull();
    expect(exportFormat('md notes.txt')).toBe('markdown');
    expect(exportFormat('out.jsonl')).toBe('jsonl');
    expect(exportFormat('out.txt')).toBe('markdown');
  });

  it('writes next to the default name with a -2 suffix when it exists', () => {
    const cwd = mkdtempSync(join(tmpdir(), 'ello-export-'));
    writeFileSync(join(cwd, 'chat-1234.md'), 'old');
    const shown = writeExportFile(
      { name: 'chat-1234.md', content: '# new' },
      { rawArgs: 'markdown', cwd, home: '/home/x' },
    );
    expect(shown).toBe('chat-1234-2.md');
    expect(readFileSync(join(cwd, 'chat-1234-2.md'), 'utf8')).toBe('# new');
    expect(readdirSync(cwd).some((name) => name.endsWith('.tmp'))).toBe(false);
  });

  it('honours an explicit relative path and rejects a missing directory', () => {
    const cwd = mkdtempSync(join(tmpdir(), 'ello-export-'));
    expect(
      writeExportFile(
        { name: 'x.jsonl', content: '{}' },
        { rawArgs: 'jsonl out.jsonl', cwd, home: '/home/x' },
      ),
    ).toBe('out.jsonl');
    expect(() =>
      writeExportFile(
        { name: 'x.md', content: '' },
        { rawArgs: 'md nope/out.md', cwd, home: '/home/x' },
      ),
    ).toThrow(/Directory does not exist/);
  });
});
