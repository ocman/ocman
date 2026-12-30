import type { MouseEvent } from 'react';
import { Route, Routes, useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import {
  Button, ButtonGroup, CodeBlock, DataTable, InlineAlert, LoadingState, Page, PageState, Pill, PluginCallError, Properties, RouteButton,
  SearchField, Section, SeverityPill, SkeletonTable, useConfirm, usePluginAction, usePluginCall, usePluginContext, usePluginMutation,
  type PillTone, type Severity,
} from '@ocman/plugin-ui';
import './catalog.css';

type Item = { id: string; name: string; category: string; status: 'draft' | 'active' | 'retired'; priority: Severity; owner: string; notes: string };

const tones: Record<Item['status'], PillTone> = { draft: 'warning', active: 'success', retired: 'neutral' };

// The message carries the reference that finds the failure in ocman's log.
const unavailable = (error: Error | null) => `${error ? `${error.message}. ` : ''}Check that the plugin is enabled, then retry.`;

function StatusPill({ status }: { status: Item['status'] }) {
  return <Pill tone={tones[status]}>{status}</Pill>;
}

function ItemList() {
  // The filter lives in the URL, so reload, shared links and Back restore it.
  const [params, setParams] = useSearchParams();
  const { search } = useLocation();
  const navigate = useNavigate();
  const items = usePluginCall<{ items: Item[] }>('items.list', {}, { refetchInterval: 30_000 });
  const reset = usePluginAction('reset');
  const query = params.get('q') ?? '';
  // Replace the history entry while typing and keep unrelated parameters.
  const setQuery = (value: string) => setParams((previous) => {
    const next = new URLSearchParams(previous);
    if (value) next.set('q', value); else next.delete('q');
    return next;
  }, { replace: true });
  // Filter loaded rows here: params are part of a call's cache key, so sending
  // the query would replace the rows with skeletons on every keystroke.
  const needle = query.trim().toLowerCase();
  const rows = items.data?.items.filter((item) => `${item.name} ${item.category} ${item.owner}`.toLowerCase().includes(needle)) ?? [];
  const itemPath = (id: string) => `items/${encodeURIComponent(id)}${search}`;
  const openRow = (event: MouseEvent, id: string) => {
    if ((event.target as HTMLElement).closest('a, button') || window.getSelection()?.toString()) return;
    void navigate(itemPath(id));
  };
  return <Page title="Catalog" description="A synthetic inventory rendered by the plugin's own React UI."
    actions={<Button variant="accent" disabled={reset.pending} onClick={() => void reset.run()}>Restore sample catalog</Button>}>
    <Section title="Items" actions={<SearchField aria-label="Filter items" placeholder="Filter items…" value={query} onChange={(e) => setQuery(e.target.value)} />}>
      {items.isError && items.data && <InlineAlert onRetry={() => void items.refetch()} retrying={items.isFetching}>Could not refresh items. {items.error.message}</InlineAlert>}
      {items.isPending ? <SkeletonTable columns={['Name', 'Category', 'Owner', 'Priority', 'Status']} label="Loading items" />
        : !items.data ? <PageState error title="Items unavailable" description={unavailable(items.error)}>
          <Button disabled={items.isFetching} onClick={() => void items.refetch()}>Retry</Button></PageState>
          : items.data.items.length === 0 ? <PageState title="No items yet" description="Restore the sample catalog to add items." />
            : rows.length === 0 ? <PageState icon="search" title="No matching items" description="No item matches this filter."><Button onClick={() => setQuery('')}>Clear filter</Button></PageState>
              : <DataTable framed aria-label="Catalog items" className="catalog-table">
                <thead><tr><th scope="col">Name</th><th scope="col">Category</th><th scope="col">Owner</th><th scope="col">Priority</th><th scope="col">Status</th></tr></thead>
                <tbody>{rows.map((item) => <tr key={item.id} onClick={(event) => openRow(event, item.id)}>
                  <td><RouteButton variant="link" size="compact" to={itemPath(item.id)}>{item.name}</RouteButton></td>
                  <td data-label="Category">{item.category}</td><td data-label="Owner">{item.owner}</td>
                  <td data-label="Priority"><SeverityPill severity={item.priority} /></td><td data-label="Status"><StatusPill status={item.status} /></td>
                </tr>)}</tbody>
              </DataTable>}
    </Section>
  </Page>;
}

function ItemDetail() {
  const { id = '' } = useParams();
  const { search } = useLocation();
  const item = usePluginCall<Item>('items.get', { id });
  const setStatus = usePluginMutation<Item, { id: string; status: Item['status'] }>('items.setStatus');
  const confirm = useConfirm();
  const back = <RouteButton to={`..${search}`}>Back to items</RouteButton>;
  if (item.isPending) return <LoadingState>Loading item…</LoadingState>;
  if (!item.data) {
    // Only a not_found answer means the item is gone; anything else can be retried.
    const missing = item.error instanceof PluginCallError && item.error.category === 'not_found';
    return <Page title={missing ? 'Item not found' : 'Item unavailable'} actions={back}>
      {missing ? <PageState icon="search" title="Item not found" description="It may have been removed." />
        : <PageState error title="Item unavailable" description={unavailable(item.error)}>
          <Button disabled={item.isFetching} onClick={() => void item.refetch()}>Retry</Button></PageState>}
    </Page>;
  }
  const current = item.data;
  const saving = setStatus.isPending ? setStatus.variables.status : undefined;
  const changeStatus = async (status: Item['status']) => {
    if (status === 'retired' && !await confirm({ title: `Retire ${current.name}?`,
      description: 'Retired items stay listed but are no longer in use.', confirmLabel: 'Retire item', destructive: true })) return;
    setStatus.mutate({ id: current.id, status });
  };
  return <Page title={current.name} description={current.category} actions={back}>
    {item.isError && <InlineAlert onRetry={() => void item.refetch()} retrying={item.isFetching}>Could not refresh this item. {item.error.message}</InlineAlert>}
    <Section title="Details">
      <Properties items={[
        { label: 'Owner', value: current.owner },
        { label: 'Priority', value: <SeverityPill severity={current.priority} /> },
        { label: 'Status', value: <StatusPill status={current.status} /> },
        { label: 'Notes', value: current.notes },
      ]} />
    </Section>
    <Section title="Change status" description="Calls a plugin-defined method; the list refreshes afterwards.">
      <ButtonGroup label="Item status">
        {(['draft', 'active', 'retired'] as const).map((status) => <Button key={status} disabled={setStatus.isPending || current.status === status}
          aria-busy={saving === status} onClick={() => void changeStatus(status)}>{saving === status ? 'Saving…' : `Mark ${status}`}</Button>)}
      </ButtonGroup>
      {setStatus.isError && <InlineAlert onRetry={() => setStatus.mutate(setStatus.variables)}>Could not change the status. {setStatus.error.message}</InlineAlert>}
    </Section>
    <Section title="Raw record"><CodeBlock language="json">{JSON.stringify(current, null, 2)}</CodeBlock></Section>
  </Page>;
}

function UnknownPage() {
  // Relative links here would resolve from the full URL, so link from the plugin root.
  const { basePath } = usePluginContext();
  const { search } = useLocation();
  return <Page title="Page not found">
    <PageState icon="signpost" title="Page not found" description="This catalog page does not exist."><RouteButton to={`${basePath}${search}`}>Back to items</RouteButton></PageState>
  </Page>;
}

export default function Index() {
  return <Routes>
    <Route index element={<ItemList />} />
    <Route path="items/:id" element={<ItemDetail />} />
    <Route path="*" element={<UnknownPage />} />
  </Routes>;
}
