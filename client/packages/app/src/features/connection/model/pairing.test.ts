import { describe, expect, it } from 'vitest';

import {
  b64urlDecodeNoPad,
  b64urlEncodeNoPad,
  buildPairingExchangeMessage,
  computePublicKeyFingerprint,
  exchangePairingLink,
  generatePairingChallenge,
  PairingVerificationError,
  parsePairingUri,
  sha256Hex,
  verifyPairingExchangeResponse,
} from './pairing';
import { encodeQrMatrix } from './qr-svg';

import type { PairingExchangeResponse } from '@/lib/api';

async function generateEd25519Identity(): Promise<{
  publicKey: CryptoKey;
  privateKey: CryptoKey;
  serverPublicKeyB64: string;
  fingerprint: string;
}> {
  const keyPair = await crypto.subtle.generateKey({ name: 'Ed25519' }, true, [
    'sign',
    'verify',
  ]);
  const rawPub = new Uint8Array(
    await crypto.subtle.exportKey('raw', keyPair.publicKey),
  );
  const serverPublicKeyB64 = b64urlEncodeNoPad(rawPub);
  const fingerprint = await computePublicKeyFingerprint(rawPub);
  return {
    publicKey: keyPair.publicKey,
    privateKey: keyPair.privateKey,
    serverPublicKeyB64,
    fingerprint,
  };
}

function makePairingUri(params: {
  endpoint?: string;
  code?: string;
  fp?: string;
  role?: 'u' | 'n';
  exp?: number;
  mode?: string;
}): string {
  const endpoint = params.endpoint ?? 'http://100.64.12.8:8765';
  const encodedEndpoint = b64urlEncodeNoPad(new TextEncoder().encode(endpoint));
  const code = params.code ?? generatePairingChallenge();
  const fp = params.fp ?? '8aF9c2E1xYw';
  const role = params.role ?? 'u';
  const exp = params.exp ?? Math.floor(Date.now() / 1000) + 300;
  let uri = `ello://pair?v=1&e=${encodedEndpoint}&c=${code}&fp=${fp}&r=${role}&x=${exp}`;
  if (params.mode) uri += `&m=${params.mode}`;
  return uri;
}

describe('RFC-3A pairing URI parser & WebCrypto Ed25519 verification', () => {
  it('parses valid direct and relay pairing URIs and rejects malformed, non-allowed, or expired links locally', () => {
    const now = 1_800_000_000;
    const code = generatePairingChallenge();
    const validUri = makePairingUri({
      endpoint: 'http://100.64.12.8:8765/',
      code,
      fp: '8aF9c2E1xYw',
      role: 'u',
      exp: now + 180,
    });
    const parsed = parsePairingUri(validUri, now);
    expect(parsed.ok).toBe(true);
    if (!parsed.ok) throw new Error('expected ok');
    expect(parsed.data).toMatchObject({
      version: '1',
      endpoint: 'http://100.64.12.8:8765',
      code,
      fingerprint: '8aF9c2E1xYw',
      role: 'ui_client',
      expiresUnix: now + 180,
      transportHint: 'direct',
      expired: false,
    });

    const nodeRelay = parsePairingUri(
      makePairingUri({
        endpoint: 'https://brain.example.com',
        role: 'n',
        exp: now + 60,
        mode: 'r',
      }),
      now,
    );
    expect(nodeRelay.ok).toBe(true);
    if (nodeRelay.ok) {
      expect(nodeRelay.data.role).toBe('execution_node');
      expect(nodeRelay.data.transportHint).toBe('relay');
    }

    // 过期链接本地预检直接拦截
    const expired = parsePairingUri(makePairingUri({ exp: now - 1 }), now);
    expect(expired).toMatchObject({ ok: false, code: 'expired' });

    // 不可信公网明文 HTTP 端点拦截
    const badEndpoint = parsePairingUri(
      makePairingUri({
        endpoint: 'http://evil.example.com:8765',
        exp: now + 60,
      }),
      now,
    );
    expect(badEndpoint).toMatchObject({ ok: false, code: 'invalid_endpoint' });

    // 非法格式与错误版本拦截
    expect(parsePairingUri('https://example.com', now)).toMatchObject({
      ok: false,
      code: 'invalid_format',
    });
    expect(parsePairingUri(validUri.replace('v=1', 'v=2'), now)).toMatchObject({
      ok: false,
      code: 'unsupported_version',
    });
  });

  it('generates 128-bit base64url challenge and enforces strict no-pad decoding', () => {
    const challenge = generatePairingChallenge();
    expect(challenge).toMatch(/^[A-Za-z0-9_-]{22}$/);
    const decoded = b64urlDecodeNoPad(challenge);
    expect(decoded).not.toBeNull();
    expect(decoded?.byteLength).toBe(16);
    // 带 padding 的非规范串拒绝
    expect(b64urlDecodeNoPad(`${challenge}==`)).toBeNull();
  });

  it('verifies authentic Ed25519 challenge signature and rejects tampered fingerprint or signature', async () => {
    const identity = await generateEd25519Identity();
    const challenge = generatePairingChallenge();
    const code = generatePairingChallenge();
    const serverId = 'srv_01TESTSERVER';
    const deviceId = 'dev_01TESTDEVICE';
    const codeSha256Hex = await sha256Hex(code);
    const msg = buildPairingExchangeMessage({
      challenge,
      serverId,
      deviceId,
      codeSha256Hex,
    });
    const rawSig = new Uint8Array(
      await crypto.subtle.sign('Ed25519', identity.privateKey, msg),
    );
    const challengeSignature = b64urlEncodeNoPad(rawSig);

    const response: PairingExchangeResponse = {
      device_id: deviceId,
      device_token: 'ello_dev_01TESTDEVICE.secret',
      role: 'ui_client',
      scopes: ['api:read', 'api:write'],
      server_id: serverId,
      server_name: 'Windows 主脑',
      server_public_key: identity.serverPublicKeyB64,
      server_fingerprint: identity.fingerprint,
      challenge_signature: challengeSignature,
    };

    // 正例：真实 Ed25519 签名校验通过
    await expect(
      verifyPairingExchangeResponse({
        response,
        expectedFingerprint: identity.fingerprint,
        challenge,
        code,
        expectedRole: 'ui_client',
      }),
    ).resolves.toBeUndefined();

    // 反例 1：篡改 URI fp（中间人替换公钥）
    await expect(
      verifyPairingExchangeResponse({
        response,
        expectedFingerprint: 'AAAAAAAAAAA',
        challenge,
        code,
        expectedRole: 'ui_client',
      }),
    ).rejects.toThrow(PairingVerificationError);

    // 反例 2：篡改签名任一字节
    const badSigBytes = new Uint8Array(rawSig);
    badSigBytes[0] = ((badSigBytes[0] ?? 0) ^ 0xff) & 0xff;
    await expect(
      verifyPairingExchangeResponse({
        response: {
          ...response,
          challenge_signature: b64urlEncodeNoPad(badSigBytes),
        },
        expectedFingerprint: identity.fingerprint,
        challenge,
        code,
        expectedRole: 'ui_client',
      }),
    ).rejects.toMatchObject({ reason: 'signature_invalid' });

    // 反例 3：服务端篡改 challenge（重放旧签名）
    await expect(
      verifyPairingExchangeResponse({
        response,
        expectedFingerprint: identity.fingerprint,
        challenge: generatePairingChallenge(),
        code,
        expectedRole: 'ui_client',
      }),
    ).rejects.toMatchObject({ reason: 'signature_invalid' });
  });

  it('executes full exchangePairingLink roundtrip with Ed25519 verification', async () => {
    const identity = await generateEd25519Identity();
    const code = generatePairingChallenge();
    const parsed = parsePairingUri(
      makePairingUri({
        endpoint: 'http://100.64.12.8:8765',
        code,
        fp: identity.fingerprint,
        role: 'u',
      }),
    );
    expect(parsed.ok).toBe(true);
    if (!parsed.ok) throw new Error('expected valid parsed uri');

    const mockFetch: typeof fetch = async (_input, init) => {
      const rawBody = typeof init?.body === 'string' ? init.body : '{}';
      const reqBody = JSON.parse(rawBody) as {
        code: string;
        challenge: string;
      };
      const serverId = 'srv_win_01';
      const deviceId = 'dev_mac_01';
      const msg = buildPairingExchangeMessage({
        challenge: reqBody.challenge,
        serverId,
        deviceId,
        codeSha256Hex: await sha256Hex(reqBody.code),
      });
      const sig = new Uint8Array(
        await crypto.subtle.sign('Ed25519', identity.privateKey, msg),
      );
      const body: PairingExchangeResponse = {
        device_id: deviceId,
        device_token: 'ello_dev_01MAC.supersecret',
        role: 'ui_client',
        scopes: ['api:read', 'api:write'],
        server_id: serverId,
        server_name: 'Windows 主脑',
        server_public_key: identity.serverPublicKeyB64,
        server_fingerprint: identity.fingerprint,
        challenge_signature: b64urlEncodeNoPad(sig),
      };
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      });
    };

    const result = await exchangePairingLink({
      parsed: parsed.data,
      platform: 'macos',
      deviceName: 'Mac 桌面端',
      fetchImpl: mockFetch,
    });
    expect(result.server_name).toBe('Windows 主脑');
    expect(result.device_id).toBe('dev_mac_01');
  });

  it('encodes pairing URI into a standards-compliant QR matrix with finder patterns and crisp SVG path', () => {
    const uri = makePairingUri({
      endpoint: 'http://100.64.12.8:8765',
      fp: '8aF9c2E1xYw',
      role: 'u',
    });
    const qr = encodeQrMatrix(uri);
    expect(qr.version).toBeGreaterThanOrEqual(5);
    expect(qr.size).toBe(17 + qr.version * 4);
    expect(qr.modules).toHaveLength(qr.size);
    // 左上、右上、左下 3 个 7x7 定位标中心均为暗点
    expect(qr.modules[3]?.[3]).toBe(true);
    expect(qr.modules[3]?.[qr.size - 4]).toBe(true);
    expect(qr.modules[qr.size - 4]?.[3]).toBe(true);
    // 分隔符白边为亮点
    expect(qr.modules[7]?.[0]).toBe(false);
    expect(qr.modules[0]?.[7]).toBe(false);
    // 固定暗点 (4*V + 9, 8)
    expect(qr.modules[4 * qr.version + 9]?.[8]).toBe(true);
    expect(qr.svgPath.startsWith('M')).toBe(true);
    // 确定性输出
    expect(encodeQrMatrix(uri).svgPath).toBe(qr.svgPath);
  });
});
