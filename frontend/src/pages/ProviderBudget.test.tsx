// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { ProviderBudget } from './ProviderBudget';

const clock = { now: Date.now(), readAt: Date.now() };

describe('ProviderBudget', () => {
  it.each([
    [80, 'normal'], [80.1, 'warning'], [99.9, 'warning'],
    [100, 'danger'], [120, 'danger'],
  ])('accents budget usage at %s percent as %s', (spentUSD, level) => {
    render(<ProviderBudget clock={clock} budget={{ name: 'Budget', limitUSD: 100, spentUSD, remainingUSD: 100 - spentUSD }} />);
    expect(screen.getByRole('progressbar').closest('.subscription-window')).toHaveAttribute('data-usage-level', level);
  });

  it.each([[60, 'warning'], [40, 'normal']])('colors a half-elapsed monthly budget at %s percent as %s', (spentUSD, level) => {
    const resetsAt = new Date(Date.now() + 15 * 86_400_000).toISOString();
    render(<ProviderBudget clock={clock} budget={{ name: 'Personal monthly budget', limitUSD: 100, spentUSD, remainingUSD: 100 - spentUSD, resetsAt }} />);
    expect(screen.getByRole('progressbar').closest('.subscription-window')).toHaveAttribute('data-usage-level', level);
    expect(screen.getByRole('img')).toHaveAccessibleName(/of period elapsed/);
    const bar = screen.getByRole('progressbar');
    if (level === 'warning') expect(bar).toHaveAccessibleDescription('Runs out before the reset at this pace');
    else expect(bar).not.toHaveAccessibleDescription();
  });

  it.each([
    { limitUSD: 0, spentUSD: 0, percent: 100 },
    { limitUSD: 10, spentUSD: 20, percent: 100 },
    { limitUSD: 10, spentUSD: -1, percent: 0 },
  ])('bounds usage for a $limitUSD limit and $spentUSD spend', ({ limitUSD, spentUSD, percent }) => {
    render(<ProviderBudget clock={clock} budget={{ name: 'Budget', limitUSD, spentUSD, remainingUSD: 0 }} />);
    expect(screen.getByRole('progressbar')).toHaveValue(percent);
    expect(screen.queryByText(/Resets/)).not.toBeInTheDocument();
  });

  it('keeps the budget scope and per-model meaning visible', () => {
    render(<ProviderBudget clock={clock} budget={{ name: 'Personal monthly budget', description: 'Anthropic. Per-model limit; usage shown for the most-used model.', limitUSD: 100, spentUSD: 30, remainingUSD: 70 }} />);
    expect(screen.getByText('Anthropic. Per-model limit; usage shown for the most-used model.')).toBeInTheDocument();
  });
});
