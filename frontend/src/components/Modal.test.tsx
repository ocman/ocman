// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it } from 'vitest';
import { Modal } from './Modal';

function Harness({ children }: { children?: React.ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>Open</button>
      <div data-testid="background">
        <button type="button">Background</button>
      </div>
      {open && (
        <Modal
          label="Example"
          onClose={() => setOpen(false)}
          backdropClassName="backdrop"
          dialogClassName="dialog"
        >
          {children}
        </Modal>
      )}
    </>
  );
}

describe('Modal focus management', () => {

  it('keeps notifications interactive above the modal', async () => {
    const user = userEvent.setup();
    render(<><div><div data-prompt-toast-viewport=""><button type="button">Dismiss notification</button></div></div><Harness /></>);

    await user.click(screen.getByRole('button', { name: 'Open' }));

    expect(screen.getByRole('button', { name: 'Dismiss notification' }).closest('[inert]')).toBeNull();
  });

  it('wraps Tab only among tab stops, skipping roving tabindex="-1" controls', async () => {
    const user = userEvent.setup();
    render(
      <Harness>
        <button type="button">First</button>
        <button type="button">Checked</button>
        <button type="button" tabIndex={-1}>Unchecked</button>
      </Harness>,
    );
    await user.click(screen.getByRole('button', { name: 'Open' }));
    expect(screen.getByRole('button', { name: 'First' })).toHaveFocus();
    await user.tab({ shift: true });
    expect(screen.getByRole('button', { name: 'Checked' })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole('button', { name: 'First' })).toHaveFocus();
  });

  it('focuses its content, keeps Tab inside and restores focus on close', async () => {
    const user = userEvent.setup();
    render(
      <Harness>
        <button type="button">First</button>
        <button type="button">Last</button>
      </Harness>,
    );

    const opener = screen.getByRole('button', { name: 'Open' });
    await user.click(opener);

    const first = screen.getByRole('button', { name: 'First' });
    const last = screen.getByRole('button', { name: 'Last' });
    expect(first).toHaveFocus();

    // Background content is taken out of the tab order and the a11y tree
    // by the platform's own `inert`.
    expect(screen.getByTestId('background')).toHaveAttribute('inert');
    expect(opener).toHaveAttribute('inert');

    await user.tab();
    expect(last).toHaveFocus();
    // Tab past the last focusable cycles back into the dialog instead of
    // escaping into the page behind it.
    await user.tab();
    expect(first).toHaveFocus();
    await user.tab({ shift: true });
    expect(last).toHaveFocus();

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.getByTestId('background')).not.toHaveAttribute('inert');
    expect(opener).toHaveFocus();
  });

});
