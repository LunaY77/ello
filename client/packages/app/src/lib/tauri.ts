/** 唯一调用 `@tauri-apps/api` 的模块；Web 构建中不会被执行到。 */
import { invoke } from '@tauri-apps/api/core';

/** 命令失败时 Tauri 抛出 `{ message }` 这样的普通对象；转成 Error，界面才能显示失败原因。 */
function commandError(error: unknown): Error {
  if (error instanceof Error) return error;
  if (error && typeof error === 'object' && 'message' in error)
    return new Error(String((error as { message: unknown }).message));
  return new Error(String(error));
}

async function command<T>(name: string, args?: Record<string, unknown>) {
  try {
    return await invoke<T>(name, args);
  } catch (error) {
    throw commandError(error);
  }
}

/** 本机外壳的 token：Tauri 侧读 `$ELLO_HOME/run/api.token`，不接受路径参数。 */
export function readLocalToken(): Promise<string> {
  return command<string>('local_token');
}

/** 远端连接的 token，存在 App 数据目录的 0600 文件里；没有保存过时为 null。 */
export function loadRemoteToken(): Promise<string | null> {
  return command<string | null>('remote_token_load');
}

export function saveRemoteToken(token: string): Promise<void> {
  return command<void>('remote_token_save', { token });
}

export function clearRemoteToken(): Promise<void> {
  return command<void>('remote_token_clear');
}

export async function openExternal(url: string): Promise<void> {
  const { openUrl } = await import('@tauri-apps/plugin-opener');
  await openUrl(url);
}

/**
 * 请求通知权限；返回是否允许。桌面版插件恒返回“允许”，不弹窗，也读不到系统里
 * 通知开关的真实状态（见 `lib/notify.ts`），所以这个值不能当作系统的授权状态。
 */
export async function desktopNotificationRequest(): Promise<boolean> {
  const { requestPermission } = await import('@tauri-apps/plugin-notification');
  return (await requestPermission()) === 'granted';
}

/** 主人点了某条通知：回调拿到那条通知发出时给的 id。 */
export async function desktopOnNotificationClick(
  callback: (id: number) => void,
): Promise<void> {
  const { onAction } = await import('@tauri-apps/plugin-notification');
  await onAction((event) => {
    if (event.actionId !== 'tap' || !event.notification) return;
    callback(event.notification.id);
  });
}

/** 发一条带 id 的系统通知；点击时 `desktopOnNotificationClick` 带回这个 id。 */
export async function desktopNotify(
  id: number,
  title: string,
  body: string,
): Promise<void> {
  const { sendNotification } = await import('@tauri-apps/plugin-notification');
  sendNotification({ id, title, body });
}
