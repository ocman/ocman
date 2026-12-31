// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { ComposerFooter } from './ComposerChrome';

const tokenStats = { input: 1, output: 1, reasoning: 0, cacheRead: 0, cacheWrite: 0, totalCost: 0.5 };

it.each([
  { tokens: 25_600, name: '25.6K (20%)', tone: null },
  { tokens: 25_601, name: '25.6K (20%)', tone: 'oc-context-warn' },
  { tokens: 51_200, name: '51.2K (40%)', tone: 'oc-context-warn' },
  { tokens: 51_201, name: '51.2K (40%)', tone: 'oc-context-danger' },
])('applies the context color for $tokens tokens', ({ tokens, name, tone }) => {
  render(<ComposerFooter isRunning={false} effectiveAgent="" effectiveModel="openai/gpt-4o" visibleDurationMs={0}
    tokenStats={tokenStats} contextTokens={tokens} />);
  const indicator = screen.getByRole('button', { name });
  expect(indicator.classList.contains('oc-context-warn')).toBe(tone === 'oc-context-warn');
  expect(indicator.classList.contains('oc-context-danger')).toBe(tone === 'oc-context-danger');
});

it('shows a reported empty context without inventing billed cost', () => {
  render(<ComposerFooter isRunning={false} effectiveAgent="" effectiveModel="" visibleDurationMs={0}
    tokenStats={{ ...tokenStats, input: 0, output: 0, totalCost: 0 }} contextTokens={0} contextLimit={50_000} />);

  expect(screen.queryByRole('button', { name: '$0.00' })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: '0 (0%)' }));
  expect(screen.getByText('0 / 50,000 (0%)')).toBeVisible();
  expect(screen.queryByText('Reported cost')).not.toBeInTheDocument();
});

it('keeps the session total visible when the active provider reports credits', () => {
  render(<ComposerFooter isRunning={false} effectiveAgent="" effectiveModel="" visibleDurationMs={0}
    tokenStats={tokenStats} estimatedCost={2}
    sessionTreeStats={{ input: 1, output: 1, totalCost: 0.5, totalEstCost: 2, totalEffectiveCost: 1.5, sessions: 1 }}
    reportedCost={{ amount: 0, currency: 'credits' }} />);

  fireEvent.click(screen.getByRole('button', { name: '$1.50' }));
  expect(screen.getByText('0 credits')).toBeVisible();
  expect(screen.getByText('$0.5000')).toBeVisible();
  expect(screen.getByText('$2.0000')).toBeVisible();
});
