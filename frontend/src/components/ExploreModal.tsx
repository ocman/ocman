import { useLayoutEffect, useRef, useState } from 'react';
import { File } from '@pierre/diffs/react';
import { FileTree, useFileTree } from '@pierre/trees/react';
import { api } from '../lib/api';
import type { RepoFileContent, RepoFileList } from '../lib/api.types';
import { relativeExploreFile } from '../lib/exploreLinks';
import { shortPath } from '../lib/format';
import { useLoad } from '../lib/useLoad';
import { FileBrowserModal, FILE_TREE_SELECTION_CSS } from './FileBrowserModal';
import { FilePreview } from './FilePreview';
import { CheckboxField } from './CheckboxField';
import { EmptyState } from './EmptyState';
import { LoadingState } from './LoadingState';
import { AnchorButton, Button } from './Control';
import { MarkdownContent } from './assistant/MarkdownText';
import { FILE_OPTIONS } from './diffOptions';
import styles from './ExploreModal.module.css';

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

function renderFileBody(file: RepoFileContent) {
  if (file.binary) return <EmptyState>Binary file, not shown.</EmptyState>;
  return (
    <>
      {file.truncated && <EmptyState>Showing the first 1 MiB of this file.</EmptyState>}
      {/\.(md|markdown)$/i.test(file.path)
        ? <div className={`${styles.markdown} oc-md`}><MarkdownContent text={file.content} /></div>
        : <File file={{ name: file.path, contents: file.content }} options={FILE_OPTIONS} />}
    </>
  );
}

function NoFileSelected({ findingLinkedFile, list }: { findingLinkedFile: boolean; list: ReturnType<typeof useLoad<RepoFileList>> }) {
  if (!findingLinkedFile) return <EmptyState>Select a file to view it.</EmptyState>;
  if (list.loading) return <LoadingState>Finding linked file…</LoadingState>;
  if (list.error) return null;
  return <EmptyState>The linked file is not listed in this checkout.</EmptyState>;
}

// ExploreModal browses every non-ignored file of the repository that
// contains `dir`, rooted at the repo (or worktree) root. A toggle adds
// gitignored files.
export function ExploreModal({ dir, remoteId, initialFile, onClose }: { dir: string; remoteId: string; initialFile?: string; onClose: () => void }) {
  return <FileExplorerModal title="Explore" scope={JSON.stringify([dir, remoteId])} initialFile={initialFile} onClose={onClose} showIgnored
    downloadURL={(path, ignored) => {
      const query = new URLSearchParams({ dir, path, remoteId });
      if (ignored) query.set('ignored', '1');
      return `/api/git/file/download?${query}`;
    }}
    loadList={(signal, ignored) => api.repoFiles(dir, remoteId, signal, ignored)}
    loadFile={(path, signal, ignored) => api.repoFile(dir, path, remoteId, signal, ignored)} />;
}

export function FileExplorerModal({ title, scope, initialFile, onClose, showIgnored = false, loadInitialWithoutList = false, downloadURL, loadList, loadFile }: {
  title: string; scope: string; initialFile?: string; onClose: () => void; showIgnored?: boolean;
  loadInitialWithoutList?: boolean;
  downloadURL?: (path: string, ignored: boolean) => string;
  loadList: (signal: AbortSignal, ignored: boolean) => Promise<RepoFileList>;
  loadFile: (path: string, signal: AbortSignal, ignored: boolean) => Promise<RepoFileContent>;
}) {
  const [ignored, setIgnored] = useState(false);
  const [listAttempt, setListAttempt] = useState(0);
  const listKey = JSON.stringify([scope, ignored, listAttempt]);
  const list = useLoad<RepoFileList>(listKey, (signal) => loadList(signal, ignored));
  const [selection, setSelected] = useState<string | null | undefined>();
  const linkedFile = initialFile?.startsWith('/') ? relativeExploreFile(initialFile, list.data?.root ?? '') : initialFile;
  const defaultFile = linkedFile && (loadInitialWithoutList || list.data?.files.includes(linkedFile)) ? linkedFile : null;
  const selected = selection === undefined ? defaultFile : selection;
  const toggleIgnored = () => { setIgnored((v) => !v); setSelected(undefined); };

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
      {selected ? <>
        {downloadURL && <div className={styles.download}>
          <AnchorButton size="compact" href={downloadURL(selected, ignored)}>Download</AnchorButton>
        </div>}
        <FilePreview sourceKey={JSON.stringify([scope, ignored, selected])}
          load={(signal) => loadFile(selected, signal, ignored)} renderNonImage={renderFileBody} />
      </> : <NoFileSelected findingLinkedFile={!!initialFile && selection === undefined} list={list} />}
    </FileBrowserModal>
  );
}
