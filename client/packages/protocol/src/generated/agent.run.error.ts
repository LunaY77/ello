/**
 * 对 Client、日志和监控稳定的五位错误码：A 通用、B Ello 业务、C 外部系统。
 */
export type ErrorCode =
  | 'A0001'
  | 'A0002'
  | 'A0003'
  | 'A0004'
  | 'A0005'
  | 'A0006'
  | 'A0007'
  | 'A0008'
  | 'A0009'
  | 'B2001'
  | 'B2002'
  | 'B2003'
  | 'B2004'
  | 'B2005'
  | 'B2006'
  | 'B2007'
  | 'B2008'
  | 'B2009'
  | 'B2010'
  | 'B2011'
  | 'B2101'
  | 'B2102'
  | 'B2103'
  | 'B2201'
  | 'B2202'
  | 'B2203'
  | 'C1001'
  | 'C1002'
  | 'C1003'
  | 'C1004';
export type Kind = 'agent.run.error';
export type Message = string;
export type RunId = string;

/**
 * 已接受的运行以错误或取消结束。
 */
export interface RunError {
  code: ErrorCode;
  kind: Kind;
  message: Message;
  run_id: RunId;
}
