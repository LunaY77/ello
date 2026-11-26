/** 把多个 action 实例（通常是类实例）展开为普通对象：沿原型链取出方法并绑定到原实例。展开运算符不复制原型方法。 */
// eslint-disable-next-line @typescript-eslint/no-unnecessary-type-parameters
export const flattenActions = <T extends object>(actions: object[]): T => {
  const result = {} as T;

  for (const action of actions) {
    // 沿原型链收集全部方法与属性
    let current: object | null = action;
    while (current && current !== Object.prototype) {
      const keys = Object.getOwnPropertyNames(current);

      for (const key of keys) {
        if (key === 'constructor') continue;
        if (key in result) continue; // 已有的键跳过（先出现的 action 优先）

        const descriptor = Object.getOwnPropertyDescriptor(current, key);
        if (!descriptor) continue;

        if (typeof descriptor.value === 'function') {
          const bound = (
            descriptor.value as (...args: unknown[]) => unknown
          ).bind(action);

          Object.defineProperty(result, key, {
            value: bound,
            configurable: true,
            enumerable: true,
            writable: true,
          });
        } else {
          // 非函数属性：原样复制描述符
          Object.defineProperty(result, key, {
            ...descriptor,
            configurable: true,
            enumerable: true,
          });
        }
      }

      current = Object.getPrototypeOf(current) as object | null;
    }
  }

  return result;
};
