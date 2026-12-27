import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { MarkdownContent } from '../assistant/MarkdownText';
import type { ForgeUser, Label } from '../../lib/upstreamApi';
import { LaunchSplitButton } from './LaunchSplitButton';
import { OpenInBrowser } from './OpenInBrowser';
import { RowMeta } from './RowMeta';
import './ExpandableRow.css';

interface ExpandableRowProps {
  type: 'pr' | 'issue';
  number: number;
  title: string;
  body: string;
  author: string;
  status: string;
  updatedAt: string;
  labels?: Label[] | null;
  assignees?: ForgeUser[] | null;
  url: string;
  host: string;
  repo?: string;
  directory: string | undefined;
  remoteId: string;
  remote: string;
  crossFork: boolean;
  /** `directory` already has the PR's source branch checked out. */
  onBranch?: boolean;
  className?: string;
  /** Called as the row enters or leaves the viewport. */
  onVisibleChange?: (visible: boolean) => void;
  summaryPrefix?: ReactNode;
  summaryDescription?: string;
  summaryStatus?: ReactNode;
  sessionLinks?: ReactNode;
  detailBeforeBody?: ReactNode;
  detailAfterBody?: ReactNode;
}

export function ExpandableRow({
  type,
  number,
  title,
  body,
  author,
  status,
  updatedAt,
  labels,
  assignees,
  url,
  host,
  repo,
  directory,
  remoteId,
  remote,
  crossFork,
  onBranch,
  className = '',
  onVisibleChange,
  summaryPrefix,
  summaryDescription,
  summaryStatus,
  sessionLinks,
  detailBeforeBody,
  detailAfterBody,
}: ExpandableRowProps) {
  const [expanded, setExpanded] = useState(false);
  const rowId = `${type}-row-${number}`;
  const rowRef = useRef<HTMLLIElement>(null);
  const descriptionId = useId();
  const forgeLabel = `Open ${type === 'pr' ? 'PR' : 'issue'} #${number} on ${host} in a new tab`;
  const forgeLink = <OpenInBrowser url={url} label={forgeLabel} testId={`${rowId}-open`} />;

  useEffect(() => {
    const el = rowRef.current;
    if (!onVisibleChange || !el) return;
    // Without IntersectionObserver, treat the row as visible.
    if (typeof IntersectionObserver === 'undefined') {
      onVisibleChange(true);
      return;
    }
    const observer = new IntersectionObserver((entries) => {
      const entry = entries[entries.length - 1];
      if (entry) onVisibleChange(entry.isIntersecting);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [onVisibleChange]);

  return (
    <li
      className={`oc-upstream-row oc-upstream-row-${type}${expanded ? ' expanded' : ''}${className ? ` ${className}` : ''}`}
      data-testid={rowId}
      ref={rowRef}
    >
      <div className="oc-upstream-row-head">
        <button
          type="button"
          className="oc-upstream-row-summary"
          onClick={() => setExpanded((value) => !value)}
          aria-expanded={expanded}
          aria-describedby={summaryDescription ? descriptionId : undefined}
        >
          {summaryPrefix}
          <span className="oc-upstream-row-number">#{number}</span>
          <span className="oc-upstream-row-title" title={title}>{title}</span>
        </button>
        {summaryDescription && <span id={descriptionId} hidden>{summaryDescription}</span>}
        {type === 'issue' && forgeLink}
      </div>
      <RowMeta
        author={author}
        beforeTime={sessionLinks}
        timeLink={type === 'pr' ? forgeLink : undefined}
        updatedAt={updatedAt}
        labels={labels}
        assignees={assignees}
        badges={summaryStatus ?? <span className={`oc-upstream-status oc-upstream-status-${status}`}>{status}</span>}
      />
      {expanded && (
        <div className="oc-upstream-row-detail" data-testid={`${type}-detail-${number}`}>
          <a className="oc-upstream-row-link" href={url} target="_blank" rel="noreferrer noopener">
            View on {host}
          </a>
          {detailBeforeBody}
          <div className="oc-upstream-row-body oc-md">
            {body ? (
              <MarkdownContent text={body} />
            ) : (
              <em>No description.</em>
            )}
          </div>
          {detailAfterBody}
          <LaunchSplitButton
            repository={host && repo ? { host, repo } : undefined}
            directory={directory}
            remoteId={remoteId}
            remote={remote}
            type={type}
            number={number}
            crossFork={crossFork}
            onBranch={onBranch}
            open={status === 'open' || status === 'draft'}
          />
        </div>
      )}
    </li>
  );
}
