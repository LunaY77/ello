export type * from './generated/protocol.js';
export type { BuiltinTools } from './generated/tools.js';
export { validate, type Validator } from './validate.js';
import type { ElloProtocol } from './generated/protocol.js';

export const PROTOCOL_VERSION = 1 as const;
export type Methods = ElloProtocol['methods'];
export type MethodName = keyof Methods;
export type Params<M extends MethodName> = Methods[M]['params'];
export type Result<M extends MethodName> = Methods[M]['result'];
export type Notifications = ElloProtocol['notifications'];
export type NotificationName = keyof Notifications;
