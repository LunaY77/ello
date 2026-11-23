import { useParams } from 'react-router';

import { MemoryTopicView } from '@/features/memory';

/** 一条记忆。 */
export default function MemoryTopicRoute() {
  const { name } = useParams();
  return <MemoryTopicView key={name} name={name ?? ''} />;
}
