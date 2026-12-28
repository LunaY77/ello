import { describe, expect, it } from 'vitest';

import {
  PROTO_POLLUTION_KEYS,
  createSafeRecord,
  deleteSafeRecord,
  getSafeRecord,
  hasOwnKey,
  setSafeRecord,
  toSafeRecord,
} from './safe-record';

describe('safe-record prototype pollution defense', () => {
  it('creates null-prototype dictionaries with zero inherited Object.prototype keys', () => {
    const dict = createSafeRecord<{ count: number }>();
    expect(Object.getPrototypeOf(dict)).toBeNull();

    for (const key of PROTO_POLLUTION_KEYS) {
      expect(key in dict).toBe(false);
      expect(hasOwnKey(dict, key)).toBe(false);
      expect(getSafeRecord(dict, key)).toBeUndefined();
    }
  });

  it('rejects inherited Object.prototype lookups on plain {} records while reading own keys cleanly', () => {
    const plain: Record<string, string> = { normal_id: 'ok' };

    for (const key of PROTO_POLLUTION_KEYS) {
      expect(hasOwnKey(plain, key)).toBe(false);
      expect(getSafeRecord(plain, key)).toBeUndefined();
      expect(deleteSafeRecord(plain, key)).toBe(false);
    }

    expect(hasOwnKey(plain, 'normal_id')).toBe(true);
    expect(getSafeRecord(plain, 'normal_id')).toBe('ok');
    expect(getSafeRecord(null, 'normal_id')).toBeUndefined();
    expect(getSafeRecord(undefined, '__proto__')).toBeUndefined();
  });

  it('safely reads, writes, clones, and deletes every PROTO_POLLUTION_KEYS entry without polluting Object.prototype', () => {
    const safe = createSafeRecord<{ marker: string }>();
    const plain: Record<string, { marker: string }> = {};

    for (const key of PROTO_POLLUTION_KEYS) {
      const payload = { marker: `val:${key}` };
      setSafeRecord(safe, key, payload);
      setSafeRecord(plain, key, payload);

      expect(Object.getPrototypeOf(safe)).toBeNull();
      expect(Object.getPrototypeOf(plain)).toBe(Object.prototype);
      expect(({} as Record<string, unknown>).marker).toBeUndefined();

      expect(hasOwnKey(safe, key)).toBe(true);
      expect(hasOwnKey(plain, key)).toBe(true);
      expect(getSafeRecord(safe, key)).toEqual(payload);
      expect(getSafeRecord(plain, key)).toEqual(payload);
    }

    // Clone from iterable and from plain record preserving own '__proto__' & 'constructor' keys
    const fromEntries = createSafeRecord(
      PROTO_POLLUTION_KEYS.map((key) => [key, key.length] as const),
    );
    const clonedFromPlain = toSafeRecord(plain);
    expect(Object.getPrototypeOf(clonedFromPlain)).toBeNull();

    for (const key of PROTO_POLLUTION_KEYS) {
      expect(getSafeRecord(fromEntries, key)).toBe(key.length);
      expect(getSafeRecord(clonedFromPlain, key)).toEqual({
        marker: `val:${key}`,
      });

      expect(deleteSafeRecord(safe, key)).toBe(true);
      expect(deleteSafeRecord(plain, key)).toBe(true);
      expect(getSafeRecord(safe, key)).toBeUndefined();
      expect(getSafeRecord(plain, key)).toBeUndefined();
    }

    // Verify Object.prototype methods remain completely untouched
    expect(typeof {}.toString).toBe('function');
    expect(typeof {}.valueOf).toBe('function');
  });

  it('treats plain records with non-function Symbol.iterator property as plain dictionaries without throwing', () => {
    const pseudoIterable = {
      [Symbol.iterator]: undefined,
      normal_id: 42,
    } as unknown as Readonly<Record<string, number>>;

    const safe = createSafeRecord(pseudoIterable);
    expect(Object.getPrototypeOf(safe)).toBeNull();
    expect(getSafeRecord(safe, 'normal_id')).toBe(42);
  });
});
