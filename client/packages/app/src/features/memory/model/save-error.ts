import { ApiError } from '@/lib/api';
import { describeError } from '@/lib/errors';

/** 保存记忆或指令失败时给主人看的话；版本不符（B2302）由界面单独处理，不走这里。 */
export function saveErrorText(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.code === 'B2303')
      return '外壳认为格式不对：描述要是一行，正文不能是空的，名字只能用小写字母、数字和连字符，也不能超过长度。';
    if (error.code === 'B2304') return '记忆已经满了，先合并或删掉一些再新建。';
  }
  return describeError(error).text;
}

export function isRevisionConflict(error: unknown): boolean {
  return error instanceof ApiError && error.code === 'B2302';
}
