import type { UsageReport } from '../model/usage-types';

import { UsageTelemetryView } from './UsageTelemetryView';

export interface UsageTokensViewProps {
  report: UsageReport;
}

/** Usage Tokens 视角：像素级对照 T3 Code Tokens 看板并集成活跃度热力图。 */
export function UsageTokensView({ report }: UsageTokensViewProps) {
  return <UsageTelemetryView mode="tokens" report={report} />;
}
