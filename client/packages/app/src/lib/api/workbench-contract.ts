/**
 * 工作台独立窄类型契约：
 * 覆盖 `POST /v1/workbench/ack` 与 `GET /v1/sessions/{sid}/visuals/{filename}`。
 */

export interface WorkbenchCommandAckRequest {
  command_id: string;
  status: 'layout_applied' | 'navigated' | 'ignored' | 'failed';
  detail?: string;
}

export interface WorkbenchCommandAckResponse {
  ok: boolean;
}

export interface SessionVisualPayload {
  filename: string;
  html: string;
  revision: string;
  has_local_images?: boolean;
  local_images?: Record<string, string>;
}
