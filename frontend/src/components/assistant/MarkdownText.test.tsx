// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ExploreLinksContext } from '../../lib/exploreLinks';
import { PreviewOwnerContext } from '../../lib/previews';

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

vi.mock('../model-preview/StlViewer', () => ({
  StlViewer: ({ url, name }: { url: string; name: string }) => <section aria-label={`3D preview of ${name}`} data-url={url} />,
}));

const { postJSON } = vi.hoisted(() => ({ postJSON: vi.fn() }));
vi.mock('../../lib/api.requests', async (orig) => ({ ...(await orig<typeof import('../../lib/api.requests')>()), postJSON }));

import { MarkdownContent, MarkdownText } from './MarkdownText';

describe('MarkdownText', () => {
  it('keeps historical Factory link labels readable without linking to the retired page', () => {
    render(<MemoryRouter><MarkdownContent text="[Old Epic](/factory/epics/old) and [Plugin](/plugins/factory)" /></MemoryRouter>);
    expect(screen.getByText(/Old Epic/)).toBeVisible();
    expect(screen.queryByRole('link', { name: 'Old Epic' })).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Plugin' })).toHaveAttribute('href', '/plugins/factory');
  });

  it('keeps tables in a keyboard-accessible horizontal scroll container', () => {
    render(<MarkdownContent text={'| Path | Details |\n| --- | --- |\n| `internal/very-long-path/file.go` | Content |'} />);
    const region = screen.getByRole('region', { name: 'Scrollable table' });
    expect(region).toContainElement(screen.getByRole('table'));
    expect(region).toHaveAttribute('tabindex', '0');
    expect(region).toHaveStyle({ maxWidth: '100%', overflowX: 'auto' });
    expect(screen.getByRole('cell', { name: 'Content' })).toBeInTheDocument();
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

  it('debounces rapid Mermaid diagram updates during streaming', async () => {
    vi.useFakeTimers();
    try {
      const { rerender } = render(<MarkdownText text={'```mermaid\nflowchart LR\n  A --> B\n```'} />);
      expect(screen.queryByRole('button', { name: 'Expand Mermaid diagram' })).toBeNull();

      // Update source before the 150ms debounce elapses: prior render is canceled.
      act(() => { vi.advanceTimersByTime(100); });
      rerender(<MarkdownText text={'```mermaid\nflowchart LR\n  A --> B\n  B --> C\n```'} />);
      act(() => { vi.advanceTimersByTime(100); });
      expect(screen.queryByRole('button', { name: 'Expand Mermaid diagram' })).toBeNull();

      // Once settled for 150ms, mermaid renders the latest source.
      await act(async () => { await vi.advanceTimersByTimeAsync(100); });
      expect(screen.getByRole('button', { name: 'Expand Mermaid diagram' })).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it('rewrites supported file links and leaves outside paths and unsafe URLs inactive', () => {
    const text = '[Notes](ocman://explore/file/docs/My%20notes%23.md) [Host](ocman://host/file/path) [Absolute](ocman://explore/file//work/README.md) [Traversal](ocman://explore/file/docs/%2e%2e/README.md) [Separator](ocman://explore/file/docs%2FREADME.md) [Malformed](ocman://explore/file/docs/%FF.md) [Control](ocman://explore/file/docs/%00.md) [Temp](/tmp/notes.md) [Local](file:///tmp/notes.md) [Network](file://host/work/notes.md) [Traversal file URL](file:///work/%2e%2e/notes.md) ![Local image](file:///work/image.png) ![Image](ocman://explore/file/image.png) [Web](https://example.com/)';
    const { container } = render(
      <MemoryRouter initialEntries={['/session/abc?platform=example#turn']}>
        <ExploreLinksContext.Provider value="/work">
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
    expect(container.querySelector('[href^="file:"], [href^="ocman:"], [src^="ocman:"], [src^="file:"]')).toBeNull();
  });

  it('opens absolute links inside the session checkout in Explorer', () => {
    const text = [
      '[watchlist](/Users/agent/my%20checkout/media/README.md)',
      '[Escaped name](/Users/agent/my%20checkout/media/What%3F%23.md)',
      '[Relative](media/README.md)',
      '[File URL](file:///Users/agent/my%20checkout/media/README.md)',
      '[Sibling](/Users/agent/my%20checkout-other/README.md)',
      '[Traversal](/Users/agent/my%20checkout/%2e%2e/README.md)',
      '[Encoded separator](/Users/agent/my%20checkout/media%2fREADME.md)',
      '[Settings](/settings)',
    ].join(' ');
    render(
      <MemoryRouter initialEntries={['/session/abc?ownerPlatform=example#turn']}>
        <ExploreLinksContext.Provider value="/Users/agent/my checkout/">
          <MarkdownContent text={text} />
        </ExploreLinksContext.Provider>
      </MemoryRouter>,
    );

    for (const [label, file] of [['watchlist', './media/README.md'], ['Escaped name', './media/What?#.md'], ['Relative', 'media/README.md'], ['File URL', './media/README.md']]) {
      const url = new URL((screen.getByRole('link', { name: label }) as HTMLAnchorElement).href);
      expect(url.pathname).toBe('/session/abc');
      expect(url.searchParams.get('ownerPlatform')).toBe('example');
      expect(url.searchParams.get('exploreFile')).toBe(file);
      expect(url.hash).toBe('#turn');
    }

    for (const label of ['Sibling', 'Traversal', 'Encoded separator', 'Settings']) {
      expect(screen.getByRole('link', { name: label }).getAttribute('href')).not.toContain('exploreFile');
    }
    expect(screen.getByRole('link', { name: 'Settings' })).toHaveAttribute('href', '/settings');
  });

  it.each([
    ['http://127.0.0.1:8228/api/file/token', '/api/file/token?t=1000'],
    ['https://old.ocman.example/api/artifacts/report/files/0?download=1#preview', '/api/artifacts/report/files/0?download=1#preview'],
    [`${window.location.origin}/images/chart.png`, '/images/chart.png'],
    ['/api/file/token', '/api/file/token?t=1000'],
    ['//old.ocman.example/api/file/token', '/api/file/token?t=1000'],
  ])('renders image %s with source %s in both previews', async (url, expected) => {
    const now = vi.spyOn(Date, 'now').mockReturnValue(1000);
    try {
      render(<MarkdownContent text={`![Chart](${url})`} />);
      expect(screen.getByRole('img', { name: 'Chart' })).toHaveAttribute('src', expected);
      await userEvent.setup().click(screen.getByRole('button', { name: 'Expand Chart' }));
      for (const image of screen.getAllByRole('img', { name: 'Chart' })) {
        expect(image).toHaveAttribute('src', expected);
      }
    } finally {
      now.mockRestore();
    }
  });

  it('plays embedded videos inline from a refreshed file URL', async () => {
    postJSON.mockResolvedValueOnce({ url: '/api/file/L3Yu.4102444800.fresh' });
    const { container } = render(<MarkdownContent text={'![Demo clip](/api/file/L3Yu.sig "video/mp4")'} />);
    const video = screen.getByTestId('inline-video');
    expect(video).toHaveAccessibleName('Demo clip');
    expect(video).toHaveAttribute('controls');
    expect(video).toHaveAttribute('playsinline');
    expect(video).toHaveAttribute('preload', 'metadata');
    expect(container.querySelector('img')).toBeNull();
    await waitFor(() => expect(video).toHaveAttribute('src', expect.stringMatching(/^\/api\/file\/L3Yu\.4102444800\.fresh\?t=\d+$/)));
    expect(postJSON).toHaveBeenCalledWith('/api/files/refresh', { url: '/api/file/L3Yu.sig' });
    expect(video.querySelector('a')).toHaveAttribute('href', '/api/file/L3Yu.4102444800.fresh');
  });

  it('keeps external videos as links and other titles on images', () => {
    render(<MarkdownContent text={'![Remote clip](https://cdn.example/clip.mp4 "video/mp4") ![Chart](/chart.png "Quarterly")'} />);
    expect(screen.queryByTestId('inline-video')).toBeNull();
    expect(screen.getByRole('link', { name: 'Remote clip' })).toHaveAttribute('href', 'https://cdn.example/clip.mp4');
    expect(screen.getByRole('img', { name: 'Chart' })).toHaveAttribute('title', 'Quarterly');
  });

  it('previews an embedded STL on click using its refreshed local file URL', async () => {
    postJSON.mockResolvedValueOnce({ url: '/api/file/L3Yu.4102444800.fresh' });
    const fetchPreview = vi.fn();
    vi.stubGlobal('fetch', fetchPreview);
    try {
      render(<MarkdownContent stlPreviews text={'[Bracket](/api/file/L3Yu.sig "model/stl")'} />);
      const link = screen.getByRole('link', { name: 'Bracket' });
      const preview = screen.getByRole('button', { name: 'Preview 3D' });
      expect(link).toHaveAttribute('href', '/api/file/L3Yu.sig');
      expect(link).toHaveAttribute('target', '_blank');
      expect(screen.queryByRole('region', { name: '3D preview of Bracket' })).not.toBeInTheDocument();
      expect(fetchPreview).not.toHaveBeenCalled();
      await waitFor(() => expect(link).toHaveAttribute('href', '/api/file/L3Yu.4102444800.fresh'));
      await userEvent.setup().click(preview);
      expect(await screen.findByRole('region', { name: '3D preview of Bracket' })).toHaveAttribute('data-url', expect.stringMatching(/^\/api\/file\/L3Yu\.4102444800\.fresh\?t=\d+$/));
      await userEvent.setup().click(screen.getByRole('button', { name: 'Close 3D preview' }));
      expect(screen.queryByRole('region', { name: '3D preview of Bracket' })).not.toBeInTheDocument();
      expect(fetchPreview).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('routes remote STL previews to the owner and leaves external model links as links', async () => {
    render(<PreviewOwnerContext.Provider value="box"><MarkdownContent stlPreviews text={'[Remote](/api/file/L3Yu.4102444800.mac "model/stl") [External](https://example.com/model.stl "model/stl")'} /></PreviewOwnerContext.Provider>);
    expect(screen.getByRole('link', { name: 'Remote' })).toHaveAttribute('href', '/api/remote-resources/box/api/file/L3Yu.4102444800.mac');
    expect(screen.getByRole('button', { name: 'Preview 3D' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'External' })).toHaveAttribute('href', 'https://example.com/model.stl');
    await userEvent.setup().click(screen.getByRole('button', { name: 'Preview 3D' }));
    expect(await screen.findByRole('region', { name: '3D preview of Remote' })).toHaveAttribute('data-url', expect.stringMatching(/^\/api\/remote-resources\/box\/api\/file\/L3Yu\.4102444800\.mac\?t=\d+$/));
  });

  it('keeps formatted and nested STL links valid while only previewing direct eligible links', () => {
    const { container } = render(<MarkdownContent stlPreviews text={'[**Bracket**](/api/file/L3Yu.4102444800.mac "model/stl")\n\n*See [Nested](/api/file/L3Yu.4102444800.mac "model/stl")*\n\n[External](https://example.com/model.stl "model/stl")'} />);
    const bracket = screen.getByRole('link', { name: 'Bracket' });
    expect(bracket.querySelector('strong')).toHaveTextContent('Bracket');
    expect(bracket).toHaveAttribute('target', '_blank');
    expect(screen.getAllByRole('button', { name: 'Preview 3D' })).toHaveLength(1);
    expect(screen.getByRole('link', { name: 'Nested' }).closest('p')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'External' }).closest('p')).toBeInTheDocument();
    expect(container.querySelector('p div')).toBeNull();
  });

  it('keeps the message visible when an STL link has a malformed URL', () => {
    render(<MarkdownContent stlPreviews text={'[Malformed](http://% "model/stl") and [Still here](/ok)'} />);
    expect(screen.getByRole('link', { name: 'Still here' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Preview 3D' })).not.toBeInTheDocument();
  });

  it('shows the source when Mermaid cannot render it', async () => {
    renderDiagram.mockRejectedValueOnce(new Error('invalid diagram'));
    render(<MarkdownText text={'```mermaid\nnot a diagram\n```'} />);

    expect(await screen.findByText('not a diagram')).toBeInTheDocument();
  });

  it('defers syntax highlighting on an unclosed trailing code fence while streaming', async () => {
    const unclosed = '```ts\nconst answer = 42;\n';
    const { container, rerender } = render(
      <MarkdownText text={unclosed} status={{ type: 'running' }} />,
    );
    expect(container.querySelector('.hljs')).toBeNull();

    // Closing the fence while still streaming triggers syntax highlighting.
    rerender(<MarkdownText text={`${unclosed}\`\`\``} status={{ type: 'running' }} />);
    await waitFor(() => {
      expect(container.querySelector('.hljs')).not.toBeNull();
    });

    // Once highlight.js is loaded, a new unclosed streaming fence still defers
    // highlighting until streaming completes.
    rerender(<MarkdownText text={'```ts\nconst next = 99;\n'} status={{ type: 'running' }} />);
    expect(container.querySelector('.hljs')).toBeNull();

    rerender(<MarkdownText text={'```ts\nconst next = 99;\n'} status={{ type: 'complete' }} />);
    await waitFor(() => {
      expect(container.querySelector('.hljs')).not.toBeNull();
    });
  });

  it('keeps completed labeled fences highlighted in reference-linked chunks when a later fence is still open', async () => {
    const mixed = [
      'See [docs][ref].',
      '',
      '```ts',
      'const completed = 1;',
      '```',
      '',
      '```ts',
      'const streaming = 2;',
      '',
      '[ref]: https://example.com',
    ].join('\n');
    const { container } = render(
      <MarkdownText text={mixed} status={{ type: 'running' }} />,
    );
    await waitFor(() => {
      const highlighted = container.querySelectorAll('code.hljs');
      expect(highlighted.length).toBeGreaterThanOrEqual(1);
      expect(highlighted[0]).toHaveTextContent('const completed = 1;');
    });
  });
});
