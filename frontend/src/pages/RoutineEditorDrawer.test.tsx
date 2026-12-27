// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import { renderWithQuery } from '../test/renderWithQuery';
import userEvent from '@testing-library/user-event';
import { api, type Routine } from '../lib/api';
import { useMachinePlatforms } from '../lib/useCapabilities';
import { RoutineEditorForm } from './RoutineEditorDrawer';

vi.mock('../lib/api', () => ({ api: { projects: vi.fn(), sessions: vi.fn(), agents: vi.fn(), sessionModels: vi.fn(), prepareSession: vi.fn(), routines: { create: vi.fn(), update: vi.fn() }, webhookInboxes: { subscribe: vi.fn(), unsubscribe: vi.fn() } } }));
vi.mock('../lib/useCapabilities', () => ({ useMachinePlatforms: vi.fn(() => []) }));

const routine: Routine = {
  id: 'r', name: 'Check', prompt: 'Inspect', directory: '/repo', remoteId: 'local', agent: '', model: '',
  sessionMode: 'new', sessionId: '', scheduleKind: 'none', scheduleConfigJSON: '{}', permissionRulesJSON: '[]',
  nextDueAt: 0, enabled: true, deleted: false, deleteAfterSuccess: false, archiveSessionAfterSuccess: false,
  notifyOnSuccess: false, createdAt: 1, updatedAt: 1,
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(useMachinePlatforms).mockReturnValue([]);
  vi.mocked(api.projects).mockResolvedValue([]);
  vi.mocked(api.sessions).mockResolvedValue([]);
  vi.mocked(api.prepareSession).mockResolvedValue({ agents: [], commands: [], models: { models: [] } } as never);
  vi.mocked(api.routines.update).mockResolvedValue(routine);
});

it('repairs a retired platform by selecting a model from a named platform tab', async () => {
  vi.mocked(useMachinePlatforms).mockReturnValue([{ id: 'work', displayName: 'Work' }, { id: 'personal', displayName: 'Personal' }] as never);
  vi.mocked(api.prepareSession).mockResolvedValue({
    platform: 'work', agents: [{ name: 'reviewer', mode: 'primary' }],
    models: { hasProviders: true, models: [
      { platform: 'work', platformName: 'Work', provider: 'openai', model: 'gpt-review', modelName: 'Review model', isAvailable: true },
      { platform: 'personal', platformName: 'Personal', provider: 'openai', model: 'gpt-review', isAvailable: true },
      { platform: 'work', provider: 'openai', model: 'hidden', hidden: true },
      { platform: 'work', provider: 'openai', model: 'unavailable', isAvailable: false },
    ] },
  } as never);
  const user = userEvent.setup();
  editor({ ...routine, platform: 'opencode', model: 'openai/gpt-review', agent: 'old-reviewer' });
  await user.click(screen.getByText('Session and model'));
  await waitFor(() => expect(screen.getByRole('combobox', { name: 'Model' })).not.toBeDisabled());
  await user.click(screen.getByRole('combobox', { name: 'Model' }));
  await user.click(screen.getByRole('tab', { name: 'Personal' }));
  expect(screen.queryByRole('option', { name: /hidden|unavailable/ })).not.toBeInTheDocument();
  await user.click(screen.getByRole('option', { name: /openai\/gpt-review/ }));
  await waitFor(() => expect(api.prepareSession).toHaveBeenLastCalledWith({ directory: '/repo', remoteId: 'local', platform: 'personal' }));
  await user.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith('r', expect.objectContaining({ model: 'personal:openai/gpt-review', agent: '' })));
});

it.each([
  ['work', 'openai/gpt-review', 'work:openai/gpt-review'],
  ['r-box:work', 'openai/gpt-review', 'work:openai/gpt-review'],
  ['work', 'work:openai/gpt-review', 'work:openai/gpt-review'],
  ['opencode', 'openai/gpt-review', 'openai/gpt-review'],
])('preserves the saved model platform: %s, %s', async (platform, model, expected) => {
  editor({ ...routine, platform, model });
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith('r', expect.objectContaining({ model: expected })));
});

function editor(value = routine) {
  renderWithQuery(<RoutineEditorForm routine={value} inboxes={[]} onClose={vi.fn()} onSaved={vi.fn()} onRefresh={vi.fn()} />);
}

it('configures a webhook project field for an unbound routine', async () => {
  const inboxes = [{ id: 'i', name: 'PRs', subscriptions: [] }] as never;
  renderWithQuery(<RoutineEditorForm routine={{ ...routine, directory: '' }} inboxes={inboxes} onClose={vi.fn()} onSaved={vi.fn()} onRefresh={vi.fn()} />);
  await userEvent.selectOptions(screen.getByLabelText('Trigger'), 'webhook:i');
  const field = screen.getByLabelText('Webhook project field');
  expect(field).toBeRequired();
  await userEvent.type(field, '/repository/clone_url');
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(api.webhookInboxes.subscribe).toHaveBeenCalledWith('i', expect.objectContaining({ projectPointer: '/repository/clone_url' })));
});

it('clears the project and shared session without changing the owning machine', async () => {
  editor({ ...routine, remoteId: 'build-box', sessionMode: 'reuse', sessionId: 'previous', scheduleKind: 'cron', scheduleConfigJSON: '{"cron":"0 9 * * *"}' });
  await userEvent.click(screen.getByRole('combobox', { name: 'Project' }));
  await userEvent.click(screen.getByRole('option', { name: 'Choose when running' }));
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith('r', expect.objectContaining({ directory: '', remoteId: 'build-box', sessionMode: 'new', sessionId: '', schedule: { kind: 'none' } })));
});

it('defaults to the current checkout and saves an explicit cleanup opt-in', async () => {
  const user = userEvent.setup();
  editor();
  await user.click(screen.getByText('Session and model'));
  expect(screen.getByLabelText('Workspace')).toHaveValue('local');
  expect(screen.queryByRole('checkbox', { name: 'Clean up worktree after a successful run' })).not.toBeInTheDocument();
  await user.selectOptions(screen.getByLabelText('Workspace'), 'worktree');
  const cleanup = screen.getByRole('checkbox', { name: 'Clean up worktree after a successful run' });
  expect(cleanup).not.toBeChecked();
  await user.click(cleanup);
  await user.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(api.routines.update).toHaveBeenCalledWith('r', expect.objectContaining({ worktree: true, cleanupWorktree: true })));
});


it('edits the reasoning effort and drops it when another model is picked', async () => {
  vi.mocked(api.prepareSession).mockResolvedValue({ platform: 'opencode', agents: [], commands: [],
    models: { models: [{ provider: 'p', model: 'm', reasoning: ['low', 'high'] }, { provider: 'p', model: 'other', reasoning: ['low'] }] } } as never);
  const user = userEvent.setup();
  editor({ ...routine, model: 'p/m', reasoning: 'low' });
  await user.click(screen.getByText('Session and model'));
  const model = screen.getByRole('combobox', { name: 'Model' });
  await waitFor(() => expect(model).not.toBeDisabled());
  expect(model).toHaveTextContent('low');
  await user.click(model);
  await user.click(await screen.findByRole('radio', { name: 'high' }));
  await user.click(screen.getByRole('button', { name: 'Save changes' }));
  await waitFor(() => expect(api.routines.update).toHaveBeenLastCalledWith('r', expect.objectContaining({ model: 'p/m', reasoning: 'high' })));
  await waitFor(() => expect(screen.getByRole('combobox', { name: 'Model' })).not.toBeDisabled());
  await user.click(screen.getByRole('combobox', { name: 'Model' }));
  await user.click(screen.getByRole('option', { name: 'p/other' }));
  expect(screen.getByRole('radio', { name: 'default' })).toBeChecked();
});

it.each([
  ['codex', 'openai/gpt', undefined],
  ['codex', 'codex:openai/gpt', undefined],
  ['cnx_work', 'openai/gpt', 'codex'],
  ['cnx_work', 'codex:openai/gpt', 'codex'],
  ['r-local:cnx_work', 'cnx_work:openai/gpt', 'codex'],
])('offers the live levels when reopening an existing-session routine: %s %s', async (platform, model, entryPlatform) => {
  vi.mocked(useMachinePlatforms).mockReturnValue([{ id: 'codex', kind: 'codex' }, { id: 'cnx_work', kind: 'codex' }] as never);
  vi.mocked(api.sessions).mockResolvedValue([{ id: 's', platform, directory: '/repo', title: 'Session' }] as never);
  vi.mocked(api.agents).mockResolvedValue([]);
  vi.mocked(api.sessionModels).mockResolvedValue({ hasProviders: true, models: [{ platform: entryPlatform, provider: 'openai', model: 'gpt', isAvailable: true, reasoning: ['low', 'high'] }] } as never);
  const user = userEvent.setup();
  editor({ ...routine, platform, model, reasoning: 'low', sessionMode: 'existing', sessionId: 's' });
  await user.click(screen.getByText('Session and model'));
  await waitFor(() => expect(api.sessionModels).toHaveBeenCalled());
  await waitFor(() => expect(screen.getByRole('combobox', { name: 'Model' })).not.toBeDisabled());
  await user.click(screen.getByRole('combobox', { name: 'Model' }));
  expect((await screen.findAllByRole('radio')).map((level) => level.textContent)).toEqual(['default', 'low', 'high']);
  expect(within(screen.getByRole('listbox')).getAllByRole('option')).toHaveLength(2);
});
