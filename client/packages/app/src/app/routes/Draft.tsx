import { useParams } from 'react-router';

import { ConnectionBanner, useConnectionEntry } from '@/features/connection';
import { DraftView } from '@/features/session';

export default function DraftRoute() {
  const { connectionId } = useParams();
  const entry = useConnectionEntry(connectionId);
  if (!entry) return null;
  return (
    <DraftView
      key={entry.id}
      entry={entry}
      banner={<ConnectionBanner entry={entry} />}
    />
  );
}
