import { LiveCommandStagePage } from '@/features/mission-control';

/** 唯一全局首页（`/`）：全局指挥舞台（拍板聚光灯 + 活跃协同编队 + 待命专家席位）。 */
export default function IndexRoute() {
  return <LiveCommandStagePage />;
}
