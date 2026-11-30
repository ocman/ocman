import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { File } from '@pierre/diffs/react';
import { FileTree, useFileTree } from '@pierre/trees/react';
import { api } from '../lib/api';
import type { RepoFileContent, RepoFileList } from '../lib/api.types';
import { shortPath } from '../lib/format';
import { FileBrowserModal, FILE_TREE_SELECTION_CSS } from './FileBrowserModal';
import { CheckboxField } from './CheckboxField';
import { EmptyState } from './EmptyState';
import { LoadingState } from './LoadingState';
import { Button } from './Control';
import { MarkdownContent } from './assistant/MarkdownText';
import { FILE_OPTIONS } from './diffOptions';
import styles from './ExploreModal.module.css';

type Load<T> = { data?: T; error?: string };

// useLoad fetches once per key change, dropping stale responses.
function useLoad<T>(key: string | null, load: (signal: AbortSignal) => Promise<T>): Load<T> & { loading: boolean } {
  const [state, setState] = useState<Load<T> & { key?: string }>({});
  const loadRef = useRef(load);
  useLayoutEffect(() => { loadRef.current = load; });
  useEffect(() => {
    if (key === null) return;
    const ctrl = new AbortController();
    loadRef.current(ctrl.signal).then(
      (data) => { if (!ctrl.signal.aborted) setState({ key, data }); },
      (err: unknown) => { if (!ctrl.signal.aborted) setState({ key, error: err instanceof Error ? err.message : String(err) }); },
    );
    return () => ctrl.abort();
  }, [key]);
  return state.key === key ? { ...state, loading: false } : { loading: key !== null };
}

function RepoTree({ files, initialFile, onSelect, label }: { files: string[]; initialFile?: string; onSelect: (path: string) => void; label: string }) {
  const onSelectRef = useRef(onSelect);
  useLayoutEffect(() => { onSelectRef.current = onSelect; });
  const known = useRef(new Set(files));
  const { model } = useFileTree({
    paths: files,
    flattenEmptyDirectories: true,
    initialExpansion: 'closed',
    initialSelectedPaths: initialFile ? [initialFile] : [],
    initialExpandedPaths: initialFile?.split('/').slice(0, -1).map((_, i, parts) => parts.slice(0, i + 1).join('/')),
    search: true,
    fileTreeSearchMode: 'hide-non-matches',
    unsafeCSS: FILE_TREE_SELECTION_CSS,
    onSelectionChange: (selected) => {
      const file = [...selected].reverse().find((p) => known.current.has(p));
      if (file) onSelectRef.current(file);
    },
  });
  return <FileTree model={model} className={styles.tree} aria-label={label} data-testid="explore-tree" />;
}

function FileBody({ file }: { file: RepoFileContent }) {
  const [imageError, setImageError] = useState(false);
  if (file.mimeType?.startsWith('image/')) {
    if (file.truncated) return <EmptyState>Image exceeds the 10 MiB preview limit.</EmptyState>;
    if (imageError) return <EmptyState>Unable to display this image.</EmptyState>;
    return <div className={styles.image}><img src={`data:${file.mimeType};base64,${file.content}`} alt={file.path} onError={() => setImageError(true)} /></div>;
  }
  if (file.binary) return <EmptyState>Binary file, not shown.</EmptyState>;
  return (
    <>
      {file.truncated && <EmptyState>Showing the first 1 MiB of this file.</EmptyState>}
      {/\.(md|markdown)$/i.test(file.path)
        ? <div className={`${styles.markdown} oc-md`}><MarkdownContent text={file.content} factoryCards={false} /></div>
        : <File file={{ name: file.path, contents: file.content }} options={FILE_OPTIONS} />}
    </>
  );
}

function ExplorerPreview({ file, list, initialFile, selection, showIgnored, onRetry }: {
  file: Load<RepoFileContent> & { loading: boolean };
  list: Load<RepoFileList> & { loading: boolean };
  initialFile?: string;
  selection?: string | null;
  showIgnored: boolean;
  onRetry: () => void;
}) {
  if (file.data) return <FileBody key={file.data.path} file={file.data} />;
  if (file.error) return <EmptyState>{file.error} <Button size="compact" onClick={onRetry}>Retry</Button></EmptyState>;
  if (file.loading) return <LoadingState>Loading…</LoadingState>;
  if (!initialFile || selection !== undefined) return <EmptyState>Select a file to view it.</EmptyState>;
  if (list.loading) return <LoadingState>Finding linked file…</LoadingState>;
  if (list.error) return null;
  return <EmptyState>{showIgnored ? 'The linked file is not listed in this checkout.' : 'SKILL.md is not listed in this folder.'}</EmptyState>;
}

// ExploreModal browses every non-ignored file of the repository that
// contains `dir`, rooted at the repo (or worktree) root. A toggle adds
// gitignored files.
export function ExploreModal({ dir, remoteId, initialFile, onClose }: { dir: string; remoteId: string; initialFile?: string; onClose: () => void }) {
  return <FileExplorerModal title="Explore" scope={JSON.stringify([dir, remoteId])} initialFile={initialFile} onClose={onClose} showIgnored
    loadList={(signal, ignored) => api.repoFiles(dir, remoteId, signal, ignored)}
    loadFile={(path, signal, ignored) => api.repoFile(dir, path, remoteId, signal, ignored)} />;
}

export function FileExplorerModal({ title, scope, initialFile, onClose, showIgnored = false, loadList, loadFile }: {
  title: string; scope: string; initialFile?: string; onClose: () => void; showIgnored?: boolean;
  loadList: (signal: AbortSignal, ignored: boolean) => Promise<RepoFileList>;
  loadFile: (path: string, signal: AbortSignal, ignored: boolean) => Promise<RepoFileContent>;
}) {
  const [ignored, setIgnored] = useState(false);
  const [listAttempt, setListAttempt] = useState(0);
  const [fileAttempt, setFileAttempt] = useState(0);
  const listKey = JSON.stringify([scope, ignored, listAttempt]);
  const list = useLoad<RepoFileList>(listKey, (signal) => loadList(signal, ignored));
  const [selection, setSelected] = useState<string | null | undefined>();
  const selected = selection === undefined
    ? initialFile && list.data?.files.includes(initialFile) ? initialFile : null
    : selection;
  const file = useLoad<RepoFileContent>(selected ? JSON.stringify([scope, ignored, selected, fileAttempt]) : null,
    (signal) => loadFile(selected ?? '', signal, ignored));
  const toggleIgnored = () => { setIgnored((v) => !v); setSelected(null); };

  return (
    <FileBrowserModal title={title} onClose={onClose} dialogTestId="explore-modal"
      description={list.data && <span title={list.data.root || undefined}>{`${list.data.root ? `${shortPath(list.data.root)} · ` : ''}${list.data.files.length}${list.data.truncated ? '+' : ''} files`}</span>}
      sidebar={
        <div className={styles.side}>
          {showIgnored && <div className={styles.options}>
            <CheckboxField label="Show ignored files" checked={ignored} onChange={toggleIgnored} />
          </div>}
          {list.data ? <RepoTree key={listKey} label={showIgnored ? 'Project files' : 'Skill files'} files={list.data.files} initialFile={selected ?? undefined} onSelect={setSelected} />
            : list.error ? <EmptyState className={styles.tree}>{list.error} <Button size="compact" onClick={() => setListAttempt(n => n + 1)}>Retry</Button></EmptyState>
            : <LoadingState className={styles.tree}>Loading files…</LoadingState>}
        </div>
      }>
      <ExplorerPreview file={file} list={list} initialFile={initialFile} selection={selection} showIgnored={showIgnored} onRetry={() => setFileAttempt(n => n + 1)} />
    </FileBrowserModal>
  );
}
