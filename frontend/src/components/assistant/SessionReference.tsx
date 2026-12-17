import type { ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { sessionApi } from '../../lib/api.sessions';
import { cleanTitle } from '../../lib/format';
import { sessionReferencePath, sessionReferences } from '../../lib/sessionReferences';

export function SessionReference({ id, children }: { id: string; children?: ReactNode }) {
  const { data: title } = useQuery({
    queryKey: ['session-reference-title', id],
    // Let the hub resolve the referenced owner, not the current conversation's
    // platform. A peek doesn't open the target or mark it as read.
    queryFn: async ({ signal }) => cleanTitle((await sessionApi.session(id, 1, 0, signal)).session?.title) || 'Untitled',
    staleTime: 60_000,
    retry: false,
  });
  if (title === undefined) return children ?? id;
  return <Link to={sessionReferencePath(id)} title={id}>{title}</Link>;
}

export function SessionReferenceText({ text, enabled }: { text: string; enabled: boolean }): ReactNode {
  if (!enabled) return text;
  const parts: ReactNode[] = [];
  let end = 0;
  for (const { id, index } of sessionReferences(text)) {
    parts.push(text.slice(end, index), <SessionReference key={index} id={id} />);
    end = index + id.length;
  }
  return end ? [...parts, text.slice(end)] : text;
}
