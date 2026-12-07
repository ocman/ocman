// @vitest-environment jsdom

import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MessageBookmarksPane } from './MessageBookmarksPane';
import { type MessageBookmark, type MessageBookmarkGroup } from '../lib/messageBookmarks';

function bookmark(overrides: Partial<MessageBookmark> = {}): MessageBookmark {
  return {
    id: 'msg_1',
    sessionId: 'sess_1',
    role: 'User',
    preview: 'Bookmarked text',
    timeCreated: 1,
    directory: '/tmp/proj',
    projectDirectory: '/tmp/proj',
    sessionTitle: 'Session one',
    ...overrides,
  };
}

function group(overrides: Partial<MessageBookmarkGroup> = {}): MessageBookmarkGroup {
  return {
    projectDirectory: '/tmp/proj',
    label: 'proj',
    current: true,
    bookmarks: [bookmark()],
    ...overrides,
  };
}

describe('MessageBookmarksPane', () => {

  it('toggles expansion via keyboard activation', () => {
    const onScrollToMessage = vi.fn();
    const target = bookmark({ id: 'msg_key', preview: 'keyboard target' });
    render(
      <MessageBookmarksPane
        groups={[group({ bookmarks: [target] })]}
        selectedKey={null}
        onRemove={vi.fn()}
        onScrollToMessage={onScrollToMessage}
      />,
    );

    const row = screen.getByRole('button', { name: /keyboard target/ });
    fireEvent.keyDown(row, { key: 'Enter' });
    expect(row).toHaveAttribute('aria-expanded', 'true');
    fireEvent.keyDown(row, { key: ' ' });
    expect(row).toHaveAttribute('aria-expanded', 'false');
    expect(onScrollToMessage).not.toHaveBeenCalled();
  });

  it('navigates to the bookmark via the inline "Go to" button without toggling the row', () => {
    const onScrollToMessage = vi.fn();
    const target = bookmark({ id: 'msg_goto', preview: 'jump here' });
    render(
      <MessageBookmarksPane
        groups={[group({ bookmarks: [target] })]}
        selectedKey={null}
        onRemove={vi.fn()}
        onScrollToMessage={onScrollToMessage}
      />,
    );

    const row = screen.getByRole('button', { name: /jump here/ });
    fireEvent.click(within(row).getByRole('button', { name: 'Go to bookmark' }));

    expect(onScrollToMessage).toHaveBeenCalledWith(target);
    expect(row).toHaveAttribute('aria-expanded', 'false');
  });

  it('removes a bookmark from the inline delete button without scrolling or toggling', () => {
    const onRemove = vi.fn();
    const onScrollToMessage = vi.fn();
    const target = bookmark({ id: 'msg_remove', preview: 'remove me' });
    render(
      <MessageBookmarksPane
        groups={[group({ bookmarks: [target] })]}
        selectedKey={null}
        onRemove={onRemove}
        onScrollToMessage={onScrollToMessage}
      />,
    );

    const row = screen.getByRole('button', { name: /remove me/ });
    fireEvent.click(within(row).getByRole('button', { name: 'Remove bookmark' }));

    expect(onRemove).toHaveBeenCalledWith(target);
    expect(onScrollToMessage).not.toHaveBeenCalled();
    expect(row).toHaveAttribute('aria-expanded', 'false');
  });
});
