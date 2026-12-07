// @vitest-environment jsdom
import { describe, it, expect, afterEach, beforeEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { IssueRow } from './IssueRow';
import type { Issue } from '../../lib/upstreamApi';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { useBetaFeatures } from '../../lib/betaFeatures';

beforeEach(() => useBetaFeatures.setState({ factory: true }));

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

  it('uses the shared issue-reference renderer in forge descriptions', () => {
    const client = new QueryClient();
    render(<QueryClientProvider client={client}><MemoryRouter>
      <IssueRow issue={makeIssue({ body: 'Follow up on **upload-fix.1.2**.' })} directory="/repo" remoteId="local" remote="origin" />
    </MemoryRouter></QueryClientProvider>);
    fireEvent.click(screen.getByRole('button', { expanded: false }));
    expect(screen.getByRole('button', { name: 'upload-fix.1.2' })).toHaveClass('oc-factory-issue-reference');
  });

});
