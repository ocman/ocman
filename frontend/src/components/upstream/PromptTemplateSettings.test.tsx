// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { PromptTemplateSettings } from './PromptTemplateSettings';
import * as api from '../../lib/upstreamApi';

const saved: api.PromptTemplates = {
  pr: 'saved pr', issue: 'saved issue', review: 'saved review',
  feedback: 'saved feedback', checks: 'saved checks', conflicts: 'saved conflicts',
};

beforeEach(() => {
  vi.restoreAllMocks();
  vi.spyOn(api, 'fetchPromptTemplates').mockResolvedValue(saved);
});

describe('PromptTemplateSettings', () => {
  it.each([
    { label: 'General PR template', key: 'pr', initial: 'Please handle PR' },
    { label: 'Issue template', key: 'issue', initial: 'Please handle issue' },
    { label: 'PR review template', key: 'review', initial: 'Please review PR' },
    { label: 'PR feedback template', key: 'feedback', initial: 'Please address the review feedback' },
    { label: 'PR failing checks template', key: 'checks', initial: 'Please fix the failing checks' },
    { label: 'PR conflicts template', key: 'conflicts', initial: 'Please resolve the merge conflicts' },
  ] as const)('loads, saves and resets the $label', async ({ label, key, initial }) => {
    const save = vi.spyOn(api, 'savePromptTemplates').mockImplementation(async (next) => ({ ...saved, ...next }));
    render(<PromptTemplateSettings />);
    const editor = await screen.findByRole('textbox', { name: label });
    expect(editor).toHaveValue(saved[key]);

    await userEvent.type(editor, ' edited');
    await userEvent.tab();
    expect(save).toHaveBeenCalledExactlyOnceWith({ [key]: `${saved[key]} edited` });

    await userEvent.click(within(screen.getByTestId(`prompt-template-${key}-template`)).getByRole('button', { name: 'Reset to default' }));
    expect(save).toHaveBeenLastCalledWith({ [key]: expect.stringContaining(initial) });
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain(initial));
  });
});
