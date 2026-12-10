import type { ApiTransport } from '../transport';
import type {
  CreateTerminalRequest,
  DeleteTerminalResponse,
  ResizeTerminalRequest,
  SignalTerminalRequest,
  SignalTerminalResponse,
  StreamTicket,
  TerminalListResponse,
  TerminalSnapshot,
} from '../types';

/**
 * 工作区 PTY 终端生命周期与一次性票据 WebSocket 地址构造接口。
 */
export function createTerminalsApi(
  transport: ApiTransport,
  issueStreamTicket: (signal?: AbortSignal) => Promise<StreamTicket>,
) {
  return {
    listWorktreeTerminals: (
      wid: string,
      includeExited = false,
      signal?: AbortSignal,
    ): Promise<TerminalListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/worktrees/{wid}/terminals', {
          params: { path: { wid }, query: { include_exited: includeExited } },
          signal,
        }),
      );
    },

    createWorktreeTerminal: (
      wid: string,
      body: Partial<CreateTerminalRequest> = {},
      signal?: AbortSignal,
    ): Promise<TerminalSnapshot> => {
      return transport.unwrap(
        transport.client.POST('/v1/worktrees/{wid}/terminals', {
          params: { path: { wid } },
          body: {
            cols: body.cols ?? 100,
            rows: body.rows ?? 28,
            cwd: body.cwd ?? null,
            shell: body.shell ?? null,
            title: body.title ?? null,
          },
          signal,
        }),
      );
    },

    deleteTerminal: (
      tid: string,
      signal?: AbortSignal,
    ): Promise<DeleteTerminalResponse> => {
      return transport.unwrap(
        transport.client.DELETE('/v1/terminals/{tid}', {
          params: { path: { tid } },
          signal,
        }),
      );
    },

    resizeTerminal: (
      tid: string,
      body: ResizeTerminalRequest,
      signal?: AbortSignal,
    ): Promise<TerminalSnapshot> => {
      return transport.unwrap(
        transport.client.POST('/v1/terminals/{tid}/resize', {
          params: { path: { tid } },
          body,
          signal,
        }),
      );
    },

    signalTerminal: (
      tid: string,
      body: SignalTerminalRequest,
      signal?: AbortSignal,
    ): Promise<SignalTerminalResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/terminals/{tid}/signal', {
          params: { path: { tid } },
          body,
          signal,
        }),
      );
    },

    /** 签发 30s 一次性短票据并构造真 PTY WebSocket 地址（绝不在 URL 暴露长期 Bearer Token）。 */
    buildTerminalWsUrl: async (
      tid: string,
      signal?: AbortSignal,
    ): Promise<string> => {
      const { ticket } = await issueStreamTicket(signal);
      const wsBase = transport.baseUrl
        .replace(/^http:/i, 'ws:')
        .replace(/^https:/i, 'wss:');
      return `${wsBase}/v1/terminals/${encodeURIComponent(tid)}/ws?ticket=${encodeURIComponent(ticket)}`;
    },
  };
}

export type TerminalsApi = ReturnType<typeof createTerminalsApi>;
