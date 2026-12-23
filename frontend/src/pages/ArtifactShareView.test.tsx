// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { ArtifactShareView } from './ArtifactShareView';

it('keeps STL links in public artifact descriptions download-only', () => {
  render(<ArtifactShareView artifact={{
    title: 'Shared bracket',
    description: '[Bracket](/api/file/L3Yu.4102444800.mac "model/stl")',
    links: [],
    files: [],
  }} />);
  expect(screen.getByRole('link', { name: 'Bracket' })).toHaveAttribute('href', '/api/file/L3Yu.4102444800.mac');
  expect(screen.queryByRole('button', { name: 'Preview 3D' })).not.toBeInTheDocument();
});
