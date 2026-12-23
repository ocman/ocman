// Markdown rendering for assistant text parts and tool output:
// react-markdown wired with stable plugin/component references plus a
// copy-button code block. Extracted from AssistantThread.tsx.
import { Children, cloneElement, createContext, Fragment, isValidElement, memo, useContext, useEffect, useId, useState } from 'react';
import ReactMarkdown, { defaultUrlTransform } from 'react-markdown';
import type { ExtraProps, UrlTransform } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import remarkBreaks from 'remark-breaks';
import type { ComponentProps, FC, ReactElement, ReactNode } from 'react';
import { Link, useInRouterContext, useLocation } from 'react-router-dom';
import { LinkPreviewStrip } from '../GitHubLinkPreview';
import { MarkdownPreviewLink } from '../MarkdownPreviewLink';
import { FactoryActionCard } from '../FactoryActionCard';
import { FactoryMarkerCard } from '../FactoryMarkerCard';
import { factoryActionFromHref } from '../factoryEpicStatus';
import { remarkFactoryCards } from '../factoryCards';
import { remarkFactoryIssueReferences } from '../factoryIssueReferences';
import { FactoryIssueReference } from '../FactoryIssueReference';
import { useBetaFeatures } from '../../lib/betaFeatures';
import { lazyComponent } from '../lazyComponent';
import { useFreshFileURL, useFreshUncachedFileURL } from '../../lib/fileUrls';
import { PreviewOwnerContext, PreviewSessionContext } from '../../lib/previews';
import { isOcmanSessionId } from '../../lib/sessionReferences';
import { SessionReference } from './SessionReference';
import { remarkSessionReferences } from './remarkSessionReferences';
import { EXPLORE_FILE_PARAM, ExploreLinksContext, fileLinkPath } from '../../lib/exploreLinks';
import { publishedResourceURL } from '../../lib/publishedResources';
import { PreviewImage } from '../ImagePreview';
import { InlineVideo } from '../InlineVideo';
import { StlPreview } from '../model-preview/StlPreview';
import { isPlayableVideoSource, isVideoType } from '../../lib/videoSource';
import { CopyButton } from '../CopyButton';
import { hasUnclosedCodeFence, splitMarkdownBlocks } from './markdownBlocks';
import { LiveReasoningContext } from './liveReasoningContext';
import { formatSeconds } from '../../lib/format';
import { lazyModule, useLazyModule } from '../../lib/lazyModule';
import { useIsPrinting } from '../../lib/useIsPrinting';
import './Reasoning.css';

// react-zoom-pan-pinch loads when a diagram is expanded.
const ZoomableGraphicModal = lazyComponent(() => import('../ZoomableGraphicModal').then((m) => m.ZoomableGraphicModal), 'Loading diagram…');
const StlEmbedsContext = createContext(false);

let mermaidPromise: Promise<typeof import('mermaid')['default']> | undefined;
function loadMermaid() {
  return mermaidPromise ??= import('mermaid').then(({ default: mermaid }) => {
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: 'base',
      themeVariables: {
        darkMode: true,
        background: '#181825',
        primaryColor: '#313244',
        primaryBorderColor: '#89b4fa',
        primaryTextColor: '#cdd6f4',
        secondaryColor: '#45475a',
        tertiaryColor: '#313244',
        textColor: '#cdd6f4',
        lineColor: '#a6adc8',
        actorBkg: '#313244',
        actorBorder: '#89b4fa',
        actorTextColor: '#cdd6f4',
        actorLineColor: '#7f849c',
        signalColor: '#a6adc8',
        signalTextColor: '#cdd6f4',
        labelBoxBkgColor: '#313244',
        labelBoxBorderColor: '#585b70',
        labelTextColor: '#cdd6f4',
        loopTextColor: '#cdd6f4',
        noteBkgColor: '#313244',
        noteBorderColor: '#fab387',
        noteTextColor: '#cdd6f4',
        activationBkgColor: '#45475a',
        activationBorderColor: '#89b4fa',
      },
    });
    return mermaid;
  });
}

function nodeText(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(nodeText).join('');
  if (isValidElement<{ children?: ReactNode }>(node)) return nodeText(node.props.children);
  return '';
}

function MermaidDiagram({ source }: { source: string }) {
  const id = `oc-mermaid-${useId().replaceAll(':', '')}`;
  const [result, setResult] = useState({ source: '', svg: '', failed: false });
  const [expanded, setExpanded] = useState(false);
  const printing = useIsPrinting();

  useEffect(() => {
    let active = true;
    const timer = window.setTimeout(() => {
      loadMermaid().then((mermaid) => mermaid.render(id, source)).then(
        ({ svg }) => { if (active) setResult({ source, svg, failed: false }); },
        () => { if (active) setResult({ source, svg: '', failed: true }); },
      );
    }, 150);
    return () => { active = false; window.clearTimeout(timer); };
  }, [id, source]);

  // The print snapshot cannot wait for the lazy renderer or its debounce timer.
  if (result.source === source ? result.failed : printing) return <pre><code>{source}</code></pre>;
  if (result.source !== source) return <div className="oc-mermaid" aria-label="Mermaid diagram" />;
  return (
    <>
      <button
        type="button"
        className="oc-mermaid"
        aria-label="Expand Mermaid diagram"
        onClick={() => setExpanded(true)}
        dangerouslySetInnerHTML={{ __html: result.svg }}
      />
      {expanded && (
        <ZoomableGraphicModal label="Mermaid diagram" closeLabel="Close diagram" onClose={() => setExpanded(false)}>
          <div className="oc-mermaid-modal-diagram" dangerouslySetInnerHTML={{ __html: result.svg }} />
        </ZoomableGraphicModal>
      )}
    </>
  );
}

// Older transcripts contain absolute ocman file URLs from before proxy-safe embeds.
function relativeFileURL(href: string | undefined, owner: string): string | undefined {
  if (!href || href.startsWith('#') || !URL.canParse(href, window.location.href)) return href;
  const url = new URL(href, window.location.href);
  if (!['http:', 'https:'].includes(url.protocol)) return href;
  if (/^\/api\/(?:file\/[^/]+$|artifacts\/[^/]+\/files\/\d+(?:\/interactive)?$)/.test(url.pathname)) {
    return publishedResourceURL(url.pathname + url.search + url.hash, owner);
  }
  // Only the legacy loopback app origin is recognizable without an origin registry.
  const legacyOrigin = ['localhost', '127.0.0.1'].includes(url.hostname) && url.port === '8228';
  if (owner !== 'local' && (url.origin === window.location.origin || legacyOrigin) && /^\/artifacts\/[^/]+$/.test(url.pathname)) {
    if (!url.searchParams.has('remoteId')) url.searchParams.set('remoteId', owner);
    return url.pathname + url.search + url.hash;
  }
  if (url.origin === window.location.origin) {
    return url.pathname + url.search + url.hash;
  }
  return href;
}

// Signed file URLs hide the extension, so embed_file marks videos with
// their MIME type as the image title: ![label](url "video/mp4").
function MarkdownImage({ node: _node, alt = '', src, title, ...props }: ComponentProps<'img'> & { node?: unknown }) {
  const owner = useContext(PreviewOwnerContext);
  const { href: fresh, busted } = useFreshUncachedFileURL(relativeFileURL(src, owner));
  if (isVideoType(title)) {
    if (isPlayableVideoSource(fresh)) return <InlineVideo src={busted ?? fresh} linkHref={fresh} label={alt} />;
    return <MarkdownLink href={src}>{alt || src}</MarkdownLink>;
  }
  return <PreviewImage buttonClassName="oc-md-image" alt={alt} src={busted} title={title} {...props} />;
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function CodeBlockPre(props: any) {
  const { children, node: _node, ...rest } = props;
  const code = Array.isArray(children) ? children[0] : children;
  if (isValidElement<{ className?: string; children?: ReactNode }>(code) && code.props.className?.split(' ').includes('language-mermaid')) {
    return <MermaidDiagram source={nodeText(code.props.children)} />;
  }
  return (
    <div className="oc-code-block">
      <CopyButton className="oc-code-copy" iconOnly size="compact" label="Copy code" text={nodeText(children)} />
      <pre {...rest}>{children}</pre>
    </div>
  );
}

const exploreUrlTransform: UrlTransform = (url, key, node) =>
  key === 'href' && node.tagName === 'a' && /^ocman:/i.test(url) ? url : defaultUrlTransform(url);

function ExploreFileLink({ path, children, ...props }: ComponentProps<'a'> & { path: string }) {
  const { pathname, search, hash } = useLocation();
  const params = new URLSearchParams(search);
  params.set(EXPLORE_FILE_PARAM, path);
  return <Link {...props} to={{ pathname, search: params.toString(), hash }}>{children}</Link>;
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function MarkdownLink(props: any) {
  const { node: _node, href: originalHref, children, factoryCards = true, 'data-ocman-session-reference': referenceId, ...rest } = props;
  const exploreLinks = useContext(ExploreLinksContext);
  const sessionLinks = useContext(PreviewSessionContext);
  const owner = useContext(PreviewOwnerContext);
  const href = useFreshFileURL(relativeFileURL(originalHref, owner));
  const routed = useInRouterContext();
  const factoryEnabled = useBetaFeatures((s) => s.factory);
  const path = fileLinkPath(originalHref ?? '', exploreLinks);
  const id = href?.startsWith('/session/') ? href.slice('/session/'.length) : '';
  const canonicalSession = isOcmanSessionId(id);
  if (canonicalSession && sessionLinks && routed && referenceId === id) return <SessionReference id={id}>{children}</SessionReference>;
  if (path && routed && !canonicalSession) return <ExploreFileLink {...rest} path={path}>{children}</ExploreFileLink>;
  if (/^ocman:/i.test(originalHref ?? '')) return <>{children}</>;
  if (!factoryEnabled && (props['data-ocman-card'] || href?.startsWith('/factory/'))) return <>{children}</>;
  if (factoryCards && props['data-ocman-card'] && routed) {
    return <FactoryMarkerCard epicID={props['data-ocman-epic']} issueID={props['data-ocman-issue']} action={props['data-ocman-action']}>{children}</FactoryMarkerCard>;
  }
  const action = factoryActionFromHref(href);
  if (factoryCards && action && routed) return <FactoryActionCard key={`${action.epicID}/${action.issueID}`} {...action}>{children}</FactoryActionCard>;
  const issue = href?.match(/^\/factory\/issues\/([a-z0-9-]+(?:\.\d+)+)$/);
  if (issue && routed) return <FactoryIssueReference issueID={issue[1]}>{children}</FactoryIssueReference>;
  const internal = href?.startsWith('/') && !href.startsWith('//') && !/^\/api(?:\/|$)/.test(href);
  // In-app paths must not reload the page; anchors and externals stay plain.
  if (internal && routed) return <Link {...rest} to={href}>{children}</Link>;
  const local = internal || href?.startsWith('#');
  if (/^https?:\/\//.test(href ?? '')) return <MarkdownPreviewLink {...rest} href={href} target="_blank" rel="noopener noreferrer">{children}</MarkdownPreviewLink>;
  return <a {...rest} href={href} target={local ? undefined : '_blank'} rel={local ? undefined : 'noopener noreferrer'}>{children}</a>;
}

function MarkdownTable({ node: _node, ...props }: ComponentProps<'table'> & { node?: unknown }) {
  return (
    <div role="region" aria-label="Scrollable table" tabIndex={0} style={{ maxWidth: '100%', overflowX: 'auto' }}>
      <table {...props} />
    </div>
  );
}

// Module-scoped to keep prop references stable across renders. Fresh
// array/object literals here would invalidate react-markdown's
// internal unified-processor cache on every streaming chunk.
const REMARK_PLUGINS = [remarkGfm, remarkFactoryCards, remarkFactoryIssueReferences];
const REMARK_PLUGINS_WITH_BREAKS = [...REMARK_PLUGINS, remarkBreaks];
const PROSE_PLUGINS = [remarkGfm, remarkFactoryIssueReferences];
const PROSE_PLUGINS_WITH_BREAKS = [...PROSE_PLUGINS, remarkBreaks];
const SESSION_PLUGINS = [REMARK_PLUGINS, REMARK_PLUGINS_WITH_BREAKS, PROSE_PLUGINS, PROSE_PLUGINS_WITH_BREAKS].map(plugins => [...plugins, remarkSessionReferences]);
// rehype-highlight (and the highlight.js grammars behind it) loads on first
// use; code blocks render unhighlighted until then. It builds a lowlight
// instance and registers ~37 languages each time it is attached, and
// react-markdown attaches plugins on every render; reuse one transformer.
const highlightPlugins = lazyModule(() => import('rehype-highlight').then(({ default: rehypeHighlight }) => {
  const transformer = rehypeHighlight();
  return [() => transformer];
}));
const NO_REHYPE_PLUGINS: [] = [];

function removeTrailingDuration(node: ReactNode, duration: string): ReactNode {
  let remaining = duration.length;
  const text = nodeText(node);
  let trailing = text.length - text.trimEnd().length;
  function remove(child: ReactNode): ReactNode {
    if (typeof child === 'string') {
      const end = Math.max(0, child.length - trailing);
      trailing = Math.max(0, trailing - child.length);
      const count = Math.min(remaining, end);
      remaining -= count;
      return child.slice(0, end - count) + child.slice(end);
    }
    if (isValidElement<{ children?: ReactNode }>(child)) {
      return cloneElement(child, { children: remove(child.props.children) });
    }
    const children: ReactNode[] = Children.toArray(child);
    for (let i = children.length - 1; i >= 0 && remaining > 0; i--) children[i] = remove(children[i]);
    return children;
  }
  return remove(node);
}

function containsReasoningImage(node: ReactNode): boolean {
  return Children.toArray(node).some(child => isValidElement<{ children?: ReactNode }>(child) && (
    child.type === 'img' || child.type === MarkdownImage || containsReasoningImage(child.props.children)
  ));
}

function ReasoningDuration({ startMs }: { startMs: number }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- syncs with wall clock when timer starts; Date.now() is impure in render
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [startMs]);
  return <span className="oc-reasoning-duration">{` · ${formatSeconds(Math.max(0, now - startMs) / 1000)}`}</span>;
}

function MarkdownQuote({ children, node: _node, ...props }: ComponentProps<'blockquote'> & ExtraProps) {
  const liveReasoning = useContext(LiveReasoningContext);
  const blocks: ReactNode[] = Children.toArray(children);
  const firstIndex = blocks.findIndex(child => isValidElement(child));
  const first = blocks[firstIndex];
  if (!isValidElement<{ children?: ReactNode }>(first) || (first.type !== 'p' && first.type !== MarkdownParagraph)) return <blockquote {...props}>{children}</blockquote>;
  const label = Children.toArray(first.props.children)[0];
  if (!isValidElement(label) || label.type !== 'strong' || !/^(Thinking|Thought):$/.test(nodeText(label))) {
    return <blockquote {...props}>{children}</blockquote>;
  }
  const lastIndex = blocks.findLastIndex(child => isValidElement(child));
  const tailText = nodeText(blocks[lastIndex]).trimEnd();
  const liveMatch = liveReasoning ? tailText.match(/(?:^| )· @since:(\d+)$/) : null;
  const staticDuration = liveMatch ? undefined : tailText.match(/(?:^| )· \d+(?:\.\d+)?[smhd](?: \d+[smhd])?$/)?.[0];
  const trailingToken = liveMatch?.[0] ?? staticDuration;
  if (trailingToken) blocks[lastIndex] = removeTrailingDuration(blocks[lastIndex], trailingToken);
  const liveStartMs = liveMatch ? Number(liveMatch[1]) : undefined;
  const previewBlock = blocks[firstIndex];
  const preview = (
    <span className="oc-reasoning-preview">
      <span>{isValidElement<{ children?: ReactNode }>(previewBlock) ? previewBlock.props.children : null}</span>
      {liveStartMs !== undefined
        ? <ReasoningDuration startMs={liveStartMs} />
        : staticDuration && <span className="oc-reasoning-duration">{` ${staticDuration.trimStart()}`}</span>}
    </span>
  );
  const body = blocks.slice(firstIndex + 1).filter(child => {
    if (nodeText(child).trim() || containsReasoningImage(child)) return true;
    return isValidElement(child) && child.type !== 'p' && child.type !== MarkdownParagraph;
  });
  return (
    <blockquote className="oc-reasoning">
      {body.length > 0 ? (
        <details>
          <summary>{preview}</summary>
          {body}
        </details>
      ) : <p>{preview}</p>}
    </blockquote>
  );
}

function containsFactoryCard(children: ReactNode): boolean {
  return Children.toArray(children).some((child) => {
    if (!isValidElement<{ href?: string; children?: ReactNode; 'data-ocman-card'?: string }>(child)) return false;
    return Boolean(child.props['data-ocman-card'] || factoryActionFromHref(child.props.href) || containsFactoryCard(child.props.children));
  });
}

function isStlEmbedLink(child: ReactNode, owner: string): child is ReactElement<ComponentProps<'a'>> {
  if (!isValidElement<ComponentProps<'a'>>(child) || (child.type !== MarkdownLink && child.type !== ProseMarkdownLink)) return false;
  const { href, title } = child.props;
  if (title !== 'model/stl' || !href) return false;
  if (/^(?:https?:)?\/\//i.test(href)) {
    if (!URL.canParse(href, window.location.href)) return false;
    const url = new URL(href, window.location.href);
    const legacy = ['localhost', '127.0.0.1'].includes(url.hostname) && url.port === '8228';
    if (url.origin !== window.location.origin && !legacy) return false;
  }
  return /^(?:\/api\/remote-resources\/[^/]+)?\/api\/file\/[^/?#]+(?:[?#]|$)/.test(relativeFileURL(href, owner) ?? '');
}

function MarkdownStlEmbed({ link }: { link: ReactElement<ComponentProps<'a'>> }) {
  const owner = useContext(PreviewOwnerContext);
  const url = useFreshFileURL(relativeFileURL(link.props.href, owner));
  if (!url) return link;
  return <StlPreview url={url} name={nodeText(link.props.children) || 'STL file'} fileLink={link} />;
}

// Cards and 3D previews contain block content; a paragraph cannot contain them.
function MarkdownParagraph({ children, node: _node, ...props }: ComponentProps<'p'> & ExtraProps) {
  const stlEmbeds = useContext(StlEmbedsContext);
  const owner = useContext(PreviewOwnerContext);
  const directEmbed = stlEmbeds && Children.toArray(children).some(child => isStlEmbedLink(child, owner));
  if (!containsFactoryCard(children) && !directEmbed) return <p {...props}>{children}</p>;
  return <div {...props}>{Children.map(children, child => stlEmbeds && isStlEmbedLink(child, owner) ? <MarkdownStlEmbed link={child} /> : child)}</div>;
}

const MARKDOWN_COMPONENTS = { p: MarkdownParagraph, pre: CodeBlockPre, a: MarkdownLink, img: MarkdownImage, table: MarkdownTable, blockquote: MarkdownQuote };

function ProseMarkdownLink(props: ComponentProps<'a'> & ExtraProps) {
  return <MarkdownLink {...props} factoryCards={false} />;
}

const PROSE_COMPONENTS = { ...MARKDOWN_COMPONENTS, a: ProseMarkdownLink };
type MarkdownContentProps = { text: string; preserveLineBreaks?: boolean; factoryCards?: boolean; streaming?: boolean; stlPreviews?: boolean };

// One independently parsed chunk. memo: while an answer streams only the
// last chunk's text changes, so earlier chunks skip re-parsing.
const MarkdownBlock = memo(function MarkdownBlock({
  text,
  preserveLineBreaks,
  factoryCards,
  deferHighlight,
  stlPreviews,
}: {
  text: string;
  preserveLineBreaks: boolean;
  factoryCards: boolean;
  deferHighlight: boolean;
  stlPreviews: boolean;
}) {
  const exploreLinks = useContext(ExploreLinksContext);
  const sessionLinks = useContext(PreviewSessionContext);
  const plugins = sessionLinks && text.includes('ocm_') ? SESSION_PLUGINS[(factoryCards ? 0 : 2) + Number(preserveLineBreaks)]
    : factoryCards ? (preserveLineBreaks ? REMARK_PLUGINS_WITH_BREAKS : REMARK_PLUGINS) : (preserveLineBreaks ? PROSE_PLUGINS_WITH_BREAKS : PROSE_PLUGINS);
  // Only language-tagged fences can be highlighted. Defer highlighting on an
  // unclosed trailing fence while streaming so highlight.js runs once when the
  // fence closes or the message finishes rather than on every token.
  const wantHighlight = !deferHighlight && /(?:`{3,}|~{3,})[^\S\n]*[\w+.-]/.test(text);
  const loadedHighlight = useLazyModule(highlightPlugins, wantHighlight);
  const rehypePlugins = wantHighlight ? (loadedHighlight ?? NO_REHYPE_PLUGINS) : NO_REHYPE_PLUGINS;
  return (
    <StlEmbedsContext.Provider value={stlPreviews}><ReactMarkdown
      urlTransform={exploreLinks ? exploreUrlTransform : undefined}
      remarkPlugins={plugins}
      rehypePlugins={rehypePlugins}
      components={factoryCards ? MARKDOWN_COMPONENTS : PROSE_COMPONENTS}
    >
      {text}
    </ReactMarkdown></StlEmbedsContext.Provider>
  );
});

export const MarkdownContent: FC<MarkdownContentProps> = ({ text, preserveLineBreaks = false, factoryCards = true, streaming = false, stlPreviews = false }) => {
  if (!text.trim()) return null;
  // The '\n' between chunks is the whitespace node a single parse emits
  // between top-level blocks, so the DOM is identical.
  const blocks = splitMarkdownBlocks(text);
  return blocks.map((block, i) => (
    <Fragment key={i}>
      {i > 0 && '\n'}
      <MarkdownBlock
        text={block}
        preserveLineBreaks={preserveLineBreaks}
        factoryCards={factoryCards}
        deferHighlight={streaming && i === blocks.length - 1 && hasUnclosedCodeFence(block)}
        stlPreviews={stlPreviews}
      />
    </Fragment>
  ));
};

export const MarkdownText: FC<{ text: string; status?: { type: string } }> = ({ text, status }) => text.trim() ? (
  <LinkPreviewStrip text={text}><MarkdownContent stlPreviews text={text} streaming={status?.type === 'running'} /></LinkPreviewStrip>
) : null;
