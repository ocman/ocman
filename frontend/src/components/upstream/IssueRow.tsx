import type { Issue } from '../../lib/upstreamApi';
import { applyForgeIssueStatus, useForgeStatus } from '../../lib/forgeItemStatus';
import { ExpandableRow } from './ExpandableRow';

interface IssueRowProps {
  issue: Issue;
  directory: string | undefined;
  remoteId: string;
  remote: string;
}

export function IssueRow({ issue: snapshot, directory, remoteId, remote }: IssueRowProps) {
  const issue = applyForgeIssueStatus(snapshot, useForgeStatus('issue', remoteId, snapshot));
  return (
    <ExpandableRow
      type="issue"
      number={issue.number}
      title={issue.title}
      body={issue.body}
      author={issue.author}
      status={issue.status}
      updatedAt={issue.updatedAt}
      labels={issue.labels}
      assignees={issue.assignees}
      url={issue.url}
      host={issue.host}
      repo={issue.repo}
      directory={directory}
      remoteId={remoteId}
      remote={remote}
      crossFork={false}
    />
  );
}
