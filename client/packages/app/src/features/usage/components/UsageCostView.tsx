import type { UsageReport } from '../model/usage-types';

import { UsageTelemetryView } from './UsageTelemetryView';

export interface UsageCostViewProps {
  report: UsageReport;
}

/** Usage 费用视角：像素级对照 T3 Code Cost 看板并集成活跃度热力图。 */
export function UsageCostView({ report }: UsageCostViewProps) {
  return <UsageTelemetryView mode="cost" report={report} />;
}
