export interface BotAvatarPreset {
  id: string;
  key: string;
  label: { zh: string; en: string };
  src: string;
}

function svgDataUri(svg: string): string {
  return `data:image/svg+xml;utf8,${encodeURIComponent(svg.replace(/\s+/g, ' ').trim())}`;
}

/**
 * 内置 Bot 矢量插画头像（参考 Orca 风格：柔和底色 + 鲜明圆润的卡通吉祥物）。
 * 纯离线 data URI，不依赖外部网络，且在 Retina 屏幕保持锐利。
 */
export const BOT_AVATAR_PRESETS: readonly BotAvatarPreset[] = [
  {
    id: 'turtle',
    key: 'preset:turtle',
    label: { zh: '小海龟', en: 'Turtle' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#BCE3FA"/>
        <ellipse cx="32" cy="49" rx="22" ry="12" fill="#2A6B5F"/>
        <path d="M12 48 C14 27 50 27 52 48 Z" fill="#3B8B77"/>
        <path d="M22 33 L32 29 L42 33 L39 43 L25 43 Z" fill="#2C6E5F" opacity="0.55"/>
        <ellipse cx="44" cy="37" rx="13" ry="11" fill="#F4DF9B"/>
        <ellipse cx="22" cy="50" rx="8" ry="6" fill="#ECD388"/>
        <ellipse cx="48" cy="51" rx="8" ry="6" fill="#ECD388"/>
        <circle cx="40" cy="36" r="2.2" fill="#1E293B"/>
        <circle cx="49" cy="36" r="2.2" fill="#1E293B"/>
        <circle cx="40.7" cy="35.2" r="0.7" fill="#FFFFFF"/>
        <circle cx="49.7" cy="35.2" r="0.7" fill="#FFFFFF"/>
        <ellipse cx="37" cy="39.5" rx="2.2" ry="1.2" fill="#F4A29E" opacity="0.7"/>
        <ellipse cx="52" cy="39.5" rx="2.2" ry="1.2" fill="#F4A29E" opacity="0.7"/>
        <path d="M43 39.2 Q44.5 41 46 39.2" stroke="#1E293B" stroke-width="1.6" stroke-linecap="round" fill="none"/>
      </svg>
    `),
  },
  {
    id: 'owl',
    key: 'preset:owl',
    label: { zh: '猫头鹰', en: 'Owl' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#DDE6FF"/>
        <path d="M15 24 L21 12 L28 20 L36 20 L43 12 L49 24 C52 38 48 54 32 54 C16 54 12 38 15 24 Z" fill="#6B7BC9"/>
        <ellipse cx="32" cy="43" rx="13" ry="10" fill="#EEF2FF"/>
        <circle cx="24" cy="30" r="7.5" fill="#FFFFFF"/>
        <circle cx="40" cy="30" r="7.5" fill="#FFFFFF"/>
        <circle cx="25" cy="30" r="3.4" fill="#1E293B"/>
        <circle cx="39" cy="30" r="3.4" fill="#1E293B"/>
        <circle cx="26" cy="28.8" r="1.1" fill="#FFFFFF"/>
        <circle cx="40" cy="28.8" r="1.1" fill="#FFFFFF"/>
        <path d="M29 35 L32 39 L35 35 Z" fill="#F5B041"/>
        <path d="M25 44 Q32 47 39 44" stroke="#C5CEEE" stroke-width="2" stroke-linecap="round" fill="none"/>
      </svg>
    `),
  },
  {
    id: 'fox',
    key: 'preset:fox',
    label: { zh: '小狐狸', en: 'Fox' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#FCE4D6"/>
        <path d="M14 27 L16 11 L29 22 Z" fill="#E36F46"/>
        <path d="M50 27 L48 11 L35 22 Z" fill="#E36F46"/>
        <path d="M17 24 L18 15 L25 22 Z" fill="#FFF3EC"/>
        <path d="M47 24 L46 15 L39 22 Z" fill="#FFF3EC"/>
        <ellipse cx="32" cy="37" rx="20" ry="17" fill="#EC7A4F"/>
        <path d="M13 38 C17 34 25 36 32 45 C39 36 47 34 51 38 C49 48 41 54 32 54 C23 54 15 48 13 38 Z" fill="#FFF8F3"/>
        <circle cx="24" cy="35" r="2.4" fill="#1E293B"/>
        <circle cx="40" cy="35" r="2.4" fill="#1E293B"/>
        <circle cx="24.8" cy="34.1" r="0.8" fill="#FFFFFF"/>
        <circle cx="40.8" cy="34.1" r="0.8" fill="#FFFFFF"/>
        <ellipse cx="32" cy="41.5" rx="3" ry="2.2" fill="#1E293B"/>
        <path d="M29.5 45 Q32 47 34.5 45" stroke="#1E293B" stroke-width="1.5" stroke-linecap="round" fill="none"/>
      </svg>
    `),
  },
  {
    id: 'shiba',
    key: 'preset:shiba',
    label: { zh: '柴犬守卫', en: 'Shiba' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#D8F3E5"/>
        <path d="M15 26 L18 11 L28 21 Z" fill="#D9944A"/>
        <path d="M49 26 L46 11 L36 21 Z" fill="#D9944A"/>
        <ellipse cx="32" cy="38" rx="19" ry="16" fill="#E4A65D"/>
        <ellipse cx="32" cy="43" rx="14" ry="11" fill="#FFF7EB"/>
        <circle cx="25" cy="31" r="2.2" fill="#FFF7EB"/>
        <circle cx="39" cy="31" r="2.2" fill="#FFF7EB"/>
        <circle cx="24.5" cy="36.5" r="2.3" fill="#1E293B"/>
        <circle cx="39.5" cy="36.5" r="2.3" fill="#1E293B"/>
        <circle cx="25.2" cy="35.7" r="0.7" fill="#FFFFFF"/>
        <circle cx="40.2" cy="35.7" r="0.7" fill="#FFFFFF"/>
        <ellipse cx="32" cy="41" rx="2.8" ry="2" fill="#1E293B"/>
        <path d="M29 44.5 Q32 47 35 44.5" stroke="#1E293B" stroke-width="1.6" stroke-linecap="round" fill="none"/>
      </svg>
    `),
  },
  {
    id: 'cat',
    key: 'preset:cat',
    label: { zh: '蓝猫', en: 'Cat' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#E8E0FF"/>
        <path d="M14 29 L16 12 L28 22 Z" fill="#6F7694"/>
        <path d="M50 29 L48 12 L36 22 Z" fill="#6F7694"/>
        <path d="M17 25 L18 16 L24 22 Z" fill="#F2B8C6"/>
        <path d="M47 25 L46 16 L40 22 Z" fill="#F2B8C6"/>
        <ellipse cx="32" cy="38" rx="19" ry="16" fill="#8189A8"/>
        <ellipse cx="32" cy="44" rx="9" ry="6.5" fill="#F6F7FB"/>
        <circle cx="24" cy="36" r="2.6" fill="#1E293B"/>
        <circle cx="40" cy="36" r="2.6" fill="#1E293B"/>
        <circle cx="24.9" cy="35" r="0.9" fill="#FFFFFF"/>
        <circle cx="40.9" cy="35" r="0.9" fill="#FFFFFF"/>
        <path d="M30 41 L32 43 L34 41 Z" fill="#F28FA8"/>
        <path d="M28 45 Q30 47 32 44.5 Q34 47 36 45" stroke="#1E293B" stroke-width="1.5" stroke-linecap="round" fill="none"/>
      </svg>
    `),
  },
  {
    id: 'panda',
    key: 'preset:panda',
    label: { zh: '小熊猫', en: 'Panda' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#E2F4EA"/>
        <circle cx="18" cy="20" r="7" fill="#2A303C"/>
        <circle cx="46" cy="20" r="7" fill="#2A303C"/>
        <ellipse cx="32" cy="37" rx="19" ry="17" fill="#FFFFFF"/>
        <ellipse cx="23.5" cy="36" rx="5.2" ry="6.2" transform="rotate(-14 23.5 36)" fill="#2A303C"/>
        <ellipse cx="40.5" cy="36" rx="5.2" ry="6.2" transform="rotate(14 40.5 36)" fill="#2A303C"/>
        <circle cx="24.5" cy="35" r="1.6" fill="#FFFFFF"/>
        <circle cx="39.5" cy="35" r="1.6" fill="#FFFFFF"/>
        <ellipse cx="32" cy="41.5" rx="3" ry="2" fill="#2A303C"/>
        <path d="M29 45 Q32 47.5 35 45" stroke="#2A303C" stroke-width="1.5" stroke-linecap="round" fill="none"/>
      </svg>
    `),
  },
  {
    id: 'astronaut',
    key: 'preset:astronaut',
    label: { zh: '星际探索者', en: 'Explorer' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#1F2847"/>
        <circle cx="14" cy="14" r="1.4" fill="#CBD5FF"/>
        <circle cx="52" cy="16" r="1.8" fill="#FDE68A"/>
        <circle cx="50" cy="48" r="1.2" fill="#CBD5FF"/>
        <circle cx="32" cy="34" r="18" fill="#F1F5F9"/>
        <rect x="19" y="24" width="26" height="17" rx="8.5" fill="#313E6B"/>
        <path d="M23 28 Q27 25.5 31 27" stroke="#8CA4FF" stroke-width="2" stroke-linecap="round" fill="none"/>
        <circle cx="27" cy="33" r="2.1" fill="#7DD3FC"/>
        <circle cx="37" cy="33" r="2.1" fill="#7DD3FC"/>
        <path d="M29.5 36.5 Q32 38.2 34.5 36.5" stroke="#7DD3FC" stroke-width="1.6" stroke-linecap="round" fill="none"/>
      </svg>
    `),
  },
  {
    id: 'robot',
    key: 'preset:robot',
    label: { zh: '机甲助手', en: 'Bot' },
    src: svgDataUri(`
      <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
        <rect width="64" height="64" rx="14" fill="#D9E4FF"/>
        <line x1="32" y1="11" x2="32" y2="19" stroke="#5865E8" stroke-width="3" stroke-linecap="round"/>
        <circle cx="32" cy="10" r="3.5" fill="#5865E8"/>
        <rect x="14" y="19" width="36" height="30" rx="11" fill="#5865E8"/>
        <rect x="20" y="26" width="24" height="15" rx="6" fill="#1A2138"/>
        <circle cx="27" cy="33.5" r="2.8" fill="#52C48A"/>
        <circle cx="37" cy="33.5" r="2.8" fill="#52C48A"/>
        <rect x="26" y="44" width="12" height="2.6" rx="1.3" fill="#B8C2FF"/>
      </svg>
    `),
  },
];

const PRESET_MAP = new Map(BOT_AVATAR_PRESETS.map((p) => [p.key, p.src]));

/** 将 `preset:<id>` 或上传的 data/http URL 解析为可渲染的图片地址。 */
export function resolveBotAvatarSrc(avatar?: string): string | null {
  if (!avatar) return null;
  const preset = PRESET_MAP.get(avatar);
  if (preset) return preset;
  if (
    avatar.startsWith('data:image/') ||
    avatar.startsWith('http://') ||
    avatar.startsWith('https://') ||
    avatar.startsWith('blob:')
  ) {
    return avatar;
  }
  return null;
}
