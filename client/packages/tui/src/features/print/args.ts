import { parseArgs } from 'node:util';

export type OutputFormat = 'text' | 'json' | 'stream-json';

export interface PrintArgs {
  prompt: string | null;
  format: OutputFormat;
  cwd: string | null;
  model: string | null;
  resume: string | null;
  // TODO(code-mode)：--tool-mode。
}

export const USAGE =
  'usage: ello -p [<prompt>] [--output-format text|json|stream-json] [--cwd <dir>] [--model <ref>] [--resume <id>]';
const FORMATS: readonly OutputFormat[] = ['text', 'json', 'stream-json'];

export class UsageError extends Error {
  constructor(
    message: string,
    readonly showUsage = false,
  ) {
    super(message);
  }
}

/** argv 中是否有 -p/--print（`--` 之后的不算）。 */
export function isPrint(argv: readonly string[]): boolean {
  const end = argv.indexOf('--');
  return (end < 0 ? argv : argv.slice(0, end)).some(
    (arg) => arg === '-p' || arg === '--print',
  );
}

/** 解析 `ello -p` 的参数；失败抛 UsageError（文案不含 `ello: ` 前缀）。 */
export function parsePrintArgs(argv: readonly string[]): PrintArgs {
  let parsed;
  try {
    parsed = parseArgs({
      args: [...argv],
      allowPositionals: true,
      strict: true,
      tokens: true,
      options: {
        print: { type: 'boolean', short: 'p' },
        'output-format': { type: 'string' },
        cwd: { type: 'string' },
        model: { type: 'string' },
        resume: { type: 'string' },
      },
    });
  } catch (error) {
    throw new UsageError((error as Error).message, true);
  }
  const seen = new Set<string>();
  for (const token of parsed.tokens ?? []) {
    if (token.kind !== 'option' || token.name === 'print') continue;
    if (seen.has(token.name))
      throw new UsageError(`--${token.name} is given more than once`, true);
    seen.add(token.name);
  }
  if (parsed.positionals.length > 1)
    throw new UsageError(`unexpected argument: ${parsed.positionals[1]}`, true);
  const { values } = parsed;
  const format = values['output-format'] ?? 'text';
  if (!FORMATS.includes(format as OutputFormat))
    throw new UsageError('--output-format must be text, json or stream-json');
  if (values.resume !== undefined && values.cwd !== undefined) {
    throw new UsageError(
      '--cwd cannot be used with --resume; the session keeps its working directory',
    );
  }
  return {
    prompt: parsed.positionals[0] ?? null,
    format: format as OutputFormat,
    cwd: values.cwd ?? null,
    model: values.model ?? null,
    resume: values.resume ?? null,
  };
}
