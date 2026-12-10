import type { ReactNode } from 'react';
import type { Label, ForgeUser } from '../../lib/upstreamApi';
import { styleForLabel } from './labelStyle';
import { RelativeTime } from '../RelativeTime';
import './RowMeta.css';

interface RowMetaProps {
  author: string;
  beforeTime?: ReactNode;
  timeLink?: ReactNode;
  updatedAt: string;
  labels?: Label[] | null;
  assignees?: ForgeUser[] | null;
  badges?: ReactNode;
}

/**
 * Shared metadata for PR and issue rows, with forge labels directly
 * below the title and author and timestamp kept together.
 */
export function RowMeta({ author, beforeTime, timeLink, updatedAt, labels, assignees, badges }: RowMetaProps) {
  return (
    <div className="oc-upstream-row-meta">
      {labels && labels.length > 0 ? (
        <span className="oc-upstream-row-labels">
          {labels.map((l) => (
            <span
              key={l.name}
              className="oc-upstream-row-label"
              style={styleForLabel(l.color)}
              title={l.name}
            >
              {l.name}
            </span>
          ))}
        </span>
      ) : null}
      {badges}
      <span className="oc-upstream-row-attribution">
        <span className="oc-upstream-row-author">by {author}</span>
        <span className="oc-upstream-row-time-group">
          {beforeTime}
          <span className="oc-upstream-row-time">
            {timeLink}
            <RelativeTime iso={updatedAt} />
          </span>
        </span>
        {assignees && assignees.length > 0 ? (
          <span className="oc-upstream-row-assignees">
            {assignees.slice(0, 3).map((u) => (
              <span key={u.login} className="oc-upstream-row-assignee" title={u.login}>
                {initials(u.login)}
              </span>
            ))}
            {assignees.length > 3 && (
              <span className="oc-upstream-row-assignee-more">+{assignees.length - 3}</span>
            )}
          </span>
        ) : null}
      </span>
    </div>
  );
}

function initials(login: string): string {
  if (!login) return '?';
  const cleaned = login.replace(/[^a-zA-Z0-9]/g, '');
  if (cleaned.length <= 2) return cleaned.toUpperCase();
  return (cleaned[0] + cleaned[cleaned.length - 1]).toUpperCase();
}
