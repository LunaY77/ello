/** 外壳自己建的系统日程：外壳给的名字是内部名，给主人看的是这里的中文。键只在映射自己里查。 */
const SYSTEM_TIMER_NAMES: ReadonlyMap<string, string> = new Map([
  ['dream', '整理记忆'],
]);

/**
 * 日程的显示名。`system` 是这个日程是不是系统日程（定时器的 `created_by` 为 `system`）：
 * 只有系统日程才把内部名换成中文，主人自己建的日程叫什么就显示什么（去掉首尾空白）。没有名字为 null。
 */
export function timerDisplayName(
  name: string | null | undefined,
  system: boolean,
): string | null {
  const trimmed = name?.trim();
  if (!trimmed) return null;
  return (system ? SYSTEM_TIMER_NAMES.get(trimmed) : undefined) ?? trimmed;
}
