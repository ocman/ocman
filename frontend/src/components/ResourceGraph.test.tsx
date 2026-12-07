// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { ResourceGraph } from './ResourceGraph';
import { processColor, processKey } from '../lib/resourcePresentation';
import type { ResourcePoint } from '../lib/resources';

const ocman = { pid: 1, parentPid: 0, name: 'ocman', cpuPercent: 25, memoryBytes: 1024 ** 3 };
const agent = { pid: 2, parentPid: 1, name: 'agent', cpuPercent: 75, memoryBytes: 1024 ** 2 };
const history: ResourcePoint[] = [
  { timestamp: 1000, cpuPercent: 100, memoryBytes: 1025 * 1024 ** 2, processes: [ocman, agent] },
  { timestamp: 2000, cpuPercent: 25, memoryBytes: 1024 ** 3, processes: [ocman] },
];

afterEach(() => { vi.useRealTimers(); });

it('does not present an exited process value as a current measurement', () => {
  render(<ResourceGraph title="CPU" history={history} metric="cpuPercent" processes={[agent]} selected={null} onSelect={vi.fn()} />);
  fireEvent.focus(screen.getByRole('button', { name: 'CPU: agent, PID 2' }));
  expect(screen.getByRole('tooltip')).toHaveTextContent('Latest CPU: No data');
  fireEvent.blur(screen.getByRole('button'));
  expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
});

it('stacks actual per-process samples and retains the area of a process that exited', () => {
  const select = vi.fn();
  render(<ResourceGraph title="CPU" history={history} metric="cpuPercent" processes={[ocman, agent]} selected={null} onSelect={select} />);
  const first = screen.getByRole('button', { name: 'CPU: ocman, PID 1' });
  const second = screen.getByRole('button', { name: 'CPU: agent, PID 2' });
  const points = first.querySelector('polygon')!.getAttribute('points')!.split(' ');
  expect(Number(points[0].split(',')[0])).toBeCloseTo(594.0267);
  expect(points[1]).toBe('596,74');
  expect(Number(second.querySelector('circle')!.getAttribute('cx'))).toBeCloseTo(594.0267);
  expect(screen.getByText('Last 5 min')).toBeVisible();
  expect(second.querySelector('circle')).toHaveAttribute('cy', '8');
  expect(first).toHaveAttribute('fill', processColor(ocman));
  fireEvent.keyDown(second, { key: 'Enter' });
  expect(select).toHaveBeenLastCalledWith(agent);
  fireEvent.keyDown(first, { key: ' ' });
  expect(select).toHaveBeenLastCalledWith(ocman);
  fireEvent.keyDown(first, { key: 'ArrowRight' });
  expect(select).toHaveBeenCalledTimes(2);
});

it('keeps process identities separate when a PID changes parent or executable', () => {
  expect(processKey(ocman)).not.toEqual(processKey({ ...ocman, parentPid: 99 }));
  expect(processKey(ocman)).not.toEqual(processKey({ ...ocman, name: 'replacement' }));
});

it('does not draw processes without samples or report missing values as zero', () => {
  render(<ResourceGraph title="CPU" history={[history[1]]} metric="cpuPercent" processes={[agent]} selected={processKey(agent)} onSelect={vi.fn()} />);
  expect(screen.queryByRole('button')).not.toBeInTheDocument();
  expect(screen.getByText('No data')).toBeVisible();
});

