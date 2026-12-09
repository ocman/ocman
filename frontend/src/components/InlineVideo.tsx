import { useState } from 'react';
import styles from './InlineVideo.module.css';

/**
 * An inline player for an embedded video. A file the browser cannot play
 * falls back to a link, so the user can still open or download it.
 */
export function InlineVideo({ src, label, className }: { src: string; label: string; className?: string }) {
  const [failed, setFailed] = useState<string>();
  const name = label || 'Video';
  if (failed === src) {
    return <a href={src} target="_blank" rel="noopener noreferrer" data-testid="inline-video-fallback">{name}</a>;
  }
  return (
    <video className={`${styles.video} ${className ?? ''}`} src={src} controls playsInline preload="metadata"
      aria-label={name} title={name} data-testid="inline-video" onError={() => setFailed(src)}>
      <a href={src} target="_blank" rel="noopener noreferrer">{name}</a>
    </video>
  );
}
