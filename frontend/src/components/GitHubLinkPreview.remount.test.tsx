// @vitest-environment jsdom
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { LinkPreviewStrip } from './GitHubLinkPreview';
import * as linkPreviewRules from '../lib/linkPreviewRules';
import * as previews from '../lib/previews';

describe('LinkPreviewStrip custom rules reload across unmount/remount', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('picks up custom rules saved while no LinkPreviewStrip was mounted', async () => {
    vi.spyOn(previews, 'loadPreviewConfig').mockResolvedValue({ providers: [], rules: [], hostKinds: [] });
    const loadRules = vi.spyOn(linkPreviewRules, 'loadLinkPreviewRules')
      .mockResolvedValueOnce([{ pattern: 'TICKET-\\d+', replacement: 'https://old.example.com/$&' }])
      .mockResolvedValueOnce([{ pattern: 'TICKET-\\d+', replacement: 'https://new.example.com/$&' }]);

    const first = render(<LinkPreviewStrip text="See TICKET-42" />);
    await waitFor(() => {
      const link = screen.getByRole('link', { name: 'TICKET-42' });
      expect(link).toHaveAttribute('href', 'https://old.example.com/TICKET-42');
    });

    // Unmount all strips (simulating navigating to Settings and saving a rule).
    first.unmount();

    // Remounting the first subscriber must reload rules and show the new destination.
    render(<LinkPreviewStrip text="See TICKET-42" />);
    await waitFor(() => {
      const link = screen.getByRole('link', { name: 'TICKET-42' });
      expect(link).toHaveAttribute('href', 'https://new.example.com/TICKET-42');
    });
    expect(loadRules).toHaveBeenCalledTimes(2);
  });
});
