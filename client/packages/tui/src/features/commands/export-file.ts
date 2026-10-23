import { existsSync, renameSync, statSync, writeFileSync } from 'node:fs';
import {
  basename,
  dirname,
  extname,
  isAbsolute,
  join,
  relative,
  resolve,
} from 'node:path';

import type { ExportFormat } from '@ello/client';

import { tildify } from '@/lib/text/format';

const EXPORT_FORMATS: Record<string, ExportFormat> = {
  markdown: 'markdown',
  md: 'markdown',
  jsonl: 'jsonl',
};

/** `/export` 的格式：第一个词是格式；否则按路径的扩展名；都没有时为 null（打开格式选择）。 */
export function exportFormat(rawArgs: string): ExportFormat | null {
  const [first] = rawArgs.trim().split(/\s+/);
  if (!first) return null;
  const named = EXPORT_FORMATS[first.toLowerCase()];
  if (named) return named;
  return rawArgs.trim().toLowerCase().endsWith('.jsonl') ? 'jsonl' : 'markdown';
}

/**
 * 写出 `/export` 的文件：`rawArgs` 中格式之后的部分是目标路径（相对执行目录，支持 `~/`）；没有给出时
 * 写到执行目录下的缺省文件名，已存在则加 `-2`、`-3`……。先写临时文件再改名，失败不留下半个文件。
 * 返回显示用的位置（执行目录内为相对路径，其外为 `~` 缩写的绝对路径）。
 */
export function writeExportFile(
  file: { name: string; content: string },
  options: { rawArgs: string; cwd: string; home: string },
): string {
  const { cwd, home } = options;
  const tokens = options.rawArgs.trim().split(/\s+/).filter(Boolean);
  const rest =
    tokens[0] && EXPORT_FORMATS[tokens[0].toLowerCase()]
      ? tokens.slice(1)
      : tokens;
  const given = rest.join(' ');
  let target: string;
  if (given) {
    const expanded = given.startsWith('~/')
      ? join(home, given.slice(2))
      : given;
    target = isAbsolute(expanded) ? expanded : resolve(cwd, expanded);
  } else {
    target = join(cwd, file.name);
    const ext = extname(file.name);
    for (let n = 2; existsSync(target); n++)
      target = join(cwd, `${basename(file.name, ext)}-${n}${ext}`);
  }
  const dir = dirname(target);
  if (!existsSync(dir) || !statSync(dir).isDirectory()) {
    throw new Error(`Directory does not exist: ${tildify(dir, home)}`);
  }
  const temporary = join(dir, `.${basename(target)}.${process.pid}.tmp`);
  writeFileSync(temporary, file.content);
  renameSync(temporary, target);
  const shown = relative(cwd, target);
  return shown && !shown.startsWith('..') ? shown : tildify(target, home);
}
