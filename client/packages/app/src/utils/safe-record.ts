/**
 * 无原型安全键值字典原语与原型污染测试 Fuzz 夹具：
 * 统一通过 `Object.create(null)`、`Object.hasOwn` 与 `Object.defineProperty` 读写动态键（如 `sessionId`、`botId`、`tabId`），
 * 彻底阻断动态 ID 命中 `Object.prototype` 属性（`__proto__`、`constructor`、`toString` 等）引发类型崩溃或原型链污染。
 */

/** 共享原型污染高危键名 Fuzz 常量（供业务状态与字典测试统一复用）。 */
export const PROTO_POLLUTION_KEYS = [
  '__proto__',
  'constructor',
  'prototype',
  'toString',
  'valueOf',
] as const;

export type ProtoPollutionKey = (typeof PROTO_POLLUTION_KEYS)[number];

/** 原型为 `null` 的纯净键值字典类型。 */
export type SafeRecord<V> = Record<string, V>;

function isEntryIterable<V>(
  input: Iterable<readonly [string, V]> | Readonly<Record<string, V>>,
): input is Iterable<readonly [string, V]> {
  return (
    typeof (input as { [Symbol.iterator]?: unknown })[Symbol.iterator] ===
    'function'
  );
}

/**
 * 判断对象自身是否直接持有指定键（安全兼容 `null` / `undefined` 与 `Object.create(null)` 无原型字典）。
 */
export function hasOwnKey(
  record: object | null | undefined,
  key: PropertyKey,
): boolean {
  if (record === null || record === undefined || typeof record !== 'object') {
    return false;
  }
  return Object.hasOwn(record, key);
}

/**
 * 向任意字典安全写入自有可枚举数据属性：
 * 使用 `Object.defineProperty` 直接在目标对象上定义数据属性，确保即使在普通 `{}` 上写入 `'__proto__'`
 * 也绝不触发 `Object.prototype.__proto__` setter，彻底杜绝原型改写。
 */
export function setSafeRecord<V>(
  record: Record<string, V>,
  key: string,
  value: V,
): Record<string, V> {
  Object.defineProperty(record, key, {
    value,
    writable: true,
    enumerable: true,
    configurable: true,
  });
  return record;
}

/**
 * 从字典安全读取自有属性；未命中自有属性（包括命中 `Object.prototype` 上的 `toString` / `constructor` 等）一律返回 `undefined`。
 */
export function getSafeRecord<V>(
  record: Readonly<Record<string, V>> | null | undefined,
  key: string,
): V | undefined {
  if (!hasOwnKey(record, key)) {
    return undefined;
  }
  return record?.[key];
}

/**
 * 仅当键为目标字典自有属性时执行删除，绝不触碰原型链。
 */
export function deleteSafeRecord<V>(
  record: Record<string, V> | null | undefined,
  key: string,
): boolean {
  if (!record || !hasOwnKey(record, key)) {
    return false;
  }
  return Reflect.deleteProperty(record, key);
}

/**
 * 创建 `Object.create(null)` 无原型字典，并可选从键值对迭代器或已有字典复制全部自有可枚举属性。
 */
export function createSafeRecord<V = unknown>(
  initial?: Iterable<readonly [string, V]> | Readonly<Record<string, V>> | null,
): SafeRecord<V> {
  const dict = Object.create(null) as SafeRecord<V>;
  if (!initial) {
    return dict;
  }
  if (isEntryIterable(initial)) {
    for (const [key, value] of initial) {
      setSafeRecord(dict, key, value);
    }
    return dict;
  }
  for (const key of Object.keys(initial)) {
    const val = initial[key];
    if (val !== undefined || Object.hasOwn(initial, key)) {
      setSafeRecord(dict, key, val as V);
    }
  }
  return dict;
}

/**
 * 将任意普通对象字典浅拷贝收敛为无原型安全字典（仅复制自有可枚举属性）。
 */
export function toSafeRecord<V>(
  source: Readonly<Record<string, V>> | null | undefined,
): SafeRecord<V> {
  return createSafeRecord<V>(source);
}
