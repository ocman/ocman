// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { fetchJSON, postJSON } from '../lib/api.requests';
import { OpenTelemetrySettings } from './OpenTelemetrySettings';

vi.mock('../lib/api.requests', () => ({ fetchJSON: vi.fn(), postJSON: vi.fn() }));
beforeEach(() => vi.resetAllMocks());

function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  render(<QueryClientProvider client={client}><OpenTelemetrySettings /></QueryClientProvider>);
  return screen.getByRole('checkbox', { name: 'Allow OpenTelemetry export' });
}

it('saves the opt-out without claiming export has stopped before restart', async () => {
  vi.mocked(fetchJSON).mockResolvedValue({ allowed: true, active: true });
  vi.mocked(postJSON).mockResolvedValue({ allowed: false, active: true });
  const toggle = mount();
  expect(toggle).toBeDisabled();
  await waitFor(() => expect(toggle).toBeChecked());
  fireEvent.click(toggle);
  await waitFor(() => expect(postJSON).toHaveBeenCalledWith('/api/settings/otel-export', { allowed: false }));
  await waitFor(() => expect(toggle).not.toBeChecked());
  expect(screen.getByText(/This instance is exporting diagnostics.*after restarting Ocman/)).toBeVisible();
});

it('keeps the saved preference on a failed write', async () => {
  vi.mocked(fetchJSON).mockResolvedValue({ allowed: true, active: false });
  vi.mocked(postJSON).mockRejectedValueOnce(new Error('offline')).mockResolvedValue({ allowed: false, active: false });
  const toggle = mount();
  await waitFor(() => expect(toggle).toBeEnabled());
  expect(screen.getByText(/This instance is not exporting diagnostics/)).toBeVisible();
  fireEvent.click(toggle);
  const retry = await screen.findByRole('button', { name: 'Retry' });
  expect(toggle).toBeChecked();
  fireEvent.click(retry);
  await waitFor(() => expect(toggle).not.toBeChecked());
});

it('offers a retry if loading fails', async () => {
  vi.mocked(fetchJSON).mockRejectedValueOnce(new Error('offline')).mockResolvedValue({ allowed: false, active: false });
  const toggle = mount();
  expect(await screen.findByText('Could not load OpenTelemetry settings.')).toBeVisible();
  expect(toggle).toBeDisabled();
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  await waitFor(() => expect(toggle).toBeEnabled());
  expect(toggle).not.toBeChecked();
});
