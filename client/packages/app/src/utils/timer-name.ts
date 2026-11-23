/** 外壳自己建的系统日程的显示名：外壳给的名字是内部名，给主人看的是这里的中文。 */
const SYSTEM_TIMER_NAMES: Readonly<Record<string, string>> = {
  dream: '整理记忆',
};

/** 系统日程的显示名；不是系统日程的名字返回 null。 */
export function systemTimerName(
  name: string | null | undefined,
): string | null {
  const key = name?.trim();
  return key ? (SYSTEM_TIMER_NAMES[key] ?? null) : null;
}

/** 日程的显示名：系统日程用中文名，其余是外壳给的名字（去掉首尾空白），没有名字为 null。 */
export function timerDisplayName(
  name: string | null | undefined,
): string | null {
  return systemTimerName(name) ?? (name?.trim() || null);
}
