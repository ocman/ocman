// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { LaunchSplitButton } from './LaunchSplitButton';
import * as api from '../../lib/upstreamApi';
import userEvent from '@testing-library/user-event';
import { SIDEBAR_SESSIONS_KEY, getSidebarSessions } from '../../lib/sessionsCache';
import { queryClient } from '../../lib/queryClient';

beforeEach(() => {
  vi.restoreAllMocks();
  queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, []);
});

describe('LaunchSplitButton', () => {
  it('closes on keyboard selection and disables both controls until launch settles', async () => {
    const user = userEvent.setup();
    let finish!: (result: Awaited<ReturnType<typeof api.postHandle>>) => void;
    const spy = vi.spyOn(api, 'postHandle').mockImplementation(() => new Promise((resolve) => { finish = resolve; }));
    render(<LaunchSplitButton directory="/repo" remoteId="box" remote="origin" type="pr" number={42} crossFork={false} />);
    screen.getByRole('button', { name: 'More launch options' }).focus();
    await user.keyboard('{ArrowDown}{End}{Enter}');
    expect(spy).toHaveBeenCalledExactlyOnceWith({
      dir: '/repo', remoteId: 'box', remote: 'origin', type: 'pr', number: 42,
      mode: 'worktree', action: 'conflicts', fetchHead: false,
    });
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(screen.getByTestId('launch-default')).toBeDisabled();
    expect(screen.getByRole('button', { name: 'More launch options' })).toBeDisabled();
    finish({ childSessionId: 'fix-1', mode: 'worktree', platform: 'r-box:opencode', remoteId: 'box' });
    await waitFor(() => expect(screen.getByTestId('launch-default')).toBeEnabled());
  });

  it('preserves the action through cross-fork confirmation', async () => {
    const spy = vi.spyOn(api, 'postHandle')
      .mockRejectedValueOnce(new api.UpstreamApiError({
        error: { code: 'requires_fetch', message: 'Fetch required', fetchTarget: 'ocman/pr-42' },
      }, 409))
      .mockResolvedValue({ childSessionId: 'fix-worktree', mode: 'worktree', platform: 'opencode', remoteId: 'local' });
    render(<LaunchSplitButton directory="/repo" remoteId="local" remote="origin" type="pr" number={42} crossFork />);
    await userEvent.click(screen.getByRole('button', { name: 'More launch options' }));
    await userEvent.click(screen.getByRole('menuitem', { name: /^Address feedback in worktree/ }));
    fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }));
    await waitFor(() => expect(spy).toHaveBeenLastCalledWith(expect.objectContaining({
      mode: 'worktree', action: 'feedback', fetchHead: true,
    })));
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });

  it('drops a pending fix when the PR closes', async () => {
    const spy = vi.spyOn(api, 'postHandle').mockRejectedValue(new api.UpstreamApiError({
      error: { code: 'requires_fetch', message: 'Fetch required', fetchTarget: 'ocman/pr-42' },
    }, 409));
    const button = (open: boolean) => <LaunchSplitButton directory="/repo" remoteId="local" remote="origin" type="pr" number={42} crossFork open={open} />;
    const { rerender } = render(button(true));
    await userEvent.click(screen.getByRole('button', { name: 'More launch options' }));
    await userEvent.click(screen.getByRole('menuitem', { name: /^Fix failing checks/ }));
    await screen.findByRole('button', { name: 'Confirm' });
    rerender(button(false));
    expect(screen.queryByRole('button', { name: 'Confirm' })).not.toBeInTheDocument();
    expect(spy).toHaveBeenCalledOnce();

    spy.mockResolvedValue({ childSessionId: 'review', mode: 'session', platform: 'opencode', remoteId: 'local' });
    await userEvent.click(screen.getByRole('button', { name: 'Review in new session' }));
    await waitFor(() => expect(getSidebarSessions()[0]?.id).toBe('review'));
    expect(screen.queryByRole('button', { name: 'Confirm' })).not.toBeInTheDocument();
    expect(spy).toHaveBeenCalledTimes(2);
    expect(spy).toHaveBeenLastCalledWith(expect.objectContaining({ mode: 'session', action: 'review', fetchHead: false }));
  });

  const fixes = (mode: string) => ['Address feedback', 'Fix failing checks', 'Resolve conflicts'].map((label) => `${label} in ${mode}`);
  it.each([
    { name: 'an issue', props: { type: 'issue' as const }, main: 'Handle in new session', menu: ['Handle in new worktree'], sent: { mode: 'session', action: 'handle' } },
    { name: 'a PR', props: { type: 'pr' as const }, main: 'Review in worktree', menu: ['Review in new session', ...fixes('worktree')], sent: { mode: 'worktree', action: 'review' } },
    { name: 'a closed PR', props: { type: 'pr' as const, open: false }, main: 'Review in new session', menu: ['Review in worktree'], sent: { mode: 'session', action: 'review' } },
  ])('offers the actions for $name', async ({ props, main, menu, sent }) => {
    const spy = vi.spyOn(api, 'postHandle').mockResolvedValue({ childSessionId: 'child', mode: 'session', platform: 'opencode', remoteId: 'local' });
    render(<LaunchSplitButton directory="/repo" remoteId="local" remote="origin" number={7} crossFork={false} {...props} />);
    await userEvent.click(screen.getByRole('button', { name: 'More launch options' }));
    expect(screen.getAllByRole('menuitem').map((item) => item.textContent)).toEqual(menu);
    await userEvent.keyboard('{Escape}');
    await userEvent.click(screen.getByRole('button', { name: main }));
    expect(spy).toHaveBeenCalledExactlyOnceWith(expect.objectContaining(sent));
    await waitFor(() => expect(getSidebarSessions()).toHaveLength(sent.mode === 'session' ? 1 : 0));
  });

  it('surfaces an error when the handle fails', async () => {
    vi.spyOn(api, 'postHandle').mockRejectedValue(new Error('boom'));

    render(
      <LaunchSplitButton
        directory="/repo"
        remoteId="local"
        remote="origin"
        type="issue"
        number={9}
        crossFork={false}
      />,
    );

    fireEvent.click(screen.getByTestId('launch-default'));

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent('boom');
    });
  });

  it('surfaces a warning when the session was created without its prompt', async () => {
    vi.spyOn(api, 'postHandle').mockResolvedValue({
      childSessionId: 'child-4', mode: 'session', platform: 'opencode', remoteId: 'local',
      promptError: 'initial prompt was not sent',
    });
    render(
      <LaunchSplitButton directory="/repo" remoteId="local" remote="origin" type="issue" number={9} crossFork={false} />,
    );

    fireEvent.click(screen.getByTestId('launch-default'));

    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('initial prompt was not sent'));
    expect(getSidebarSessions()[0]?.id).toBe('child-4');
  });
});
