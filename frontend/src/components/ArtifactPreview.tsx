import { useEffect, useState } from 'react';
import { previewKind, type ArtifactItem } from '../lib/artifactsApi';
import { Button } from './Control';
import { MarkdownContent } from './assistant/MarkdownText';
import { InlineAlert } from './InlineAlert';
import { LoadingState } from './LoadingState';
import { PreviewImage } from './ImagePreview';
import { InlineVideo } from './InlineVideo';
import { readStorage, writeStorage } from '../lib/storage';
import { lazyComponent } from './lazyComponent';
import { MAX_STL_BYTES } from './model-preview/limits';
import styles from './ArtifactPreview.module.css';

const StlViewer = lazyComponent(() => import('./model-preview/StlViewer').then(m => m.StlViewer), 'Loading 3D viewer…', 'stl-preview');

/**
 * Inline preview of one artifact file; renders nothing for unsupported types.
 * interactiveUrl, when given, lets the user opt an HTML file into running its
 * scripts (see HtmlPreview); shared views never pass it.
 */
export function ArtifactPreview({ item, interactiveUrl, allow3D }: { item: ArtifactItem; interactiveUrl?: string; allow3D?: boolean }) {
  if (allow3D && item.url && item.name && /\.stl$/i.test(item.name)) {
    return <StlPreview key={item.url} url={item.url} name={item.name} size={item.size} />;
  }
  return <StandardArtifactPreview item={item} interactiveUrl={interactiveUrl} />;
}

function StandardArtifactPreview({ item, interactiveUrl }: { item: ArtifactItem; interactiveUrl?: string }) {
  const kind = previewKind(item);
  const [loaded, setLoaded] = useState<{ url: string; text?: string; error?: boolean }>();
  const current = loaded?.url === item.url ? loaded : undefined;
  const text = current?.text;
  const error = current?.error;

  useEffect(() => {
    if (!item.url || (kind !== 'markdown' && kind !== 'text')) return;
    const url = item.url;
    const ctrl = new AbortController();
    fetch(url, { signal: ctrl.signal })
      .then((r) => (r.ok ? r.text() : Promise.reject(new Error(String(r.status)))))
      .then((body) => setLoaded({ url, text: body }), (err) => { if (!ctrl.signal.aborted) { console.warn('artifact preview failed', err); setLoaded({ url, error: true }); } });
    return () => ctrl.abort();
  }, [item.url, kind]);

  if (!item.url || kind === 'none') return null;
  if (kind === 'image') return <PreviewImage className={styles.image} src={item.url} alt={item.name ?? ''} data-testid="artifact-preview-image" />;
  if (kind === 'video') return <InlineVideo className={styles.video} src={item.url} label={item.name ?? ''} />;
  if (kind === 'html') return <HtmlPreview url={item.url} interactiveUrl={interactiveUrl} title={item.name ?? 'HTML preview'} />;
  if (error) return <InlineAlert>Preview unavailable.</InlineAlert>;
  if (text === undefined) return <LoadingState>Loading preview…</LoadingState>;
  if (kind === 'markdown') return <div className={`${styles.markdown} oc-md`} data-testid="artifact-preview-markdown"><MarkdownContent text={text} /></div>;
  return <pre className={styles.text} data-testid="artifact-preview-text">{text}</pre>;
}

function StlPreview({ url, name, size }: { url: string; name: string; size?: number }) {
  const [open, setOpen] = useState(false);
  if ((size ?? 0) > MAX_STL_BYTES) return <InlineAlert>STL exceeds the 16 MiB preview limit. Download it to view it.</InlineAlert>;
  return <>
    <Button size="small" onClick={() => setOpen(!open)}>{open ? 'Close 3D preview' : 'Preview 3D'}</Button>
    {open && <StlViewer url={url} name={name} />}
  </>;
}

/**
 * Static by default: an empty sandbox (opaque origin, no scripts), matching the
 * file's `Content-Security-Policy: sandbox`. Run scripts swaps to the
 * interactive URL, whose response CSP grants exactly the one capability this
 * frame does: allow-scripts, never allow-same-origin. Opting in is per file and
 * remembered in this browser until Stop scripts.
 */
function HtmlPreview({ url, interactiveUrl, title }: { url: string; interactiveUrl?: string; title: string }) {
  // This visit's choice per URL; the stored opt-in applies until one is made.
  const [chosen, setChosen] = useState<Record<string, boolean>>({});
  const live = !!interactiveUrl && (chosen[interactiveUrl] ?? scriptsAllowed(interactiveUrl));
  return <>
    <div className={styles.toolbar}>
      <span className={styles.muted}>{live ? `Scripts are running in a sandbox with no access to ocman. ${SELF_NAVIGATION}`
        : interactiveUrl ? 'Scripts are disabled in this preview. Running them keeps the page away from ocman, but it can still navigate itself to another site.'
          : 'Scripts are disabled in this preview. Download the file to use it interactively.'}</span>
      {interactiveUrl && <Button type="button" size="small" variant="ghost" onClick={() => { allowScripts(interactiveUrl, !live); setChosen({ ...chosen, [interactiveUrl]: !live }); }}>
        <i className={`bi ${live ? 'bi-stop-circle' : 'bi-play-circle'}`} aria-hidden="true" />{live ? 'Stop scripts' : 'Run scripts'}
      </Button>}
    </div>
    <iframe key={live ? 'live' : 'static'} className={styles.html} src={live ? interactiveUrl : url}
      sandbox={live ? 'allow-scripts' : ''} title={title} data-testid="artifact-preview-html" />
  </>;
}

// The CSP blocks fetches and external resources, but no directive stops a
// frame navigating itself, which can carry the page's own data to another site.
const SELF_NAVIGATION = 'Fetches and external resources are blocked, but the page can still navigate itself to another site.';

const SCRIPTS_KEY = 'ocman:artifact-scripts:';

function scriptsAllowed(url: string): boolean {
  return readStorage(SCRIPTS_KEY + url) === '1';
}

// ponytail: a deleted artifact leaves its key behind; ids are never reused, so it is only a few stray bytes.
// Storage unavailable: the choice lasts for this visit.
function allowScripts(url: string, on: boolean) {
  writeStorage(SCRIPTS_KEY + url, on ? '1' : null);
}
