// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { PreviewOwnerContext } from '../../lib/previews';
import { ExploreLinksContext } from '../../lib/exploreLinks';

class ResizeObserver {
  observe() {}
  disconnect() {}
  unobserve() {}
}
vi.stubGlobal('ResizeObserver', ResizeObserver);

const { initializeMermaid, renderDiagram } = vi.hoisted(() => ({
  initializeMermaid: vi.fn(),
  renderDiagram: vi.fn(),
}));
vi.mock('mermaid', () => ({
  default: {
    initialize: initializeMermaid,
    render: renderDiagram,
  },
}));

import { MarkdownContent, MarkdownText } from './MarkdownText';

describe('MarkdownText', () => {
  it('keeps tables in a keyboard-accessible horizontal scroll container', () => {
    render(<MarkdownContent text={'| Path | Details |\n| --- | --- |\n| `internal/very-long-path/file.go` | Content |'} />);
    const region = screen.getByRole('region', { name: 'Scrollable table' });
    expect(region).toContainElement(screen.getByRole('table'));
    expect(region).toHaveAttribute('tabindex', '0');
    expect(region).toHaveStyle({ maxWidth: '100%', overflowX: 'auto' });
    expect(screen.getByRole('cell', { name: 'Content' })).toBeInTheDocument();
  });

  it('preserves soft line breaks when requested without changing hard breaks or code', () => {
    const text = 'First\nSecond\n\nHard  \nbreak\n\n```text\n  indented\n    code\n```';
    const { container, rerender } = render(<MarkdownContent text={text} />);
    expect(container.querySelectorAll('br')).toHaveLength(1);
    rerender(<MarkdownContent text={text} preserveLineBreaks />);
    expect(container.querySelectorAll('br')).toHaveLength(2);
    expect(container.querySelector('pre code')?.textContent).toBe('  indented\n    code\n');
  });

  beforeEach(() => {
    renderDiagram.mockReset().mockResolvedValue({ svg: '<svg aria-label="diagram"></svg>' });
  });

  it('renders mermaid code blocks as diagrams', async () => {
    render(<MarkdownText text={'```mermaid\nflowchart LR\n  A --> B\n```'} />);

    await waitFor(() => expect(renderDiagram).toHaveBeenCalledWith(expect.any(String), 'flowchart LR\n  A --> B\n'));
    expect(initializeMermaid).toHaveBeenCalledWith(expect.objectContaining({
      theme: 'base',
      themeVariables: expect.objectContaining({
        darkMode: true,
        signalTextColor: '#cdd6f4',
        signalColor: '#a6adc8',
      }),
    }));
    expect(screen.getByLabelText('diagram')).toBeInTheDocument();
  });

  it('opens Mermaid diagrams in a zoomable modal', async () => {
    const user = userEvent.setup();
    render(<MarkdownText text={'```mermaid\nflowchart LR\n  A --> B\n```'} />);

    await user.click(await screen.findByRole('button', { name: 'Expand Mermaid diagram' }));
    const dialog = await screen.findByRole('dialog', { name: 'Mermaid diagram' });
    const diagram = dialog.querySelector<HTMLElement>('.oc-mermaid-modal-diagram');

    expect(dialog.parentElement?.parentElement).toBe(document.body);
    expect(screen.getByLabelText('Mermaid diagram viewport')).toBeInTheDocument();
    expect(diagram).toBeInTheDocument();
    expect(screen.getByText('100%')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Zoom in' }));
    expect(screen.getByText('125%')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Zoom out' }));
    expect(screen.getByText('100%')).toBeInTheDocument();

    const viewport = screen.getByLabelText('Mermaid diagram viewport');
    fireEvent.touchStart(viewport, { touches: [{ clientX: 50, clientY: 100, pageX: 50, pageY: 100 }, { clientX: 150, clientY: 100, pageX: 150, pageY: 100 }] });
    fireEvent.touchMove(viewport, { touches: [{ clientX: 25, clientY: 100, pageX: 25, pageY: 100 }, { clientX: 175, clientY: 100, pageX: 175, pageY: 100 }] });
    expect(screen.getByText('180%')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Close diagram' }));
    expect(dialog).not.toBeInTheDocument();
  });

  it('opens embedded images in a wheel-zoomable modal', async () => {
    const user = userEvent.setup();
    render(<MarkdownText text="![Garden wiring](/api/file/token)" />);

    await user.click(screen.getByRole('button', { name: 'Expand Garden wiring' }));
    const dialog = await screen.findByRole('dialog', { name: 'Garden wiring' });
    const viewport = screen.getByLabelText('Garden wiring viewport');

    expect(dialog.parentElement?.parentElement).toBe(document.body);
    expect(screen.getByText('100%')).toBeInTheDocument();
    fireEvent.wheel(viewport, { deltaY: -100 });
    await waitFor(() => expect(screen.queryByText('100%')).not.toBeInTheDocument());
  });

  it('rewrites only checkout-relative Ocman file links into session Explorer links', () => {
    const text = '[Notes](ocman://explore/file/docs/My%20notes%23.md) [Host](ocman://host/file/path) [Absolute](ocman://explore/file//work/README.md) [Traversal](ocman://explore/file/docs/%2e%2e/README.md) [Separator](ocman://explore/file/docs%2FREADME.md) [Malformed](ocman://explore/file/docs/%FF.md) [Control](ocman://explore/file/docs/%00.md) [Local](file:///work/notes.md) ![Image](ocman://explore/file/image.png) [Web](https://example.com/)';
    const { container } = render(
      <MemoryRouter initialEntries={['/session/abc?platform=example#turn']}>
        <ExploreLinksContext.Provider value>
          <MarkdownContent text={text} />
        </ExploreLinksContext.Provider>
      </MemoryRouter>,
    );
    const link = screen.getByRole('link', { name: 'Notes' });
    const url = new URL((link as HTMLAnchorElement).href);
    expect(url.pathname).toBe('/session/abc');
    expect(url.searchParams.get('platform')).toBe('example');
    expect(url.searchParams.get('exploreFile')).toBe('docs/My notes#.md');
    expect(url.hash).toBe('#turn');
    expect(screen.getByRole('link', { name: 'Web' })).toHaveAttribute('href', 'https://example.com/');
    expect(screen.getAllByRole('link')).toHaveLength(2);
    expect(container.querySelector('[href^="file:"], [href^="ocman:"], [src^="ocman:"]')).toBeNull();
  });

  it('leaves file links inactive outside a session', () => {
    const { container } = render(<MarkdownContent text="[Notes](ocman://explore/file/docs/notes.md)" />);
    expect(screen.getByText('Notes')).toBeInTheDocument();
    expect(container.querySelector('[href^="ocman:"]')).toBeNull();
  });

  it('keeps the session open when clicking a checkout-relative Markdown file link', async () => {
    const entry = '/session/abc?ownerPlatform=box%3Aconnection#turn';
    const previous = window.location.href;
    window.history.replaceState(null, '', entry);
    function Session() {
      const { search, hash } = useLocation();
      return <ExploreLinksContext.Provider value>
        <MarkdownContent text="[Automation](hass/sun-screens/sun-screens.yaml) [Notes](hass/sun-screens/README.md)" />
        <output>{search}{hash}</output>
      </ExploreLinksContext.Provider>;
    }
    try {
      render(<MemoryRouter initialEntries={[entry]}><Routes>
        <Route path="/session/:id" element={<Session />} />
        <Route path="*" element={<p>Page not found</p>} />
      </Routes></MemoryRouter>);
      for (const [label, path] of [['Automation', 'hass/sun-screens/sun-screens.yaml'], ['Notes', 'hass/sun-screens/README.md']]) {
        const link = screen.getByRole('link', { name: label });
        const expected = `?ownerPlatform=box%3Aconnection&exploreFile=${encodeURIComponent(path)}#turn`;
        await userEvent.setup().click(link);
        expect(screen.queryByText('Page not found'), link.getAttribute('href') ?? '').not.toBeInTheDocument();
        expect(screen.getByRole('status')).toHaveTextContent(expected);
      }
    } finally {
      window.history.replaceState(null, '', previous);
    }
  });

  it('navigates to a sibling session from an Explorer-enabled conversation', async () => {
    const entry = '/session/abc';
    const sibling = 'ocm_12345678-9abc-4def-8123-456789abcdef';
    const previous = window.location.href;
    window.history.replaceState(null, '', entry);
    function Destination() {
      const { pathname, search } = useLocation();
      return <output>{pathname}{search}</output>;
    }
    try {
      render(<MemoryRouter initialEntries={[entry]}><Routes>
        <Route path={entry} element={<ExploreLinksContext.Provider value>
          <MarkdownContent text={`[Other session](./${sibling}) [File](ocman://explore/file/${sibling})`} />
        </ExploreLinksContext.Provider>} />
        <Route path="/session/:id" element={<Destination />} />
      </Routes></MemoryRouter>);
      expect(screen.getByRole('link', { name: 'File' })).toHaveAttribute('href', `${entry}?exploreFile=${sibling}`);
      await userEvent.setup().click(screen.getByRole('link', { name: 'Other session' }));
      expect(screen.getByRole('status').textContent).toBe(`/session/${sibling}`);
    } finally {
      window.history.replaceState(null, '', previous);
    }
  });

  it('routes remote embeds and artifact pages through their owner', () => {
    render(<MemoryRouter><PreviewOwnerContext.Provider value="box"><MarkdownContent text="![Remote](http://localhost:8228/api/file/token) [Report](http://localhost:8228/artifacts/report) [Download](/api/artifacts/report/files/0)" /></PreviewOwnerContext.Provider></MemoryRouter>);
    expect(screen.getByRole('img', { name: 'Remote' })).toHaveAttribute('src', '/api/remote-resources/box/api/file/token');
    expect(screen.getByRole('link', { name: 'Report' })).toHaveAttribute('href', '/artifacts/report?remoteId=box');
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute('href', '/api/remote-resources/box/api/artifacts/report/files/0');
  });

  it.each(['other', 'local'])('preserves explicit artifact owner %s in a remote preview', (owner) => {
    render(<MemoryRouter><PreviewOwnerContext.Provider value="box"><MarkdownContent text={`[Report](/artifacts/report?remoteId=${owner}&file=1#preview)`} /></PreviewOwnerContext.Provider></MemoryRouter>);
    expect(screen.getByRole('link', { name: 'Report' })).toHaveAttribute('href', `/artifacts/report?remoteId=${owner}&file=1#preview`);
  });

  it.each(['', window.location.origin, 'http://localhost:8228', 'http://127.0.0.1:8228'])('routes owner-qualified artifact pages from app origin %s', (origin) => {
    render(<MemoryRouter><PreviewOwnerContext.Provider value="box"><MarkdownContent text={`[Report](${origin}/artifacts/report?file=1#preview)`} /></PreviewOwnerContext.Provider></MemoryRouter>);
    expect(screen.getByRole('link', { name: 'Report' })).toHaveAttribute('href', '/artifacts/report?file=1&remoteId=box#preview');
  });

  it.each([
    ['http://127.0.0.1:8228/api/file/token', '/api/file/token'],
    ['https://old.ocman.example/api/artifacts/report/files/0?download=1#preview', '/api/artifacts/report/files/0?download=1#preview'],
    [`${window.location.origin}/images/chart.png`, '/images/chart.png'],
    ['/api/file/token', '/api/file/token'],
    ['//old.ocman.example/api/file/token', '/api/file/token'],
  ])('renders image %s with source %s in both previews', async (url, expected) => {
    render(<MarkdownContent text={`![Chart](${url})`} />);
    expect(screen.getByRole('img', { name: 'Chart' })).toHaveAttribute('src', expected);
    await userEvent.setup().click(screen.getByRole('button', { name: 'Expand Chart' }));
    for (const image of screen.getAllByRole('img', { name: 'Chart' })) {
      expect(image).toHaveAttribute('src', expected);
    }
  });

  it.each(['https://example.com/chart.png', 'https://example.com/api/file/token/extra'])('requires consent for external image %s', async url => {
    const { container } = render(<MarkdownContent text={`![Chart](${url})`} />);
    expect(container.querySelector('img, iframe')).toBeNull();
    await userEvent.setup().click(screen.getByRole('button', { name: 'Load external image from example.com' }));
    expect(screen.getByTitle('External image: Chart')).toHaveAttribute('sandbox', '');
    expect(screen.getByTitle('External image: Chart')).toHaveAttribute('src', `/api/previews/external-image?url=${encodeURIComponent(url)}`);
  });

  it('re-mints stale embedded file URLs for images and links', async () => {
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) => {
      const { url } = JSON.parse(String(init?.body)) as { url: string };
      return new Response(JSON.stringify({ url: `${url}.fresh` }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    vi.stubGlobal('fetch', fetchMock);
    try {
      render(<MarkdownContent text={'![Stale](/api/file/L3g.c2ln)\n\n[Doc](/api/file/L2Q.c2ln)'} />);
      await waitFor(() => expect(screen.getByRole('img', { name: 'Stale' })).toHaveAttribute('src', '/api/file/L3g.c2ln.fresh'));
      await waitFor(() => expect(screen.getByRole('link', { name: 'Doc' })).toHaveAttribute('href', '/api/file/L2Q.c2ln.fresh'));
      expect(fetchMock.mock.calls.every(([url]) => String(url).endsWith('/api/files/refresh'))).toBe(true);
    } finally {
      vi.unstubAllGlobals();
      vi.stubGlobal('ResizeObserver', ResizeObserver);
    }
  });

  it('uses the proxy origin for existing embedded file links', () => {
    render(<MarkdownContent text="[Report](http://localhost:8228/api/file/token)" />);
    expect(screen.getByRole('link', { name: 'Report' })).toHaveAttribute('href', '/api/file/token');
  });

  it('preserves email links and malformed URLs', () => {
    render(<MarkdownContent text="[Email](mailto:user@example.com) [Invalid](http://%invalid)" />);
    expect(screen.getByRole('link', { name: 'Email' })).toHaveAttribute('href', 'mailto:user@example.com');
    expect(screen.getByRole('link', { name: 'Invalid' })).toHaveAttribute('href', 'http://%invalid');
  });

  it('keeps ordinary code blocks unchanged', () => {
    render(<MarkdownText text={'```ts\nconst answer = 42\n```'} />);

    expect(screen.getByTitle('Copy code')).toBeInTheDocument();
    expect(renderDiagram).not.toHaveBeenCalled();
  });

  it('opens internal links here and external links in a new window', () => {
    render(<MarkdownText text="[Plan session](/session/plan-session) [Docs](https://example.com/docs)" />);

    expect(screen.getByRole('link', { name: 'Plan session' })).not.toHaveAttribute('target');
    expect(screen.getByRole('link', { name: 'Docs' })).toHaveAttribute('target', '_blank');
  });

  it('routes in-app links through the router instead of reloading the page', async () => {
    const user = userEvent.setup();
    render(<MemoryRouter initialEntries={['/session/one']}>
      <Routes>
        <Route path="/session/one" element={<MarkdownText text="[Plan session](/session/plan-session)" />} />
        <Route path="/session/plan-session" element={<p>Landed on the plan session</p>} />
      </Routes>
    </MemoryRouter>);

    await user.click(screen.getByRole('link', { name: 'Plan session' }));
    expect(await screen.findByText('Landed on the plan session')).toBeInTheDocument();
  });

  it('routes absolute artifact links inside the app and preserves query and fragment', async () => {
    const user = userEvent.setup();
    function ArtifactDestination() {
      const location = useLocation();
      return <p>{location.pathname + location.search + location.hash}</p>;
    }
    render(<MemoryRouter initialEntries={['/session/one']}>
      <Routes>
        <Route path="/session/one" element={<MarkdownText text={`[Report](${window.location.origin}/artifacts/report?file=0#preview)`} />} />
        <Route path="/artifacts/report" element={<ArtifactDestination />} />
      </Routes>
    </MemoryRouter>);

    const link = screen.getByRole('link', { name: 'Report' });
    expect(link).not.toHaveAttribute('target');
    await user.click(link);
    expect(await screen.findByText('/artifacts/report?file=0#preview')).toBeInTheDocument();
  });

  it.each(['local', 'box'])('keeps artifacts on other origins external for owner %s, including protocol-relative links', (owner) => {
    render(<MemoryRouter>
      <PreviewOwnerContext.Provider value={owner}>
        <MarkdownText text="[Other report](https://example.com/artifacts/report) [Protocol relative](//example.com/artifacts/report) [Section](#section)" />
      </PreviewOwnerContext.Provider>
    </MemoryRouter>);

    expect(screen.getByRole('link', { name: 'Other report' })).toHaveAttribute('href', 'https://example.com/artifacts/report');
    expect(screen.getByRole('link', { name: 'Protocol relative' })).toHaveAttribute('href', '//example.com/artifacts/report');
    expect(screen.getByRole('link', { name: 'Other report' })).toHaveAttribute('target', '_blank');
    expect(screen.getByRole('link', { name: 'Protocol relative' })).toHaveAttribute('target', '_blank');
    expect(screen.getByRole('link', { name: 'Section' })).not.toHaveAttribute('target');
  });

  it.each(['', window.location.origin])('keeps artifact file resources as ordinary anchors with prefix %s', (origin) => {
    render(<MemoryRouter>
      <MarkdownText text={`[Download report](${origin}/api/artifacts/report/files/0?download=1#page=2)`} />
    </MemoryRouter>);

    const link = screen.getByRole('link', { name: 'Download report' });
    expect(link).toHaveAttribute('href', '/api/artifacts/report/files/0?download=1#page=2');
    expect(link).toHaveAttribute('target', '_blank');
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');
  });

  it('shows the source when Mermaid cannot render it', async () => {
    renderDiagram.mockRejectedValueOnce(new Error('invalid diagram'));
    render(<MarkdownText text={'```mermaid\nnot a diagram\n```'} />);

    expect(await screen.findByText('not a diagram')).toBeInTheDocument();
  });
});
