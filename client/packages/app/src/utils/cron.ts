const WEEKDAYS = ['日', '一', '二', '三', '四', '五', '六'];

const number = /^\d+$/;

function clockText(minute: string, hour: string): string | null {
  if (!number.test(minute) || !number.test(hour)) return null;
  const m = Number(minute);
  const h = Number(hour);
  if (m > 59 || h > 23) return null;
  return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`;
}

/** 星期字段：`1-5` 为工作日；`1,3,5`、`0`、`7` 为具体的几天。认不出时为 null。 */
function weekdayText(field: string): string | null {
  if (field === '1-5') return '工作日';
  if (field === '0,6' || field === '6,0') return '周末';
  const days: number[] = [];
  for (const part of field.split(',')) {
    const range = /^(\d)-(\d)$/.exec(part);
    if (range) {
      const [from, to] = [Number(range[1]), Number(range[2])];
      if (from > to || to > 7) return null;
      for (let day = from; day <= to; day += 1) days.push(day % 7);
    } else if (/^\d$/.test(part) && Number(part) <= 7)
      days.push(Number(part) % 7);
    else return null;
  }
  const unique = [...new Set(days)].sort((a, b) => (a || 7) - (b || 7));
  return `每周${unique.map((day) => WEEKDAYS[day]).join('、')}`;
}

function parseStep(field: string, min: number, max: number): number | null {
  const match = /^\*\/(\d+)$/.exec(field);
  if (!match?.[1]) return null;
  const step = Number(match[1]);
  if (!Number.isInteger(step) || step < min || step > max) return null;
  return step;
}

/**
 * 五段 cron 的中文说明，例如 `0 9 * * *` 是“每天 09:00”。只认常见写法（每天、工作日、每周几、每月几号、
 * 每隔几分钟或几小时）；认不出的原样返回，由界面显示 cron 文本。
 */
export function describeCron(cron: string | null): string {
  if (!cron) return '';
  const text = cron.trim();
  const fields = text.split(/\s+/);
  if (fields.length !== 5) return text;
  const [minute, hour, day, month, week] = fields;
  if (!minute || !hour || !day || !month || !week) return text;
  if (month !== '*') return text;

  if (hour === '*' && day === '*' && week === '*') {
    if (minute === '*') return '每分钟';
    const step = parseStep(minute, 1, 59);
    if (step !== null) return `每 ${step} 分钟`;
    if (number.test(minute) && Number(minute) < 60)
      return Number(minute) === 0
        ? '每小时整点'
        : `每小时第 ${Number(minute)} 分`;
    return text;
  }
  const hourStep = parseStep(hour, 1, 23);
  if (
    hourStep !== null &&
    number.test(minute) &&
    Number(minute) <= 59 &&
    day === '*' &&
    week === '*'
  )
    return Number(minute) === 0
      ? `每 ${hourStep} 小时`
      : `每 ${hourStep} 小时，第 ${Number(minute)} 分`;

  const at = clockText(minute, hour);
  if (!at) return text;
  if (day === '*' && week === '*') return `每天 ${at}`;
  if (day === '*') {
    const weekdays = weekdayText(week);
    return weekdays ? `${weekdays} ${at}` : text;
  }
  if (week === '*' && number.test(day) && Number(day) >= 1 && Number(day) <= 31)
    return `每月 ${Number(day)} 日 ${at}`;
  return text;
}
