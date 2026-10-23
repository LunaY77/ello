import { expect, it } from 'vitest';

import { parseInput, parseInputs } from './keys';

it('parses legacy, kitty and paste input', () => {
  const name = (data: string) => {
    const event = parseInput(data);
    return event?.type === 'key'
      ? `${event.shift ? 'shift+' : ''}${event.meta ? 'meta+' : ''}${event.name}`
      : event?.type === 'text'
        ? `text:${event.text}:${event.paste}`
        : null;
  };
  expect(
    ['\r', '\n', '\t', '\x7f', '\x1b[3~', '\x1b', '\x03', '\x01'].map(name),
  ).toEqual([
    'enter',
    'newline',
    'tab',
    'backspace',
    'delete',
    'escape',
    'ctrl-c',
    'ctrl-a',
  ]);
  expect(
    [
      '\x1b[A',
      '\x1bOB',
      '\x1b[1;3C',
      '\x1b[H',
      '\x1b[4~',
      '\x1b[5~',
      '\x1b[Z',
    ].map(name),
  ).toEqual([
    'up',
    'down',
    'meta+right',
    'home',
    'end',
    'pageup',
    'shift+backtab',
  ]);
  expect(
    ['\x1b[13;2u', '\x1b[27u', '\x1b[99;5u', '\x1b\x7f', '\x1b[<0;10;5M'].map(
      name,
    ),
  ).toEqual(['shift+newline', 'escape', 'ctrl-c', 'meta+backspace', null]);
  expect(['x', '中', 'line1\rline2'].map(name)).toEqual([
    'text:x:false',
    'text:中:false',
    'text:line1\rline2:true',
  ]);
});

it('splits control keys out of a text chunk but keeps newlines inside a paste', () => {
  expect(
    parseInputs('\x15/effort low').map((e) =>
      e.type === 'key' ? e.name : e.text,
    ),
  ).toEqual(['ctrl-u', '/effort low']);
  expect(
    parseInputs('a\rb').map((e) =>
      e.type === 'text' ? [e.text, e.paste] : null,
    ),
  ).toEqual([['a\rb', true]]);
});
