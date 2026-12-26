// @vitest-environment jsdom
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { IssueRow } from './IssueRow';
import type { Issue } from '../../lib/upstreamApi';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';


function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    number: 7,
    title: 'Something is broken',
    body: '',
    author: 'carol',
    status: 'open',
    updatedAt: '2025-01-01T00:00:00Z',
    labels: null,
    assignees: null,
    url: 'https://example.com/issues/7',
    host: 'example.com',
    repo: 'dries/ocman',
    ...overrides,
  };
}

afterEach(() => cleanup());

describe('IssueRow', () => {

  it('renders Markdown in an expanded forge description', () => {
    const client = new QueryClient();
    render(<QueryClientProvider client={client}><MemoryRouter>
      <IssueRow issue={makeIssue({ body: 'Follow up on **the upload fix**.' })} directory="/repo" remoteId="local" remote="origin" />
    </MemoryRouter></QueryClientProvider>);
    fireEvent.click(screen.getByRole('button', { expanded: false }));
    expect(screen.getByText('the upload fix').tagName).toBe('STRONG');
  });

});
