// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it } from 'vitest';
import { useUiStore } from '../../lib/uiStore';
import { RightPanelPlaceholder, SessionSidebarPlaceholder } from './SidebarPlaceholders';

beforeEach(() => useUiStore.setState({ sidebarWidth: 300, changesSidebarWidth: 420, changesSidebarOpenTabs: ['session'] }));
afterEach(() => { cleanup(); useUiStore.setState(useUiStore.getInitialState()); });

it('reserves the saved session sidebar width', () => {
  render(<SessionSidebarPlaceholder />);
  expect(screen.getByRole('status').parentElement).toHaveStyle({ width: '300px' });
});

it('reserves the saved details panel width', () => {
  render(<RightPanelPlaceholder />);
  expect(screen.getByRole('complementary', { name: 'Changes' })).toHaveStyle({ width: '420px' });
  expect(screen.getByRole('status')).toHaveTextContent('Loading details…');
});

it('reserves only the icon strip when no details tab is open', () => {
  useUiStore.setState({ changesSidebarOpenTabs: [] });
  render(<RightPanelPlaceholder />);
  const panel = screen.getByRole('complementary', { name: 'Changes' });
  expect(panel).toHaveStyle({ width: '36px' });
  expect(panel).toHaveClass('collapsed');
  expect(screen.queryByRole('status')).not.toBeInTheDocument();
});
