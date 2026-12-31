// @vitest-environment jsdom
import { useLayoutEffect } from 'react';
import { render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { Modal } from './Modal';

// Runs in the commit that shows the dialog, before passive effects.
function PressEscapeOnCommit() {
  useLayoutEffect(() => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
  }, []);
  return null;
}

it('closes on an Escape pressed as soon as the dialog appears', () => {
  const onClose = vi.fn();
  render(<>
    <Modal label="Example" onClose={onClose}><button type="button">Inside</button></Modal>
    <PressEscapeOnCommit />
  </>);
  expect(onClose).toHaveBeenCalledOnce();
});
