import { useEffect, useRef, useState } from 'react';
import styles from './InlineVideo.module.css';

/**
 * An inline player for an embedded video. A file the browser cannot play
 * falls back to a link, so the user can still open or download it.
 *
 * Leaving the page unloads the video. Browsers only pause a removed player, and
 * the system can resume it later, for example after another app plays audio.
 */
export function InlineVideo({ src, linkHref = src, label, className }: { src: string; linkHref?: string; label: string; className?: string }) {
  const [failed, setFailed] = useState<string>();
  const videoRef = useRef<HTMLVideoElement>(null);
  const playable = failed !== src;
  useEffect(() => {
    const video = videoRef.current;
    return () => {
      // Still attached when StrictMode only re-runs the effect.
      if (!video || video.isConnected) return;
      video.pause();
      video.removeAttribute('src');
      video.load();
    };
  }, [playable]);
  const name = label || 'Video';
  if (!playable) {
    return <a href={linkHref} target="_blank" rel="noopener noreferrer" data-testid="inline-video-fallback">{name}</a>;
  }
  return (
    <video ref={videoRef} className={`${styles.video} ${className ?? ''}`} src={src} controls playsInline preload="metadata"
      aria-label={name} title={name} data-testid="inline-video" onError={() => setFailed(src)}>
      <a href={linkHref} target="_blank" rel="noopener noreferrer">{name}</a>
    </video>
  );
}
