/** zustand 的 set 签名；slice 的 action 类通过它写入状态。 */
export interface StoreSetter<TStore> {
  (
    partial:
      TStore | Partial<TStore> | ((state: TStore) => TStore | Partial<TStore>),
    replace?: false,
  ): void;
  (state: TStore | ((state: TStore) => TStore), replace: true): void;
}

export type StoreGetter<TStore> = () => TStore;
