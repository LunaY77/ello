export {
  clearAvatarHueCache,
  extractDominantHueFromRgba,
  getAvatarHueCacheSize,
  getAvatarHueInFlightSize,
  getAvatarHueSync,
  hashAvatarRef,
  MAX_AVATAR_HUE_CACHE_SIZE,
  NEUTRAL_AVATAR_HUE,
  resolveAvatarHue,
  type AvatarHue,
  type AvatarPixelSampler,
  type ResolveAvatarHueOptions,
} from './avatar-hue';
export {
  BOT_AVATAR_PRESETS,
  getBotAvatarPreset,
  normalizeBotAvatarPresetKey,
  resolveBotAvatarPresetKeyWithFallback,
  resolveBotAvatarSrc,
  resolveBotAvatarWithFallback,
  type BotAvatarPreset,
} from './avatar-presets';
export {
  ALLOWED_AVATAR_MIME_TYPES,
  AVATAR_ACCEPT_ATTR,
  isAllowedAvatarMime,
  MAX_AVATAR_BYTES,
  sanitizeAvatarRef,
  sanitizeAvatarStorageRef,
  type SafeAvatarUrl,
} from './avatar-ref';
export {
  AntigravityBrandIcon,
  BotAvatar,
  BotIconGlyph,
  ClaudeBrandIcon,
  CodexBrandIcon,
  HarnessIcon,
  type BotAvatarSize,
  type BrandIconProps,
} from './BotAvatar';
