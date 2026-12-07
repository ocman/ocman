// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { BetaFeaturesSettings } from './BetaFeaturesSettings';
import { useBetaFeatures } from '../lib/betaFeatures';
import { fetchJSON } from '../lib/api.requests';

vi.mock('../lib/api.requests', () => ({ fetchJSON: vi.fn(), postJSON: vi.fn() }));
beforeEach(() => {
  vi.resetAllMocks();
  useBetaFeatures.setState({ factory: false, loaded: false, error: false });
});
afterEach(() => { cleanup(); vi.useRealTimers(); });

it('offers retry after a failed load', async () => {
  useBetaFeatures.setState({ error: true });
  vi.mocked(fetchJSON).mockResolvedValue({ factory: false });
  render(<BetaFeaturesSettings />);
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  await waitFor(() => expect(screen.getByRole('checkbox')).toBeEnabled());
  expect(screen.queryByText('Could not load beta features.')).not.toBeInTheDocument();
});

