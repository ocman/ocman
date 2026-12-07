// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { api } from '../../lib/api';
import { RoutinePicker } from './RoutinePicker';

vi.mock('../../lib/api', () => ({ api: { routines: { list: vi.fn() } } }));

beforeEach(() => {
  vi.clearAllMocks();
  Element.prototype.scrollIntoView = vi.fn();
});

it('shows fetch errors', async () => {
  vi.mocked(api.routines.list).mockRejectedValue(new Error('routines unavailable'));
  render(<RoutinePicker open onSelect={() => {}} onClose={() => {}} />);
  await waitFor(() => expect(screen.getByText('routines unavailable')).toBeInTheDocument());
});
