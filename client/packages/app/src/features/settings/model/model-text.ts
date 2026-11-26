import type { ModelEntry, ModelSource } from '@/lib/api';

/** 配置来源的名字：模型文件，或配置里的模型配置。 */
export function sourceText(source: string): string {
  if (source === 'file') return '模型文件';
  if (source === 'config') return '配置里的模型配置';
  return source;
}

/**
 * 配置来源出错时的人话。服务在 `error` 里给的是固定的出错标识（契约 §7.1：`models.json` 不存在或不合法），
 * 未知的原文照样显示。
 */
export function modelErrorText(model: ModelSource): string {
  if (model.error === 'model_source_error')
    return model.source === 'file'
      ? `模型文件 ${model.path} 不存在，或者内容不合法。`
      : '配置里的模型配置读取失败。';
  return model.error ?? '模型配置读取失败。';
}

/** 出错时 Ello 的行为，按契约 §7.1：照常运行，需要模型的任务失败。 */
export const MODEL_ERROR_BEHAVIOR =
  'Ello 照常运行，但每个需要模型的任务都会以 A0004 失败，对应的事件标为 failed。文件改好后，下一次执行就会用上；这里和状态区过几秒到十几秒会恢复。';

/** 要改哪里：给你的一句话。 */
export function modelWhere(model: ModelSource): string {
  if (model.source === 'file')
    return `这里只读。模型文件是 ${model.path}，通常由 magpie 的插件写入，也可以手改；也可以在服务所在机器的 config.toml 里把 [models] source 改成 "config"，改用里面的配置。`;
  return '这里只读。模型配置在服务所在机器的 config.toml（默认 ~/.ello/config.toml）的 [models.profiles.*] 和 [models.roles] 里；想改用模型文件，把 [models] source 改成 "file"。';
}

/** 上下文长度：128000 写成“128K”，1000000 写成“1M”。 */
export function contextText(tokens: number | null | undefined): string {
  if (tokens === null || tokens === undefined || tokens <= 0) return '未提供';
  if (tokens >= 1_000_000) return `${trim(tokens / 1_000_000)}M`;
  if (tokens >= 1000) return `${trim(tokens / 1000)}K`;
  return String(tokens);
}

function trim(value: number): string {
  return String(Math.round(value * 10) / 10);
}

/** 是否支持图片；服务没给这一项时说明未提供。 */
export function imagesText(entry: ModelEntry): string {
  if (entry.images === undefined) return '未提供';
  return entry.images ? '支持图片' : '不支持图片';
}

/** 推理档位；空数组是不支持，没给这一项是未提供。 */
export function effortsText(entry: ModelEntry): string {
  if (entry.efforts === undefined) return '未提供';
  return entry.efforts.length ? entry.efforts.join(' / ') : '没有';
}
