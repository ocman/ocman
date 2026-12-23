import { useMemo } from 'react';
import { api, type WorkingTreeDiff, type WorkingTreeFile } from '../lib/api';
import { useWorkingTreeDiff } from '../lib/useWorkingTreeDiff';
import { lazyComponent } from './lazyComponent';
import type { FullscreenDiffFile } from './DiffFullscreenModal';
import { groupWorkingTreeFiles } from './groupWorkingTreeFiles';
import { ChangedFileRow } from './ChangedFileRow';
import { ChangesListPane, type ChangesPaneCallbacks } from './ChangesListPane';
import { FilePreview } from './FilePreview';
import { Tooltip } from './Tooltip';

// @pierre/diffs (with Shiki) loads with the first diff on screen.
const RawDiffView = lazyComponent(() => import('./RawDiffView').then((m) => m.RawDiffView), 'Loading diff…');

// WorkingTreeChangesSidebar shows `git diff HEAD` (plus untracked
// files) for the session's directory. Visually mirrors
// SessionChangesSidebar — same header layout, same per-file group
// shape — but the data source is the local working tree, not the
// session's tool calls.
//
// Files are listed under section headers ("Changed (N)",
// "Untracked (N)") and rendered as one-line entries by default;
// clicking a row reveals its diff inline. Multiple rows can be
// expanded at once.
//
// Refreshes via the same dirtyTick prop that drives
// useSessionChanges, so an SSE edit event refreshes both views in
// lockstep.

interface WorkingTreeChangesSidebarProps extends ChangesPaneCallbacks {
  // Absolute path to the session's directory. Empty string disables
  // the hook and renders an empty state.
  directory: string | undefined;
  // The session's owning machine, so a remote session's diff is read there.
  remoteId?: string;
  dirtyTick?: number;
}

const FILE_STATUS: Record<WorkingTreeFile['status'], { symbol: string; label: string }> = {
  modified: { symbol: 'M', label: 'Modified file' },
  added: { symbol: 'A', label: 'Added file' },
  deleted: { symbol: 'D', label: 'Deleted file' },
  renamed: { symbol: 'R', label: 'Renamed file' },
  untracked: { symbol: '?', label: 'Untracked file' },
};

function WorkingTreeGitSummary({ branch, ahead, behind, hasDifferences }: Pick<WorkingTreeDiff, 'branch' | 'ahead' | 'behind'> & { hasDifferences: boolean }) {
  const details = [`Current branch: ${branch}`];
  if (ahead > 0) details.push(`${ahead} commit${ahead === 1 ? '' : 's'} ahead of upstream`);
  if (behind > 0) details.push(`${behind} commit${behind === 1 ? '' : 's'} behind upstream`);
  if (hasDifferences) details.push('Uncommitted changes');
  const label = details.join(' · ');

  return <Tooltip content={label} contentClassName="oc-working-tree-tooltip" side="bottom">
    <div className="oc-changes-sidebar-branch" role="img" aria-label={label} tabIndex={0}>
      <i className="bi bi-git" aria-hidden="true" />
      <span className="oc-changes-sidebar-branch-name">{branch}</span>
      {(ahead > 0 || behind > 0) && (
        <span className="oc-changes-sidebar-branch-ab" aria-hidden="true">
          {ahead > 0 && <> ↑{ahead}</>}
          {behind > 0 && <> ↓{behind}</>}
        </span>
      )}
    </div>
  </Tooltip>;
}

export function WorkingTreeChangesSidebar({ directory, remoteId, dirtyTick, ...callbacks }: WorkingTreeChangesSidebarProps) {
  const enabled = !!directory;
  const { data, loading, error, notRepo, refresh } = useWorkingTreeDiff(directory, { enabled, dirtyTick, remoteId });

  // Defensive default: a faulty backend / older deployment could
  // ship `null` instead of `[]` for files. Coerce here, memoised so
  // the empty-fallback array has a stable identity (otherwise every
  // render builds a fresh `[]` and downstream useMemos thrash).
  const files = useMemo(() => data?.files ?? [], [data]);

  const totals = useMemo(() => {
    let add = 0;
    let del = 0;
    for (const f of files) {
      add += f.additions;
      del += f.deletions;
    }
    return { add, del, files: files.length };
  }, [files]);

  const fullscreenFiles = useMemo(() => toFullscreenFiles(files, directory, remoteId || 'local', dirtyTick), [files, directory, remoteId, dirtyTick]);

  return (
    <ChangesListPane
      {...callbacks}
      enabled={enabled}
      hasData={!!data}
      loading={loading}
      error={error}
      refresh={refresh}
      files={files}
      summary={{ files: totals.files, additions: totals.add, deletions: totals.del }}
      fullscreenTitle="Working tree"
      fullscreenFiles={fullscreenFiles}
      loadErrorLabel="Failed to load diff"
      emptyMessage={!notRepo && !error ? 'No file differences shown.' : null}
      header={data?.branch && (
        <WorkingTreeGitSummary branch={data.branch} ahead={data.ahead} behind={data.behind} hasDifferences={files.length > 0} />
      )}
      notice={!enabled ? (
        <div className="oc-changes-sidebar-empty">No directory available.</div>
      ) : notRepo && (
        <div className="oc-changes-sidebar-empty">
          This project is not a git repository.
        </div>
      )}
      // Group only the mounted slice, so section headers and counts
      // reflect what is currently visible: "I see N rows under Changed".
      renderRows={(visible, openFile) => (
        <>
          {data?.truncated && (
            <div className="oc-changes-sidebar-error">
              Diff is large — some diff content may be incomplete or missing. Use your editor to view the full diff.
            </div>
          )}
          {groupWorkingTreeFiles(visible).map((g) => (
            <section key={g.id} className={`oc-changes-list-section oc-changes-list-section-${g.id}`}>
              <header className="oc-changes-list-section-header">
                <span className="oc-changes-list-section-label">{g.label}</span>
                <span className="oc-changes-list-section-count">({g.files.length})</span>
              </header>
              <ul className="oc-changes-list">
                {g.files.map((f) => (
                  <WorkingTreeFileRow key={f.path} file={f} onOpen={() => openFile(f.path)} />
                ))}
              </ul>
            </section>
          ))}
        </>
      )}
    />
  );
}

// toFullscreenFiles adapts working-tree files to the fullscreen diff
// browser's file shape, matching the inline rows' rename labels,
// status badges and loading the current image only when selected.
function toFullscreenFiles(files: WorkingTreeFile[], directory: string | undefined, remoteId: string, dirtyTick?: number): FullscreenDiffFile[] {
  return files.map((f) => ({
    key: f.path,
    path: f.path,
    oldPath: f.oldPath && f.status === 'renamed' ? f.oldPath : undefined,
    label: f.oldPath && f.status === 'renamed' ? `${f.oldPath} → ${f.path}` : f.path,
    status: f.status,
    statusLabel: FILE_STATUS[f.status].symbol,
    additions: f.additions,
    deletions: f.deletions,
    body: workingTreeFileBody(f, directory, remoteId, dirtyTick),
  }));
}

function workingTreeFileBody(file: WorkingTreeFile, directory: string | undefined, remoteId: string, dirtyTick?: number) {
  const diff = file.isBinary ? <div className="oc-diff-empty">Binary file — diff not shown.</div>
    : <RawDiffView diff={file.diff} filePath={file.path} />;
  // Git can treat SVG and files marked as text via attributes as text diffs.
  if (!directory || file.status === 'deleted' || (!file.isBinary && !/\.(png|jpe?g|gif|webp|bmp|ico|svg)$/i.test(file.path))) return diff;
  return <FilePreview sourceKey={JSON.stringify([directory, remoteId, file.path, dirtyTick])}
    load={(signal) => api.repoFile(directory, file.path, remoteId, signal)} renderNonImage={() => diff}
    readErrorFallback={!file.isBinary && file.diff ? diff : undefined} />;
}

interface WorkingTreeFileRowProps {
  file: WorkingTreeFile;
  onOpen: () => void;
}

// One file row in the working-tree list: status badge + path + +A/-D
// counts, reading like `git status -s`. Clicking opens the fullscreen
// diff browser on this file.
function WorkingTreeFileRow({ file, onOpen }: WorkingTreeFileRowProps) {
  const status = FILE_STATUS[file.status];
  return (
    <ChangedFileRow
      path={file.path}
      displayPath={file.oldPath && file.status === 'renamed' ? `${file.oldPath} → ${file.path}` : file.path}
      additions={file.additions}
      deletions={file.deletions}
      onOpen={onOpen}
      statusBadge={
        <span
          className={`oc-change-group-status oc-change-group-status-${file.status}`}
          title={status.label}
        >
          {status.symbol}
        </span>
      }
    />
  );
}
