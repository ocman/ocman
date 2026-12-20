// @vitest-environment jsdom

import { describe, it, expect, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { renderSessionPage } from './harness';
import { SessionEmptyDetail } from '../SessionStatusViews';

describe('SessionDetail — empty state', () => {
  it('points to the sidebar instead of duplicating its new session action', async () => {
    renderSessionPage({ sessionId: 'new' });
    const empty = await screen.findByRole('region', { name: 'Start a session' });
    expect(within(empty).getByRole('heading', { name: 'Psst… over here.' })).toBeVisible();
    expect(empty).toHaveTextContent('Pick New session in the sidebar.');
    expect(within(empty).queryByRole('button')).not.toBeInTheDocument();
  });

  it('can open the sidebar when it is hidden', () => {
    const onOpenSidebar = vi.fn();
    render(<SessionEmptyDetail onOpenSidebar={onOpenSidebar} />);

    fireEvent.click(screen.getByRole('button', { name: 'Open sidebar' }));
    expect(onOpenSidebar).toHaveBeenCalledOnce();
  });
});
