// @vitest-environment jsdom
import { useContext } from 'react';
import { fireEvent, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { renderWithQuery } from '../../test/renderWithQuery';
import { fetchJSON } from '../../lib/api.requests';
import { HubCalendar } from './analyticsView';
import { AnalyticsCalendar } from './AnalyticsCalendar';

vi.mock('../../lib/api.requests', async (original) => ({
  ...await original<typeof import('../../lib/api.requests')>(), fetchJSON: vi.fn(),
}));

function DateProbe() {
  return <span>{useContext(HubCalendar)}</span>;
}

it('waits for the hub calendar and retries instead of using a device date', async () => {
  vi.mocked(fetchJSON).mockResolvedValueOnce({}).mockResolvedValueOnce({ today: '2025-01-03' });
  renderWithQuery(<AnalyticsCalendar><DateProbe /></AnalyticsCalendar>);
  expect(screen.getByText('Loading calendar…')).toBeVisible();
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }));
  expect(await screen.findByText('2025-01-03')).toBeVisible();
});
