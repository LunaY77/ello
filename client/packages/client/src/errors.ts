import type { ErrorInfo, MethodName } from '@ello/protocol';
import type { ConnectFailure } from './state/types.js';

/** Server 返回的 JSON-RPC 错误。分支只看 code 与 data。 */
export class RpcError extends Error {
  readonly code: ErrorInfo['code'];
  readonly data: ErrorInfo['data'];
  readonly method: MethodName;

  constructor(method: MethodName, error: ErrorInfo) {
    super(error.message);
    this.name = 'RpcError';
    this.code = error.code;
    this.data = error.data;
    this.method = method;
  }
}

/** 请求没有得到响应的 Client 侧原因。 */
export class ClientError extends Error {
  readonly kind: 'not_connected' | 'lost' | 'closed' | 'frame_too_large';

  constructor(kind: ClientError['kind']) {
    super(kind);
    this.name = 'ClientError';
    this.kind = kind;
  }
}

/** connect / retry 失败。 */
export class ConnectError extends Error {
  readonly failure: ConnectFailure;

  constructor(failure: ConnectFailure) {
    super(describeFailure(failure));
    this.name = 'ConnectError';
    this.failure = failure;
  }
}

function describeFailure(failure: ConnectFailure): string {
  switch (failure.kind) {
    case 'transport':
      return failure.code ? `${failure.code}: ${failure.message}` : failure.message;
    case 'closed':
      return `connection closed (${failure.code ?? 'no code'}) ${failure.reason}`.trim();
    case 'timeout':
      return 'connection timed out';
    case 'rejected':
      return `${failure.error.code}: ${failure.error.message}`;
    case 'protocol':
      return failure.message;
  }
}
