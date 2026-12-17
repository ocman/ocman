// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { renderWithQuery } from '../test/renderWithQuery';
import { ActivityModal } from './ActivityModal';
import { useActivityModal } from '../lib/useActivityModal';
import { resources } from '../lib/resources';

vi.mock('../pages/BackgroundTasks', () => ({ BackgroundTasks: () => <p>Task list</p> }));
vi.mock('../lib/resources', () => ({ resources: vi.fn(() => new Promise(() => {})) }));
vi.mock('../lib/api', () => ({ api: { systemStats: vi.fn(() => new Promise(() => {})) } }));

function Location() {
  const { pathname, search, hash } = useLocation();
  const navigate = useNavigate();
  return <><output aria-label="Location">{pathname}{search}{hash}</output><button onClick={() => void navigate(-1)}>Back</button></>;
}

function LocalResources() {
  const { setTab } = useActivityModal();
  return <button onClick={() => setTab('resources', 'local')}>Local resources</button>;
}

it('opens local resources, clears old machine filters, preserves page scope and restores focus', async () => {
  renderWithQuery(<MemoryRouter initialEntries={['/?remoteId=box&resourceMachine=old&resourceProject=old&resourceSession=old&resourceProcess=old#anchor']}>
    <LocalResources /><ActivityModal /><Location />
  </MemoryRouter>);
  const trigger = screen.getByRole('button', { name: 'Local resources' });
  trigger.focus();
  fireEvent.click(trigger);
  expect(screen.getByRole('dialog', { name: 'Activity' })).toBeVisible();
  expect(screen.getByRole('tab', { name: 'Resources' })).toHaveAttribute('aria-selected', 'true');
  expect(screen.queryByText('Task list')).not.toBeInTheDocument();
  await waitFor(() => expect(resources).toHaveBeenCalled());
  expect(screen.getByLabelText('Location')).toHaveTextContent('?remoteId=box&activity=resources#anchor');
  const [machine, signal] = vi.mocked(resources).mock.calls.at(-1)!;
  expect(machine).toBe('local');
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Background tasks' }), { button: 0, ctrlKey: false });
  expect(await screen.findByText('Task list')).toBeVisible();
  expect(signal.aborted).toBe(true);
  fireEvent.click(screen.getByRole('button', { name: 'Close activity' }));
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(screen.getByLabelText('Location')).toHaveTextContent('?remoteId=box&resourceMachine=old&resourceProject=old&resourceSession=old&resourceProcess=old#anchor');
  expect(trigger).toHaveFocus();
});

it('closes a direct link in place so Back does not reopen the modal', () => {
  renderWithQuery(<MemoryRouter initialEntries={['/previous', '/sessions?remoteId=box&activity=resources']}>
    <ActivityModal /><Location />
  </MemoryRouter>);
  expect(screen.getByRole('tab', { name: 'Resources' })).toHaveAttribute('aria-selected', 'true');
  fireEvent.keyDown(window, { key: 'Escape' });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(screen.getByLabelText('Location')).toHaveTextContent('/sessions?remoteId=box');
  fireEvent.click(screen.getByRole('button', { name: 'Back' }));
  expect(screen.getByLabelText('Location')).toHaveTextContent('/previous');
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});
