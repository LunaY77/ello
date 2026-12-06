import { HomeView } from '@/features/home';

/** 显式新建画布路由（/new）：永不触发冷启动恢复重定向。 */
export default function NewChatRoute() {
  return <HomeView explicitNew />;
}
