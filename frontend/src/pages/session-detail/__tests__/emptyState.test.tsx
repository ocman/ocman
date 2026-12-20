// @vitest-environment jsdom

import { describe, it, expect } from 'vitest';
import { screen, within } from '@testing-library/react';
import { renderSessionPage } from './harness';

describe('SessionDetail — empty state', () => {
  it('offers to start a session without relying on the sidebar or composer', async () => {
    renderSessionPage({ sessionId: 'new' });
    const empty = await screen.findByRole('region', { name: 'Start a session' });
    expect(within(empty).getByRole('button', { name: 'New session' })).toBeVisible();
    expect(empty).not.toHaveTextContent(/sidebar|\/new/);
  });
});
