// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeAll } from 'vitest';
import { SkillPicker } from './SkillPicker';


describe('SkillPicker', () => {
  // jsdom lacks scrollIntoView, which CommandListPicker calls on mount.
  beforeAll(() => {
    Element.prototype.scrollIntoView = vi.fn();
  });

  it('shows the empty message when no skills are present', () => {
    render(
      <SkillPicker
        open
        commands={[{ name: 'init', source: 'command' }]}
        onSelect={() => {}}
        onClose={() => {}}
      />,
    );
    expect(screen.getByText('No skills found')).toBeInTheDocument();
  });
});
