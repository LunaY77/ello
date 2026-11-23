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

/** 系统是否允许这个 App 发通知（macOS：系统设置里的通知开关）。 */
export async function desktopNotificationGranted(): Promise<boolean> {
  const { isPermissionGranted } =
    await import('@tauri-apps/plugin-notification');
  return isPermissionGranted();
}

/** 请求通知权限；返回是否允许。系统只会弹一次，之后要主人去系统设置里改。 */
export async function desktopNotificationRequest(): Promise<boolean> {
  const { requestPermission } = await import('@tauri-apps/plugin-notification');
  return (await requestPermission()) === 'granted';
}

export async function desktopNotify(
  title: string,
  body: string,
): Promise<void> {
  const { sendNotification } = await import('@tauri-apps/plugin-notification');
  sendNotification({ title, body });
}
