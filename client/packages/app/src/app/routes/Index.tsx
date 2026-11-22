import { NewSessionView } from '@/features/session';

/** 空路由是新会话：写第一句就建一个会话。 */
export default function IndexRoute() {
  return <NewSessionView />;
}
