// @vitest-environment jsdom
import { useState } from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { ModelSelect } from './ModelSelect';

vi.mock('./ModelLogo', () => ({ ModelLabel: ({ children }: { children: React.ReactNode }) => children }));

const entries = [
	{ provider: 'openai', model: 'gpt-opus-mini', isAvailable: true },
	{ provider: 'anthropic', model: 'claude-opus-4', isAvailable: true, isFavorite: true },
	{ provider: 'openai', model: 'gpt-5', isAvailable: true, recentRank: 1 },
];

it('ranks search results like the picker, pinning favorites first', async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(<ModelSelect value="" models={[]} modelEntries={entries} onChange={onChange} />);
	await user.click(screen.getByRole('combobox', { name: 'Model' }));
	await user.keyboard('opus');
	const options = screen.getAllByRole('option');
	expect(options.map((o) => o.textContent)).toEqual(['anthropic/claude-opus-4', 'openai/gpt-opus-mini']);
	expect(screen.queryByText('Favorites')).not.toBeInTheDocument();
	await user.click(options[0]);
	expect(onChange).toHaveBeenCalledWith('anthropic/claude-opus-4');
});


it('nests the picked model\'s reasoning levels under the list for callers that store one', async () => {
	const user = userEvent.setup();
	const models = [{ provider: 'openai', model: 'gpt-5', reasoning: ['high', 'low'] }, { provider: 'openai', model: 'plain' }];
	const field = () => screen.getByRole('combobox', { name: 'Model' });
	const levels = () => screen.queryByRole('radiogroup', { name: 'Reasoning level' });
	function Picker({ stored = true, initial = '', level = '' }) {
		const [value, setValue] = useState(initial);
		const [effort, setEffort] = useState(level);
		return <ModelSelect value={value} models={[]} modelEntries={models} onChange={(model) => { if (model !== value) setEffort(''); setValue(model); }}
			reasoning={stored ? { value: effort, onChange: setEffort } : undefined} />;
	}
	const view = render(<Picker />);
	await user.click(field());
	expect(levels()).not.toBeInTheDocument();
	await user.click(screen.getByRole('option', { name: 'openai/gpt-5' }));
	expect(within(levels()!).getAllByRole('radio').map((r) => r.textContent)).toEqual(['default', 'low', 'high']);
	await user.click(screen.getByRole('radio', { name: 'high' }));
	expect(screen.getByRole('radio', { name: 'high' })).toBeChecked();
	// Picking the selected model again confirms and closes.
	await user.click(screen.getByRole('option', { name: 'openai/gpt-5' }));
	expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
	expect(field()).toHaveTextContent('openai/gpt-5high');
	// A model without levels closes at once.
	await user.click(field());
	await user.click(screen.getByRole('option', { name: 'openai/plain' }));
	expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
	view.unmount();

	const other = render(<Picker stored={false} initial="openai/gpt-5" />);
	await user.click(field());
	expect(levels()).not.toBeInTheDocument();
	other.unmount();

	// A saved level stays visible while the catalog is missing its model.
	render(<Picker initial="openai/gone" level="max" />);
	await user.click(field());
	expect(screen.getByRole('radio', { name: 'max' })).toBeChecked();
});
