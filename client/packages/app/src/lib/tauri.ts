/** 唯一调用 `@tauri-apps/api` 的模块；Web 构建中不会被执行到。 */
import { invoke } from '@tauri-apps/api/core';

/** 命令失败时 Tauri 抛出 `{ message }` 这样的普通对象；转成 Error，界面才能显示失败原因。 */
function commandError(error: unknown): Error {
  if (error instanceof Error) return error;
  if (error && typeof error === 'object' && 'message' in error)
    return new Error(String((error as { message: unknown }).message));
  return new Error(String(error));
}

/** 系统保存对话框；返回写入的路径，用户取消时为 null。 */
export async function exportSave(
  name: string,
  content: string,
): Promise<string | null> {
  try {
    return await invoke<string | null>('export_save', { name, content });
  } catch (error) {
    throw commandError(error);
  }
}

/** 系统目录选择对话框。 */
export async function pickFolder(): Promise<string | null> {
  const { open } = await import('@tauri-apps/plugin-dialog');
  const selected = await open({ directory: true, multiple: false });
  return typeof selected === 'string' ? selected : null;
}

export async function openExternal(url: string): Promise<void> {
  const { openUrl } = await import('@tauri-apps/plugin-opener');
  await openUrl(url);
}

export async function revealItem(path: string): Promise<void> {
  const { revealItemInDir } = await import('@tauri-apps/plugin-opener');
  await revealItemInDir(path);
}
