import { startTransition, useDeferredValue, useEffect, useMemo, useOptimistic, useRef, useState } from 'react';
import { Link, useLocation, useNavigate, useSearchParams, type NavigateOptions } from 'react-router-dom';
import { Button, RouteButton, SearchField } from '../components/Control';
import { PermissionPrompt } from '../components/session/PermissionPrompt';
import { MarkdownContent } from '../components/assistant/MarkdownText';
import { RelativeTime } from '../components/RelativeTime';
import { SegmentedControl } from '../components/SegmentedControl';
import { EmptyState } from '../components/EmptyState';
import { InlineAlert } from '../components/InlineAlert';
import { LoadingState } from '../components/LoadingState';
import { ArchiveButton } from '../components/ArchiveButton';
import { IconButton } from '../components/IconButton';
import { useQueryClient } from '@tanstack/react-query';
import { useArchivedInbox, useArchivedInboxRefresh, useInboxItem } from '../lib/inboxQueries';
import { inboxEventRefresh, useArchiveInboxItems, useInbox, useMarkInboxItemRead, useMarkInboxItemUnread, usePinInboxItem, useRespondInboxPermission } from '../lib/queries';
import { useInboxPermissionState } from '../lib/inboxOptimistic';
import { APIError, type InboxItem } from '../lib/api';
import { fuzzyMatch } from '../lib/format';
import { useClickOutside } from '../lib/useClickOutside';
import { useShortcut } from '../lib/shortcutRegistry';
import { useBetaFeatures } from '../lib/betaFeatures';
import './Inbox.css';

function sourceLabel(remoteId: string) {
  return remoteId === 'local' ? 'This machine' : remoteId;
}

const filters = [
  { id: 'all', label: 'All', icon: 'inbox' },
  { id: 'unread', label: 'Unread', icon: 'envelope' },
  { id: 'archived', label: 'Archived', icon: 'archive' },
] as const;

function itemKey(item: InboxItem) {
  return `${item.remoteId}:${item.id}`;
}

function itemCategory(item: InboxItem) {
  return item.category ?? 'general';
}

const categories = [
  { id: 'all', label: 'All', icon: 'inbox' },
  { id: 'general', label: 'Primary', icon: 'chat-left-text' },
  { id: 'factory', label: 'Factory', icon: 'buildings' },
  { id: 'routine', label: 'Routines', icon: 'clock-history' },
  { id: 'permission', label: 'Permissions', icon: 'shield-lock' },
] as const;

function InboxPermissionActions({ permission }: { permission: NonNullable<InboxItem['permission']> }) {
  const respond = useRespondInboxPermission();
  const { acknowledged, error: persistedError } = useInboxPermissionState(permission);
  const resolved = respond.isSuccess || acknowledged;
  return <section className="inbox-permission-actions" aria-label="Permission actions">
    <PermissionPrompt permission={permission} disabled={respond.isPending || resolved}
      error={respond.isError ? 'Could not send your response. Please try again.' : persistedError}
      onReply={(reply) => respond.mutate({ permission, reply })} />
    {resolved && <p role="status">Response sent. Waiting for the request to close.</p>}
  </section>;
}

/** List message when nothing is visible. A first-use inbox explains what arrives there; phones show only this pane. */
function InboxEmpty({ filtered, archived, onClearFilters }: { filtered: boolean; archived: boolean; onClearFilters: () => void }) {
  if (filtered) return <EmptyState>
    <p>No messages match these filters.</p>
    <Button type="button" size="small" onClick={onClearFilters}>Clear filters</Button>
  </EmptyState>;
  if (archived) return <EmptyState>No archived messages.</EmptyState>;
  return <div className="inbox-first-use">
    <EmptyState>Your inbox is empty.</EmptyState>
    <strong>Nothing needs you right now</strong>
    <p>Permission requests, routine results and notes your sessions send to you will appear here.</p>
    <RouteButton to="/routines" size="small">Set up a routine</RouteButton>
  </div>;
}

/**
 * Reads the next archive page. Scrolling near the end loads it on its own;
 * a filtered list, or one whose last batch showed nothing, waits for a click,
 * so hidden rows cannot pull the whole archive.
 */
function InboxLoadMore({ auto, loading, failed, onLoad }: { auto: boolean; loading: boolean; failed: boolean; onLoad: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const load = useRef(onLoad);
  useEffect(() => { load.current = onLoad; });
  useEffect(() => {
    const el = ref.current;
    if (!auto || loading || failed || !el || typeof IntersectionObserver === 'undefined') return;
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) load.current();
    }, { root: el.closest('.inbox-list'), rootMargin: '400px 0px' });
    observer.observe(el);
    return () => observer.disconnect();
  }, [auto, loading, failed]);
  return <div ref={ref} className="inbox-load-more">
    {failed && <InlineAlert onRetry={onLoad} retrying={loading}>Could not load older messages.</InlineAlert>}
    {!failed && <Button type="button" size="small" disabled={loading} onClick={onLoad}>{loading ? 'Loading older messages…' : 'Load older messages'}</Button>}
  </div>;
}

/** Reader pane without an open message. An empty inbox has nothing to select, so it stays quiet. */
function ReaderPlaceholder({ empty }: { empty: boolean }) {
  if (empty) return <div className="inbox-reader-empty"><i className="bi bi-inbox" aria-hidden="true" /></div>;
  return <div className="inbox-reader-empty"><i className="bi bi-envelope-open" aria-hidden="true" /><h3>Select a message</h3><p>Choose a message from your inbox to read it here.</p></div>;
}

export function Inbox() {
  const factory = useBetaFeatures((s) => s.factory);
  const navigate = useNavigate();
  const fromInboxList = useLocation().state?.fromInboxList === true;
  const [searchParams, setSearchParams] = useSearchParams();
  const filter = filters.find(({ id }) => id === searchParams.get('status'))?.id ?? 'all';
  const archived = filter === 'archived';
  const active = useInbox();
  const archivedInbox = useArchivedInbox(archived);
  const inbox = archived ? archivedInbox : active;
  const requestedItem = searchParams.get('item');
  const localInstance = (archived ? archivedInbox.data?.pages[0] : active.data)?.localInstanceId;
  const activeKey = localInstance && requestedItem?.startsWith(`${localInstance}:`)
    ? `local:${requestedItem.slice(localInstance.length + 1)}` : requestedItem;
  const setActiveKey = (key: string | null, options?: NavigateOptions) => {
    setSearchParams((params) => {
      if (key) params.set('item', key); else params.delete('item');
      return params;
    }, options);
  };
  const backToMessages = () => {
    // Only go back when the reader was pushed on top of the Inbox list.
    if (fromInboxList) navigate(-1);
    else setActiveKey(null, { replace: true });
  };
  const archiveItems = useArchiveInboxItems();
  const markRead = useMarkInboxItemRead();
  const markUnread = useMarkInboxItemUnread();
  const pin = usePinInboxItem();
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const activeKeyRef = useRef(activeKey);
  useEffect(() => { activeKeyRef.current = activeKey; }, [activeKey]);
  // Keep keystrokes synchronous while the router commits the new URL.
  const [search, updateSearch] = useOptimistic(searchParams.get('q') ?? '');
  const query = useDeferredValue(search.trim());
  const actions = useRef<HTMLDetailsElement>(null);
  // Safari doesn't focus a clicked button, so blur carries no relatedTarget;
  // outside clicks are detected here instead of in onBlur.
  useClickOutside(actions, true, () => actions.current?.removeAttribute('open'));
  const requestedCategory = searchParams.get('category') ?? 'all';
  const activeCategory = !factory && requestedCategory === 'factory' ? 'all' : requestedCategory;
  const filtered = filter === 'unread' || activeCategory !== 'all' || !!query;
  const items = useMemo(() => (archived ? archivedInbox.data?.pages.flatMap((page) => page.items) : active.data?.items) ?? [],
    [archived, archivedInbox.data, active.data]);
  const listedItem = items.find((item) => itemKey(item) === activeKey);
  // A link to an archived message beyond the loaded pages reads just that message.
  const linked = useInboxItem(archived && !archivedInbox.isPending && !listedItem ? activeKey : null);
  // Only an archived message may open here: the reader would mark a live one read.
  const activeItem = listedItem ?? (linked.data?.archivedAt && itemKey(linked.data) === activeKey ? linked.data : undefined);
  const linkOutdated = !activeItem && linked.error instanceof APIError && linked.error.status === 501;
  const client = useQueryClient();
  const archiveRefreshFailed = useArchivedInboxRefresh((state) => state.failed === client);
  const unavailable = [...new Set(archivedInbox.data?.pages.flatMap((page) => page.unavailableRemotes ?? []))];
  const activeSession = activeItem?.session ?? (activeItem?.permission ? { ...activeItem.permission, title: '' } : undefined);
  const categoryItems = items.filter((item) => activeCategory === 'all' || itemCategory(item) === activeCategory);
  const visibleItems = categoryItems.filter((item) => (filter !== 'unread' || !item.readAt)
    && (!query || fuzzyMatch(query, `${item.title} ${item.body} ${sourceLabel(item.remoteId)} ${JSON.stringify(item.session ?? {})} ${JSON.stringify(item.permission ?? {})}`)));
  // Bulk actions only touch what the filters show; hidden selections stay put.
  const selectedItems = visibleItems.filter((item) => !item.archivedAt && selected.has(itemKey(item)));
  const readItems = archived ? [] : visibleItems.filter((item) => item.readAt);
  const open = (item: InboxItem) => {
    // Clicking the open row again retries a failed read mutation.
    if (activeKey === itemKey(item)) {
      if (!item.readAt && !item.archivedAt) markRead.mutate({ id: item.id, remoteId: item.remoteId });
      return;
    }
    setActiveKey(itemKey(item), !activeKey ? { state: { fromInboxList: true } } : undefined);
  };
  const archiveItem = (item: InboxItem) => {
    const key = itemKey(item);
    const index = items.findIndex((candidate) => itemKey(candidate) === key);
    const visibleKeys = new Set(visibleItems.map(itemKey));
    const next = items.slice(index + 1).find((candidate) => visibleKeys.has(itemKey(candidate)))
      ?? items.slice(0, index).reverse().find((candidate) => visibleKeys.has(itemKey(candidate)));
    archiveItems.mutate([{ id: item.id, remoteId: item.remoteId }], { onSuccess: () => {
      if (activeKeyRef.current !== key) return;
      // Advancing the reader must not insert another entry between it and the list.
      if (next) setActiveKey(itemKey(next), fromInboxList ? { replace: true, state: { fromInboxList } } : undefined);
      else setActiveKey(null);
    } });
  };
  const toggle = (item: InboxItem) => setSelected((current) => {
    const next = new Set(current);
    const key = itemKey(item);
    if (next.has(key)) next.delete(key); else next.add(key);
    return next;
  });
  const archiveSelected = () => {
    actions.current?.removeAttribute('open');
    archiveItems.mutate(selectedItems.map(({ id, remoteId }) => ({ id, remoteId })), { onSuccess: () => setSelected(new Set()) });
  };
  const archiveAllRead = () => {
    actions.current?.removeAttribute('open');
    archiveItems.mutate(readItems.map(({ id, remoteId }) => ({ id, remoteId })));
  };
  const selectCategory = (id: string) => {
    setSearchParams((params) => { params.set('category', id); params.delete('item'); return params; }, { replace: true });
  };
  const setFilter = (id: typeof filters[number]['id']) => {
    setSearchParams((params) => { params.set('status', id); params.delete('item'); return params; }, { replace: true });
  };
  const setSearch = (value: string) => {
    startTransition(() => {
      updateSearch(value);
      setSearchParams((params) => {
        if (value) params.set('q', value); else params.delete('q');
        params.delete('item');
        return params;
      }, { replace: true });
    });
  };
  const clearFilters = () => {
    setSearchParams((params) => {
      for (const key of ['q', 'status', 'category', 'item']) params.delete(key);
      return params;
    }, { replace: true });
    setSelected(new Set());
  };

  // Open the first message once, when the inbox first loads, so the reader
  // isn't empty on arrival. Only then: closing or filtering a message is a
  // deliberate act and must not be undone. Skipped on narrow screens, where
  // the reader replaces the list and would hide the inbox.
  const autoSelected = useRef(false);
  const firstItem = visibleItems[0];
  useEffect(() => {
    if (activeItem && !activeItem.readAt && !activeItem.archivedAt) markRead.mutate({ id: activeItem.id, remoteId: activeItem.remoteId });
    // Read once per resolved selection, including history, not on refetches.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeKey, activeItem && itemKey(activeItem)]);
  useEffect(() => {
    if (activeKey) {
      autoSelected.current = true;
      return;
    }
    if (autoSelected.current || !firstItem || window.innerWidth <= 700) return;
    autoSelected.current = true;
    setActiveKey(itemKey(firstItem), { replace: true });
    // Default selection happens only once; URL changes handle later navigation.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [firstItem && itemKey(firstItem), activeKey, activeItem && itemKey(activeItem)]);

  useShortcut({
    id: 'inbox.archive',
    scope: 'site',
    description: 'Archive the open message',
    enabled: () => !!activeItem && !archived && !archiveItems.isPending,
    handler: () => {
      if (activeItem && !archived) archiveItem(activeItem);
    },
  });

  return <main className="inbox-page">
    {archiveItems.isError && <InlineAlert>Could not archive messages. Please try again.</InlineAlert>}
    {markRead.isError && <InlineAlert>Could not mark the message as read. Open it again to retry.</InlineAlert>}
    {markUnread.isError && <InlineAlert>Could not mark the message as unread. Please try again.</InlineAlert>}
    {pin.isError && <InlineAlert>Could not update the pinned message. Please try again.</InlineAlert>}
    <div className={`inbox-workspace${activeItem ? ' has-active-message' : ''}`}>
      <section className="inbox-mailbox" aria-label="Inbox messages">
        <div className="inbox-filters">
          <div className="inbox-filter-row">
            <SearchField aria-label="Search inbox" placeholder="Search inbox…" value={search} onChange={(event) => setSearch(event.target.value)} />
            <SegmentedControl label="Message status" compact options={filters.map(({ id, label, icon }) => ({ value: id, label, icon: `bi-${icon}` }))} value={filter} onChange={(id) => { setFilter(id); setSelected(new Set()); }} />
          </div>
          <div className="inbox-filter-row">
            <SegmentedControl label="Message type" compact options={categories.filter(({ id }) => factory || id !== 'factory').map(({ id, label, icon }) => ({ value: id, label, icon: `bi-${icon}` }))} value={activeCategory} onChange={selectCategory} />
            <details className="inbox-action-menu" ref={actions} onKeyDown={(event) => {
              const menu = event.currentTarget;
              if (event.key !== 'Escape' || !menu.open) return;
              event.preventDefault();
              menu.open = false;
              menu.querySelector('summary')?.focus();
            }} onBlur={(event) => { if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) event.currentTarget.open = false; }}>
              <summary className="oc-button oc-button--default oc-button--small" aria-label="Inbox actions" title="Inbox actions"><i className="bi bi-three-dots" aria-hidden="true" /></summary>
              <div className="inbox-action-menu-items">
                <Button type="button" size="small" disabled={!selectedItems.length || archiveItems.isPending} onClick={archiveSelected}><i className="bi bi-archive" aria-hidden="true" />Archive selected{selectedItems.length > 0 && ` (${selectedItems.length})`}</Button>
                <Button type="button" size="small" disabled={!readItems.length || archiveItems.isPending} onClick={archiveAllRead}><i className="bi bi-check2-all" aria-hidden="true" />Archive all read</Button>
              </div>
            </details>
          </div>
        </div>
        <div className="inbox-list">
          {inbox.isLoading && <LoadingState>Loading inbox…</LoadingState>}
          {inbox.isError && !(archived && archivedInbox.isFetchNextPageError) && <InlineAlert onRetry={() => { void inbox.refetch(); }} retrying={inbox.isFetching}>Could not load inbox.</InlineAlert>}
          {archived && archiveRefreshFailed && <InlineAlert onRetry={inboxEventRefresh(client)}>Could not refresh archived messages. Showing the last loaded list.</InlineAlert>}
          {archived && unavailable.length > 0 && <InlineAlert tone="warning">Archived messages from {unavailable.map(sourceLabel).join(', ')} can't be listed until {unavailable.length > 1 ? 'they are' : 'it is'} updated.</InlineAlert>}
          {inbox.isSuccess && !visibleItems.length && !archivedInbox.isFetchingNextPage && <InboxEmpty filtered={filtered} archived={archived} onClearFilters={clearFilters} />}
          {visibleItems.map((item) => <article key={itemKey(item)} className={`inbox-message${item.readAt ? '' : ' unread'}${activeKey === itemKey(item) ? ' active' : ''}`}>
            {/* The category icon doubles as the selection checkbox: clicking it
                swaps in a check mark, so no separate checkbox column is needed. */}
            <button type="button" role="checkbox" className="inbox-select" disabled={archived} aria-checked={selected.has(itemKey(item))} onClick={() => toggle(item)} aria-label={`Select ${item.title}`}>
              <i className={`bi bi-${selected.has(itemKey(item)) ? 'check-square-fill' : categories.find(({ id }) => id === itemCategory(item))?.icon ?? 'chat-left-text'}`} aria-hidden="true" />
            </button>
            <button type="button" className="inbox-message-open" onClick={() => open(item)} aria-current={activeKey === itemKey(item) ? 'true' : undefined}
              onMouseDown={(event) => { if (event.button === 1) event.preventDefault(); }}
              onAuxClick={(event) => {
                if (event.button !== 1) return;
                event.preventDefault();
                if (!archived && !archiveItems.isPending) archiveItem(item);
              }}>
              <span className="inbox-headline">
                <span className="inbox-subject">{!item.readAt && <span className="inbox-unread-dot" aria-label="Unread" />}{item.title}</span>
                <span className="inbox-meta"><RelativeTime iso={new Date(item.createdAt).toISOString()} /></span>
              </span>
              <span className="inbox-preview">{item.body}</span>
            </button>
            <span className={`inbox-message-actions${item.pinned ? ' pinned' : ''}`}>
              <IconButton className="inbox-message-pin" label={item.pinned ? 'Unpin message' : 'Pin message'} icon={item.pinned ? 'bi-pin-fill' : 'bi-pin'} disabled={pin.isPending}
                onClick={() => pin.mutate({ id: item.id, remoteId: item.remoteId, pinned: !item.pinned })} />
              {!archived && <ArchiveButton className="inbox-message-archive" label="Archive" disabled={archiveItems.isPending}
                onClick={() => archiveItem(item)} />}
            </span>
          </article>)}
          {archived && archivedInbox.hasNextPage && <InboxLoadMore auto={!filtered && !!archivedInbox.data?.pages.at(-1)?.items.length} loading={archivedInbox.isFetching} failed={archivedInbox.isFetchNextPageError}
            onLoad={() => {
              if (archivedInbox.isFetching) return;
              // A cursor from before a hub upgrade is rejected; start over from the newest batch.
              if (archivedInbox.error instanceof APIError && archivedInbox.error.status === 400) void client.resetQueries({ queryKey: ['inbox', 'archived'], exact: true });
              else void archivedInbox.fetchNextPage();
            }} />}
        </div>
      </section>
      <section className="inbox-reader" aria-label="Message body">
        {activeItem ? <>
          <div className="inbox-reader-toolbar">
            <Button type="button" size="small" className="inbox-back" onClick={backToMessages}><i className="bi bi-arrow-left" aria-hidden="true" />Back to messages</Button>
            <span className="inbox-meta">From {sourceLabel(activeItem.remoteId)}</span>
            <div className="inbox-actions">
             <Button type="button" size="small" disabled={archived || !activeItem.readAt || markRead.isPending || markUnread.isPending} onClick={() => markUnread.mutate({ id: activeItem.id, remoteId: activeItem.remoteId }, { onSuccess: () => setActiveKey(null) })}><i className="bi bi-envelope" aria-hidden="true" />Mark unread</Button>
             <Button type="button" size="small" disabled={archived || archiveItems.isPending} onClick={() => archiveItem(activeItem)}><i className="bi bi-archive" aria-hidden="true" />Archive message</Button>
            </div>
          </div>
          <article className="inbox-letter" key={itemKey(activeItem)}>
            <div className="inbox-letter-header" data-testid="inbox-message-header">
              <div className="inbox-letter-subject" role="heading" aria-level={3}><MarkdownContent text={activeItem.title} /></div>
              <div className="inbox-meta">{activeSession
                ? <span>Originating session: <Link to={`/session/${encodeURIComponent(activeSession.sessionId)}?platform=${encodeURIComponent(activeSession.platform)}`}>{activeSession.title || activeSession.sessionId}</Link></span>
                : <span>Originating session unavailable</span>}</div>
              <div className="inbox-meta"><span>{sourceLabel(activeItem.remoteId)}</span><time dateTime={new Date(activeItem.createdAt).toISOString()}>{new Date(activeItem.createdAt).toLocaleString()}</time></div>
            </div>
            <div className="inbox-body"><MarkdownContent text={activeItem.body} preserveLineBreaks /></div>
            {activeItem.permission && !activeItem.archivedAt && <InboxPermissionActions permission={activeItem.permission} />}
          </article>
        </> : linkOutdated
          ? <InlineAlert tone="warning">The machine that owns this message must be updated before it can be opened from a link.</InlineAlert>
          : <ReaderPlaceholder empty={inbox.isSuccess && !items.length && !archived} />}
      </section>
    </div>
  </main>;
}
