import { toast } from 'sonner';

/** 复制到剪贴板并给出结果提示。 */
export async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    toast('已复制');
  } catch {
    toast.error('无法访问剪贴板');
  }
}
