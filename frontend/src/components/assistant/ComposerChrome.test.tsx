// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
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

