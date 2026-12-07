// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { PageState } from './PageState';

describe('PageState', () => {

  it('announces an unavailable state and accepts recovery actions', () => {
    render(<PageState error title="Reports are unavailable" description="Server offline" icon="bi-exclamation-circle"><button>Retry</button></PageState>);
    expect(screen.getByRole('alert')).toHaveTextContent('Reports are unavailable');
    expect(screen.getByText('Server offline')).toBeVisible();
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible();
  });

});
