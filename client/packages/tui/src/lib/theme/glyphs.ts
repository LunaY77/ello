/** transcript 与面板共用的字形；每个字形的 string-width 都是 1。 */
export const GLYPHS = {
  user: '>',
  assistant: '●',
  ok: '✓',
  failed: '✗',
  cancelled: '■',
  retry: '↻',
  thinking: '✻',
  notice: '◦',
  warning: '!',
  alert: '⚠',
  prompt: '›',
  shell: '!',
} as const;

/** spinner 帧：正序再倒序；每帧宽度为 1（不用 ✳，它被判为宽度 2）。 */
export const SPINNER_FRAMES = [
  '·',
  '✢',
  '✱',
  '✶',
  '✻',
  '✽',
  '✻',
  '✶',
  '✱',
  '✢',
] as const;
export const SPINNER_INTERVAL_MS = 80;
