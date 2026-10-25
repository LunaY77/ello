import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, expect, it } from 'vitest';
import { findServerCommand } from './server-command.js';

const dirs: string[] = [];

function scratch(): string {
  const dir = mkdtempSync(join(tmpdir(), 'ello-cmd-'));
  dirs.push(dir);
  return dir;
}

function executable(dir: string, name: string): string {
  mkdirSync(dir, { recursive: true });
  const path = join(dir, name);
  writeFileSync(path, '#!/bin/sh\n');
  chmodSync(path, 0o755);
  return path;
}

afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

it('prefers the dev checkout over PATH', () => {
  const root = scratch();
  mkdirSync(join(root, 'python'));
  writeFileSync(join(root, 'python', 'pyproject.toml'), '');
  const from = join(root, 'client', 'packages', 'client', 'src', 'node');
  mkdirSync(from, { recursive: true });
  const bin = join(root, 'bin');
  const uv = executable(bin, 'uv');
  executable(bin, 'ello-server');
  expect(findServerCommand({ PATH: bin }, from)).toEqual({ command: uv, args: ['run', '--project', join(root, 'python'), 'ello-server'] });
  expect(() => findServerCommand({ PATH: '' }, from)).toThrow(`cannot find ello-server: uv is not installed (dev checkout at ${root})`);
});

it('falls back to PATH and lists what it tried', () => {
  const from = scratch();
  const bin = join(scratch(), 'bin');
  const installed = executable(bin, 'ello-server');
  expect(findServerCommand({ PATH: bin }, from)).toEqual({ command: installed, args: [] });
  expect(() => findServerCommand({ PATH: '' }, from)).toThrow(`no dev checkout above ${from}, and ello-server is not on PATH`);
});

it('ELLO_SERVER wins over the dev checkout and PATH and must be executable', () => {
  const root = scratch();
  mkdirSync(join(root, 'python'));
  writeFileSync(join(root, 'python', 'pyproject.toml'), '');
  const explicit = executable(join(scratch(), 'opt'), 'ello-server');
  expect(findServerCommand({ PATH: '', ELLO_SERVER: explicit }, root)).toEqual({ command: explicit, args: [] });
  expect(() => findServerCommand({ PATH: '', ELLO_SERVER: join(root, 'missing') }, root)).toThrow('is not executable');
});
