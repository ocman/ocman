// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { SharedAsidesContext } from '../../lib/asideShares';
import { SkillMentionText } from './SkillMention';

it('marks only shared references and opens what was shared', () => {
  render(<SharedAsidesContext value={new Map([[1, [{ question: 'why?', answer: 'because' }]]])}><SkillMentionText text="do @btw-1, not @btw-2" /></SharedAsidesContext>);
  const chip = screen.getByRole('button', { name: 'btw-1, shared with the main agent' });
  expect(screen.getAllByRole('button')).toHaveLength(1);
  expect(chip.parentElement).toHaveTextContent('do @btw-1, not @btw-2');
  expect(screen.queryByText('because')).toBeNull();
  fireEvent.click(chip);
  expect(chip).toHaveAttribute('aria-expanded', 'true');
  expect(screen.getByText('because')).toBeVisible();
});

it('prints what was shared without opening it', () => {
  render(<SharedAsidesContext value={new Map([[1, [{ question: 'why?', answer: 'because' }]]])}><SkillMentionText text="do @btw-1" /></SharedAsidesContext>);
  act(() => { window.dispatchEvent(new Event('beforeprint')); });
  expect(screen.getByText('because')).toBeVisible();
  act(() => { window.dispatchEvent(new Event('afterprint')); });
  expect(screen.queryByText('because')).toBeNull();
});
