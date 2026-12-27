// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { SettingNumber, SettingText } from './SettingRow';
import { useSettingSave } from '../lib/useSaveStatus';

// Wrappers so the control uses the live hook value (state updates re-render).

function NumberFixture({ onSave }: { onSave: (next: number) => void }) {
  const save = useSettingSave();
  return (
    <SettingNumber ariaLabel="n" unit="days" min={1} max={365} value={1} parse={(raw) => raw * 24} save={save} onSave={onSave} />
  );
}

describe('SettingNumber', () => {
  it('parses the raw value before saving', async () => {
    let saved: number | null = null;
    render(<NumberFixture onSave={(next) => { saved = next; }} />);
    fireEvent.change(screen.getByLabelText('n'), { target: { value: '2' } });
    fireEvent.blur(screen.getByLabelText('n'));
    await waitFor(() => expect(saved).toBe(48));
  });

  // Saving per keystroke stored 3 on the way to 30 and then dropped the 0.
  it('saves a typed number once, when it is complete', async () => {
    const user = userEvent.setup();
    const saved: number[] = [];
    render(<NumberFixture onSave={(next) => { saved.push(next / 24); }} />);
    const input = screen.getByLabelText('n');
    await user.clear(input);
    await user.type(input, '30');
    expect(saved).toEqual([]);
    expect(input).toHaveValue(30);
    await user.keyboard('{Enter}');
    expect(saved).toEqual([30]);
  });

  it('keeps the stored value when the field is left empty, and stays in range', async () => {
    const user = userEvent.setup();
    const saved: number[] = [];
    render(<NumberFixture onSave={(next) => { saved.push(next / 24); }} />);
    const input = screen.getByLabelText('n');
    await user.clear(input);
    await user.tab();
    expect(input).toHaveValue(1);
    expect(saved).toEqual([]);
    await user.clear(input);
    await user.type(input, '999');
    await user.tab();
    expect(saved).toEqual([365]);
  });
});

function TextFixture({ onSave }: { onSave: (next: string) => void }) {
  const save = useSettingSave();
  return <SettingText ariaLabel="x" value="a" save={save} onSave={onSave} />;
}

describe('SettingText', () => {
  it('saves changed values on blur and Enter only', async () => {
    const saved: string[] = [];
    render(<TextFixture onSave={(next) => { saved.push(next); }} />);
    const input = screen.getByLabelText('x');
    fireEvent.blur(input);
    fireEvent.change(input, { target: { value: 'b' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    fireEvent.change(input, { target: { value: 'c' } });
    fireEvent.blur(input);
    await waitFor(() => expect(saved).toEqual(['b', 'c']));
  });
});

