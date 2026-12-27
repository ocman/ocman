// @vitest-environment jsdom
import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { SubscriptionChartData } from './SubscriptionChartData';

describe('SubscriptionChartData', () => {
  it('shows plotted windows and budgets, keeping missing readings distinct from zero', () => {
    const now = 1793549400000;
    const at = now - 300_000;
    render(<SubscriptionChartData name="Codex subscription usage history" min={now - 86_400_000} max={now} days={1} series={[
      { key: 'window:5h', label: '5 hours', data: [
        { x: now - 86_400_001, y: 90 }, { x: at, y: null }, { x: now - 1, y: null, lineBreak: true },
        { x: now, y: 42.125 }, { x: now + 1, y: 99 },
      ] },
      { key: 'budget:monthly', label: 'Monthly · Personal', data: [{ x: at, y: 0 }, { x: now, y: 20 }] },
    ]} />);
    fireEvent.click(screen.getByRole('button', { name: 'View chart data' }));
    const table = screen.getByRole('table', { name: 'Codex subscription usage history data' });
    const rows = within(table).getAllByRole('row').slice(1);
    expect(rows.map(row => within(row).getAllByRole('cell').slice(1).map(cell => cell.textContent))).toEqual([
      ['5 hours', '42.125%'], ['Monthly · Personal', '20%'], ['5 hours', 'No reading'], ['Monthly · Personal', '0%'],
    ]);
    expect(within(rows[2]).getByRole('time')).toHaveAttribute('datetime', new Date(at).toISOString());
  });

  it('pages long ranges without mounting every row and resets to the latest rows on range change', () => {
    const now = 1793549400000;
    const data = Array.from({ length: 53 }, (_, index) => ({ x: now - (52 - index) * 300_000, y: index }));
    const series = [{ key: 'window:5h', label: '5 hours', data }];
    const view = render(<SubscriptionChartData name="Codex" min={0} max={now} series={series} days={0} />);
    fireEvent.click(screen.getByRole('button', { name: 'View chart data' }));
    const rows = () => within(screen.getByRole('table')).getAllByRole('row');
    const older = screen.getByRole('button', { name: 'Older readings' });
    const newer = screen.getByRole('button', { name: 'Newer readings' });
    expect(newer).toHaveAttribute('aria-disabled', 'true');
    fireEvent.click(newer);
    expect(rows()).toHaveLength(26);
    expect(rows()[1]).toHaveTextContent('52%');
    fireEvent.click(older);
    expect(screen.getByRole('status')).toHaveTextContent('Rows 26–50 of 53');
    fireEvent.click(older);
    expect(older).toHaveAttribute('aria-disabled', 'true');
    fireEvent.click(older);
    expect(rows()).toHaveLength(4);
    expect(rows()[3]).toHaveTextContent('0%');
    fireEvent.click(newer);
    expect(rows()[1]).toHaveTextContent('27%');
    view.rerender(<SubscriptionChartData name="Codex" min={now - 86_400_000} max={now} series={series} days={1} />);
    expect(rows()[1]).toHaveTextContent('52%');
  });

  it('explains when the displayed period has no readings', () => {
    render(<SubscriptionChartData name="Codex" days={7} min={0} max={1} series={[]} />);
    fireEvent.click(screen.getByRole('button', { name: 'View chart data' }));
    expect(screen.getByText('No readings in this period.')).toBeVisible();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
  });
});
