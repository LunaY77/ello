import { toast } from 'sonner';

import { pickText, type Locale } from './i18n';

/** 复制到剪贴板并给出双语结果提示（不反向依赖 `store/`，由调用方传入 `locale`）。 */
export async function copyText(
  text: string,
  locale: Locale = 'zh-CN',
): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    toast(pickText(locale, { zh: '已复制', en: 'Copied' }));
  } catch {
    toast.error(
      pickText(locale, {
        zh: '无法访问剪贴板',
        en: 'Unable to access clipboard',
      }),
    );
  }
}
