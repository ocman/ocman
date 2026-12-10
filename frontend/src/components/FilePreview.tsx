import { useState, type ReactNode } from 'react';
import type { RepoFileContent } from '../lib/api.types';
import { useLoad } from '../lib/useLoad';
import { Button } from './Control';
import { EmptyState } from './EmptyState';
import { LoadingState } from './LoadingState';
import styles from './FilePreview.module.css';

function ImagePreview({ file }: { file: RepoFileContent }) {
  const [imageError, setImageError] = useState(false);
  if (file.truncated) return <EmptyState>Image exceeds the 10 MiB preview limit.</EmptyState>;
  if (imageError) return <EmptyState>Unable to display this image.</EmptyState>;
  return <div className={styles.image}><img src={`data:${file.mimeType};base64,${file.content}`} alt={file.path} onError={() => setImageError(true)} /></div>;
}

// The loader and non-image rendering are supplied by the file browser.
export function FilePreview({ sourceKey, load, renderNonImage, readErrorFallback }: {
  sourceKey: string;
  load: (signal: AbortSignal) => Promise<RepoFileContent>;
  renderNonImage: (file: RepoFileContent) => ReactNode;
  readErrorFallback?: ReactNode;
}) {
  const [attempt, setAttempt] = useState(0);
  const { data, error, loading } = useLoad(JSON.stringify([sourceKey, attempt]), load);
  if (loading) return <LoadingState>Loading…</LoadingState>;
  if (!data) return readErrorFallback ?? <EmptyState>{error} <Button size="compact" onClick={() => setAttempt(n => n + 1)}>Retry</Button></EmptyState>;
  return data.mimeType?.startsWith('image/') ? <ImagePreview file={data} /> : renderNonImage(data);
}
