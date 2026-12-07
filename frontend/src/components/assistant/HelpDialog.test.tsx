// @vitest-environment jsdom
import { describe, it, expect } from 'vitest';
import { render } from '@testing-library/react';
import { HelpDialog } from './HelpDialog';
import type { SlashCommand } from '../../lib/api';

const commands: SlashCommand[] = [
  { name: 'model', description: 'Change the active model' },
  { name: 'archive', description: 'Archive this session' },
  { name: 'noop' },
];

describe('HelpDialog', () => {
  it('renders nothing when closed', () => {
    const { container } = render(
      <HelpDialog open={false} commands={commands} onClose={() => {}} />,
    );
    expect(container.firstChild).toBeNull();
  });

});
