import { describe, expect, it } from 'vitest';
import { isPrint, parsePrintArgs } from './args.js';
import { usageSince } from './binding.js';

describe('arguments', () => {
  it('finds -p anywhere before --', () => {
    expect(isPrint(['hi', '--print'])).toBe(true);
    expect(isPrint(['--', '-p'])).toBe(false);
    expect(parsePrintArgs(['--cwd', 'a', '-p', '--', '-p'])).toMatchObject({ prompt: '-p', cwd: 'a', format: 'text' });
  });

  it('rejects repeated options, extra positionals and conflicting flags', () => {
    expect(() => parsePrintArgs(['-p', '--model', 'a', '--model', 'b'])).toThrow('--model is given more than once');
    expect(() => parsePrintArgs(['-p', 'a', 'b'])).toThrow('unexpected argument: b');
    expect(() => parsePrintArgs(['-p', '--resume', 'x', '--cwd', '.'])).toThrow('--cwd cannot be used with --resume');
    expect(() => parsePrintArgs(['-p', '--output-format', 'xml'])).toThrow('--output-format must be text, json or stream-json');
  });
});

describe('usageSince', () => {
  const usage = (input: number, details: Record<string, number>) =>
    ({ input_tokens: input, output_tokens: 1, cache_read_tokens: 0, cache_write_tokens: 0, input_audio_tokens: 0, cache_audio_read_tokens: 0, output_audio_tokens: 0, requests: 1, tool_calls: 0, details }) as never;

  it('subtracts every number and details key by key', () => {
    expect(usageSince(usage(30, { a: 5, b: 1 }), usage(10, { a: 2, c: 4 }))).toMatchObject({ input_tokens: 20, output_tokens: 0, details: { a: 3, b: 1, c: -4 } });
    expect(usageSince(null, usage(10, { a: 2 }))).toMatchObject({ input_tokens: 0, requests: 0, details: {} });
  });
});
