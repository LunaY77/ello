import {
  ApiClient,
  isAllowedBaseUrl,
  normalizeBaseUrl,
  type DevicePlatform,
  type DeviceRole,
  type Fetch,
  type PairingExchangeResponse,
  type PairingTransportHint,
} from '@/lib/api';
import { createProxyFetch, isElectronDesktop } from '@/lib/desktop';
import { pickText, type Locale, type LocalizedText } from '@/lib/i18n';
import { isMac } from '@/lib/platform';

const PAIRING_VERIFY_FAILED: LocalizedText = {
  zh: '主脑身份校验未通过',
  en: 'Server identity verification failed',
};
const PAIRING_INVALID_FORMAT: LocalizedText = {
  zh: '链接格式无效',
  en: 'Invalid pairing link format',
};
const PAIRING_UNSUPPORTED_VERSION: LocalizedText = {
  zh: '不支持的配对链接版本',
  en: 'Unsupported pairing link version',
};
const PAIRING_INVALID_ENDPOINT: LocalizedText = {
  zh: '配对链接中的服务地址不受支持',
  en: 'Unsupported server address in pairing link',
};
const PAIRING_EXPIRED: LocalizedText = {
  zh: '配对码已过期',
  en: 'Pairing code has expired',
};
const PAIRING_ROLE_MISMATCH: LocalizedText = {
  zh: '主脑返回的设备角色与配对链接不一致',
  en: 'Device role returned by server does not match the pairing link',
};
const PAIRING_NODE_LINK_ONLY: LocalizedText = {
  zh: '此配对链接仅用于执行节点，请生成客户端配对链接',
  en: 'This pairing link is for execution nodes only; generate a client pairing link instead',
};

const PAIRING_EXCHANGE_SIGN_PREFIX = 'pairing_exchange_v1';
const URLSAFE_B64_NOPAD_RE = /^[A-Za-z0-9_-]+$/;
const PAIRING_CODE_RE = /^[A-Za-z0-9_-]{22}$/;
const FINGERPRINT_RE = /^[A-Za-z0-9_-]{11}$/;

/** 解析后的 `ello://pair?v=1&...` 配对短链接结构体。 */
export interface ParsedPairingUri {
  version: '1';
  endpoint: string;
  code: string;
  fingerprint: string;
  role: DeviceRole;
  expiresUnix: number;
  transportHint: PairingTransportHint;
  expired: boolean;
}

export type PairingParseErrorCode =
  'invalid_format' | 'unsupported_version' | 'invalid_endpoint' | 'expired';

export type PairingParseResult =
  | { ok: true; data: ParsedPairingUri }
  | { ok: false; code: PairingParseErrorCode; message: string };

/** 主脑 Ed25519 公钥指纹或挑战签名校验未通过时的结构化异常。 */
export class PairingVerificationError extends Error {
  readonly reason:
    | 'fingerprint_mismatch'
    | 'signature_invalid'
    | 'malformed_response'
    | 'role_mismatch'
    | 'expired';

  constructor(
    reason:
      | 'fingerprint_mismatch'
      | 'signature_invalid'
      | 'malformed_response'
      | 'role_mismatch'
      | 'expired',
    message?: string,
    locale: Locale = 'zh-CN',
  ) {
    super(message ?? pickText(locale, PAIRING_VERIFY_FAILED));
    this.name = 'PairingVerificationError';
    this.reason = reason;
  }
}

/** 将字节数组编码为无 `=` 填充的 URL-safe Base64 字符串（与后端 `b64url_encode_nopad` 1:1 对齐）。 */
export function b64urlEncodeNoPad(bytes: Uint8Array): string {
  let binary = '';
  for (let i = 0; i < bytes.length; i += 1) {
    binary += String.fromCharCode(bytes[i] ?? 0);
  }
  return btoa(binary)
    .replace(/\+/g, '-')
    .replace(/\//g, '_')
    .replace(/=+$/, '');
}

/** 严格解码无填充 URL-safe Base64 字符串；含非法字符或非规范末尾比特时返回 null（anti-malleability）。 */
export function b64urlDecodeNoPad(
  value: string,
): Uint8Array<ArrayBuffer> | null {
  if (!value || !URLSAFE_B64_NOPAD_RE.test(value)) {
    return null;
  }
  const padLen = (4 - (value.length % 4)) % 4;
  if (padLen === 3) {
    return null;
  }
  const standard =
    value.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat(padLen);
  let binary: string;
  try {
    binary = atob(standard);
  } catch {
    return null;
  }
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  if (b64urlEncodeNoPad(bytes) !== value) {
    return null;
  }
  return bytes;
}

/** 使用 Web Crypto API 生成严格 128-bit（16 字节）无填充 `base64url` 随机挑战串（22 字符）。 */
export function generatePairingChallenge(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return b64urlEncodeNoPad(bytes);
}

/** 计算字节序列的 SHA-256 十六进制摘要（小写 64 字符）。 */
export async function sha256Hex(text: string): Promise<string> {
  const encoded = new TextEncoder().encode(text);
  const digest = await crypto.subtle.digest('SHA-256', encoded);
  const bytes = new Uint8Array(digest);
  let hex = '';
  for (let i = 0; i < bytes.length; i += 1) {
    hex += (bytes[i] ?? 0).toString(16).padStart(2, '0');
  }
  return hex;
}

/** 计算 32 字节 Ed25519 原始公钥的 SHA-256 前 64-bit（8 字节）无填充 `base64url` 指纹（11 字符）。 */
export async function computePublicKeyFingerprint(
  rawPublicKey: Uint8Array<ArrayBuffer>,
): Promise<string> {
  if (rawPublicKey.byteLength !== 32) {
    throw new Error('Ed25519 raw public key must be exactly 32 bytes');
  }
  const digest = await crypto.subtle.digest('SHA-256', rawPublicKey);
  return b64urlEncodeNoPad(new Uint8Array(digest, 0, 8));
}

/** 构造与后端 `build_pairing_exchange_message` 1:1 一致的 Ed25519 挑战签名原文。 */
export function buildPairingExchangeMessage(params: {
  challenge: string;
  serverId: string;
  deviceId: string;
  codeSha256Hex: string;
}): Uint8Array<ArrayBuffer> {
  const payload = `${PAIRING_EXCHANGE_SIGN_PREFIX}|${params.challenge}|${params.serverId}|${params.deviceId}|${params.codeSha256Hex}`;
  const encoded = new TextEncoder().encode(payload);
  const buffer = new ArrayBuffer(encoded.byteLength);
  const view = new Uint8Array(buffer);
  view.set(encoded);
  return view;
}

/**
 * 解析并本地预检 `ello://pair?v=1&e=...&c=...&fp=...&r=<u|n>&x=<unix>[&m=r]` 配对链接。
 * 支持在点击连接前即时拦截非法格式、不支持版本、不可信端点及已过期配对码（`x <= now`）。
 */
export function parsePairingUri(
  rawUri: string,
  nowUnixSec: number = Math.floor(Date.now() / 1000),
  locale: Locale = 'zh-CN',
): PairingParseResult {
  const invalidFormat = (): PairingParseResult => ({
    ok: false,
    code: 'invalid_format',
    message: pickText(locale, PAIRING_INVALID_FORMAT),
  });
  const trimmed = rawUri.trim();
  if (!trimmed) {
    return invalidFormat();
  }

  // 解析 `ello://pair?...`（不依赖 WHATWG URL 对自定义 scheme host 差异行为）
  const match = /^ello:\/\/pair\/?\?(.+)$/i.exec(trimmed);
  if (!match?.[1]) {
    return invalidFormat();
  }

  const params = new URLSearchParams(match[1]);
  const version = params.get('v') ?? '';
  if (version !== '1') {
    return {
      ok: false,
      code: 'unsupported_version',
      message: pickText(locale, PAIRING_UNSUPPORTED_VERSION),
    };
  }

  const rawEndpointB64 = params.get('e') ?? '';
  const endpointBytes = b64urlDecodeNoPad(rawEndpointB64);
  if (!endpointBytes) {
    return invalidFormat();
  }
  let endpoint: string;
  try {
    endpoint = new TextDecoder('utf-8', { fatal: true })
      .decode(endpointBytes)
      .trim();
  } catch {
    return invalidFormat();
  }
  if (!endpoint || !isAllowedBaseUrl(endpoint)) {
    return {
      ok: false,
      code: 'invalid_endpoint',
      message: pickText(locale, PAIRING_INVALID_ENDPOINT),
    };
  }

  const code = params.get('c') ?? '';
  const codeBytes = PAIRING_CODE_RE.test(code) ? b64urlDecodeNoPad(code) : null;
  if (!codeBytes || codeBytes.byteLength !== 16) {
    return invalidFormat();
  }

  const fingerprint = params.get('fp') ?? '';
  if (!FINGERPRINT_RE.test(fingerprint) || !b64urlDecodeNoPad(fingerprint)) {
    return invalidFormat();
  }

  const roleCode = params.get('r') ?? '';
  const role: DeviceRole | null =
    roleCode === 'u' ? 'ui_client' : roleCode === 'n' ? 'execution_node' : null;
  if (!role) {
    return invalidFormat();
  }

  const rawExp = params.get('x') ?? '';
  if (!/^\d+$/.test(rawExp)) {
    return invalidFormat();
  }
  const expiresUnix = Number.parseInt(rawExp, 10);
  if (!Number.isSafeInteger(expiresUnix) || expiresUnix <= 0) {
    return invalidFormat();
  }

  const mode = params.get('m');
  let transportHint: PairingTransportHint;
  if (mode === null || mode === '' || mode === 'd') {
    transportHint = 'direct';
  } else if (mode === 'r') {
    transportHint = 'relay';
  } else {
    return invalidFormat();
  }

  const expired = expiresUnix <= nowUnixSec;
  if (expired) {
    return {
      ok: false,
      code: 'expired',
      message: pickText(locale, PAIRING_EXPIRED),
    };
  }

  return {
    ok: true,
    data: {
      version: '1',
      endpoint: normalizeBaseUrl(endpoint),
      code,
      fingerprint,
      role,
      expiresUnix,
      transportHint,
      expired,
    },
  };
}

/**
 * 客户端防中间人冒充校验：
 * 1. 解码 32 字节 Ed25519 原始公钥与 64 字节签名；
 * 2. 强制核验 `SHA-256(server_public_key)[:8]` 的无填充 `base64url` 等于配对 URI 内嵌的 `fp`；
 * 3. 使用标准 Web Crypto API Ed25519 验签 `pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>`。
 */
export async function verifyPairingExchangeResponse(params: {
  response: PairingExchangeResponse;
  expectedFingerprint: string;
  challenge: string;
  code: string;
  expectedRole?: DeviceRole;
  locale?: Locale;
}): Promise<void> {
  const {
    response,
    expectedFingerprint,
    challenge,
    code,
    expectedRole,
    locale = 'zh-CN',
  } = params;
  if (expectedRole && response.role !== expectedRole) {
    throw new PairingVerificationError(
      'role_mismatch',
      pickText(locale, PAIRING_ROLE_MISMATCH),
      locale,
    );
  }

  const rawPub = b64urlDecodeNoPad(response.server_public_key);
  const rawSig = b64urlDecodeNoPad(response.challenge_signature);
  if (
    !rawPub ||
    rawPub.byteLength !== 32 ||
    !rawSig ||
    rawSig.byteLength !== 64 ||
    !response.server_id ||
    !response.device_id ||
    !response.device_token
  ) {
    throw new PairingVerificationError('malformed_response', undefined, locale);
  }

  const computedFp = await computePublicKeyFingerprint(rawPub);
  if (
    computedFp !== expectedFingerprint ||
    response.server_fingerprint !== expectedFingerprint
  ) {
    throw new PairingVerificationError(
      'fingerprint_mismatch',
      undefined,
      locale,
    );
  }

  const codeSha256Hex = await sha256Hex(code);
  const message = buildPairingExchangeMessage({
    challenge,
    serverId: response.server_id,
    deviceId: response.device_id,
    codeSha256Hex,
  });

  let valid: boolean;
  try {
    const publicKey = await crypto.subtle.importKey(
      'raw',
      rawPub,
      { name: 'Ed25519' },
      false,
      ['verify'],
    );
    valid = await crypto.subtle.verify('Ed25519', publicKey, rawSig, message);
  } catch {
    valid = false;
  }

  if (!valid) {
    throw new PairingVerificationError('signature_invalid', undefined, locale);
  }
}

/** 识别当前客户端运行平台（供 `POST /v1/pairing/exchange` 上报 `platform` 与默认设备名）。 */
export function detectClientDevicePlatform(): DevicePlatform {
  if (!isElectronDesktop()) {
    return 'web';
  }
  const platform =
    typeof window !== 'undefined' ? window.elloDesktop?.platform : undefined;
  if (platform === 'darwin' || isMac()) return 'macos';
  if (platform === 'win32') return 'windows';
  return 'linux';
}

/** 为当前桌面/Web 客户端生成清晰默认设备展示名。 */
export function defaultClientDeviceName(
  platform: DevicePlatform,
  locale: Locale = 'zh-CN',
): string {
  switch (platform) {
    case 'macos':
      return pickText(locale, { zh: 'Mac 桌面端', en: 'Mac Desktop' });
    case 'windows':
      return pickText(locale, { zh: 'Windows 桌面端', en: 'Windows Desktop' });
    case 'linux':
      return pickText(locale, { zh: 'Linux 桌面端', en: 'Linux Desktop' });
    case 'android':
      return pickText(locale, { zh: 'Android 客户端', en: 'Android Client' });
    default:
      return pickText(locale, { zh: 'Web 客户端', en: 'Web Client' });
  }
}

export interface ExchangePairingLinkOptions {
  parsed: ParsedPairingUri;
  deviceName?: string;
  platform?: DevicePlatform;
  locale?: Locale;
  signal?: AbortSignal;
  fetchImpl?: Fetch;
  timeoutMs?: number;
}

/**
 * 执行完整客户端配对换发与 Ed25519 验签闭环：
 * 生成 128-bit `challenge` → 调用 `POST /v1/pairing/exchange`（Electron 下经主进程匿名代理）→
 * 严格核验 `fp` 与 Ed25519 挑战签名通过后才返回 `PairingExchangeResponse`。
 */
export async function exchangePairingLink(
  options: ExchangePairingLinkOptions,
): Promise<PairingExchangeResponse> {
  const {
    parsed,
    signal,
    fetchImpl,
    timeoutMs = 10_000,
    locale = 'zh-CN',
  } = options;
  if (parsed.role !== 'ui_client') {
    throw new PairingVerificationError(
      'role_mismatch',
      pickText(locale, PAIRING_NODE_LINK_ONLY),
      locale,
    );
  }
  if (parsed.expiresUnix <= Math.floor(Date.now() / 1000)) {
    throw new PairingVerificationError(
      'expired',
      pickText(locale, PAIRING_EXPIRED),
      locale,
    );
  }

  const platform = options.platform ?? detectClientDevicePlatform();
  const deviceName =
    options.deviceName?.trim() || defaultClientDeviceName(platform, locale);
  const challenge = generatePairingChallenge();

  const resolvedFetch: Fetch | undefined =
    fetchImpl ??
    (isElectronDesktop()
      ? createProxyFetch({
          source: 'paired',
          baseUrl: parsed.endpoint,
          anonymous: true,
          timeoutMs,
        })
      : undefined);

  const client = new ApiClient(
    {
      baseUrl: parsed.endpoint,
      token: '',
      timeoutMs,
    },
    resolvedFetch,
  );

  const response = await client.exchangePairingCode(
    {
      code: parsed.code,
      challenge,
      device_name: deviceName,
      platform,
    },
    signal,
  );

  await verifyPairingExchangeResponse({
    response,
    expectedFingerprint: parsed.fingerprint,
    challenge,
    code: parsed.code,
    expectedRole: 'ui_client',
    locale,
  });

  return response;
}
