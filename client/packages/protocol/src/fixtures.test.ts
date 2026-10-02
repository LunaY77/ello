import { readFileSync, readdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { validate, type MethodName } from './index.js';
import { requests, tools } from './fixtures.js';

const fixtureDir = fileURLToPath(new URL('../../../../api/fixtures/v1/', import.meta.url));
const read = (path: string) => JSON.parse(readFileSync(`${fixtureDir}/${path}`, 'utf8'));
const list = (dir: string) => readdirSync(`${fixtureDir}/${dir}`).filter((name) => name.endsWith('.json'));
const expectValid = (valid: boolean) => expect(valid, JSON.stringify(validate.errors)).toBe(true);

describe('Python protocol fixtures', () => {
  it.each(list('methods'))('decodes the result of %s', (file) => {
    const method = file.replace(/\.json$/, '') as MethodName;
    const { request, response } = read(`methods/${file}`);
    expectValid(validate.envelope(response));
    expectValid(validate.result(method, response.result));
    expectValid(validate.params(method, request.params));
  });

  it.each(list('errors'))('decodes the error response %s', (file) => {
    expectValid(validate.envelope(read(`errors/${file}`).response));
  });

  it.each(list('notifications'))('decodes the notification %s', (file) => {
    const notification = read(`notifications/${file}`);
    expectValid(validate.notification(notification));
    expect(validate.notification({ ...notification, params: { ...notification.params, unexpected: true } })).toBe(false);
  });

  it.each(readdirSync(`${fixtureDir}/streams`))('decodes every frame of the stream %s', (file) => {
    const frames = readFileSync(`${fixtureDir}/streams/${file}`, 'utf8').trim().split('\n').map((line) => JSON.parse(line));
    expectValid(validate.result('session.create', frames[0].result));
    for (const frame of frames.slice(1)) expectValid(validate.notification(frame));
  });

  it.each(readdirSync(`${fixtureDir}/stream-json`))('decodes every line of the stream-json output %s', (file) => {
    const lines = readFileSync(`${fixtureDir}/stream-json/${file}`, 'utf8').trim().split('\n').map((line) => JSON.parse(line));
    expectValid(validate.streamJson('header', lines[0]));
    for (const line of lines.slice(1)) expectValid(validate.notification({ jsonrpc: '2.0', method: 'session.event', params: line }));
  });

  it('decodes the built-in tool samples', () => {
    for (const [name, sample] of Object.entries(read('tools.json') as Record<string, { input: unknown; output: unknown }>)) {
      expectValid(validate.toolInput(name as never, sample.input));
      expectValid(validate.toolOutput(name as never, sample.output));
    }
  });
});

describe('TypeScript requests', () => {
  it.each(Object.entries(requests))('builds valid params for %s', (method, request) => {
    expectValid(validate.params(method as MethodName, request.params));
  });

  it('builds valid tool samples', () => {
    for (const [name, sample] of Object.entries(tools)) {
      expectValid(validate.toolInput(name as never, sample.input));
      expectValid(validate.toolOutput(name as never, sample.output));
    }
  });
});
