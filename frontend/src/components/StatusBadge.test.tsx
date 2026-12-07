// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { render } from '@testing-library/react';
import { StatusBadge } from './StatusBadge';

describe('StatusBadge', () => {

  it('renders an unknown status verbatim rather than blank', () => {
    const { container } = render(<StatusBadge status="something-new" />);
    expect(container.querySelector('.status-indicator')?.textContent).toBe('something-new');
  });

});
