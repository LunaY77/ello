import { Navigate, useParams } from 'react-router';

import { isMemoryTab, paths } from '@/config/paths';
import { MemoryView } from '@/features/memory';

/** 记忆的一页；未知的页回到记忆列表。 */
export default function MemoryRoute() {
  const { tab } = useParams();
  if (!isMemoryTab(tab))
    return <Navigate to={paths.memory.getHref()} replace />;
  return <MemoryView tab={tab} />;
}
