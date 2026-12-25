import { useCallback, useId, useLayoutEffect, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Button, ButtonGroup } from '../components/Control';
import { PageState } from '../components/PageState';
import { InlineAlert } from '../components/InlineAlert';
import { SkeletonTable } from '../components/Skeleton';
import { ProjectLabel } from '../components/ProjectLabel';
import { DataTable } from '../components/DataTable';
import { RoutineStateBadge } from '../components/RoutineStateBadge';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '../components/Tabs';
import { api, type Project, type ProjectIdentity, type Routine } from '../lib/api';
import { APIError } from '../lib/api.requests';
import { useRoutineByID, useRoutineLists } from '../lib/routineQueries';
import { RoutineHistoryDrawer } from './RoutineHistoryDrawer';
import { RoutineEditorDrawer } from './RoutineEditorDrawer';
import { RoutineRunDialog } from './RoutineRunDialog';
import { WebhookInboxDrawer } from './WebhookInboxDrawer';
import { triggerLabel } from '../lib/webhookFilters';
import { useProjects } from '../lib/queries';
import { useProjectIdentityLookup } from '../lib/useProjectIdentityIndex';
import { formatDateTimeShort, shortPath } from '../lib/format';
import { usePageTitle } from '../lib/headerContext';
import { useConfirm } from '../lib/useConfirm';
import styles from './Routines.module.css';

const EMPTY_PROJECTS: Project[] = [];

export function Routines() {
  usePageTitle('Routines');
  const confirm = useConfirm();
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = searchParams.get('tab') === 'inboxes' ? 'inboxes' : 'routines';
  // Both lists poll while the page is visible (react-query pauses hidden tabs).
  const { routines, inboxes, routineList, inboxList, ready, loadError, refreshKey, reload: load } = useRoutineLists();
  const showProjects = tab === 'routines' && routines.some((routine) => routine.directory);
  const projects = useProjects({ enabled: showProjects });
  const projectCatalog = projects.data ?? EMPTY_PROJECTS;
  const projectLookup = useProjectIdentityLookup(projectCatalog, routines, showProjects && projects.data !== undefined);
  const groupingIncomplete = showProjects && (projects.isError || projectLookup.isError);
  const retryGrouping = () => {
    if (projects.isError) void projects.refetch();
    if (projectLookup.isError) void projectLookup.refetch();
  };
  const machineNames = new Map(projectCatalog.filter((project) => project.remoteName).map((project) => [project.remoteId, project.remoteName]));
  const groups = new Map<string | null, { project?: ProjectIdentity; routines: Routine[] }>();
  for (const routine of routines) {
    const project = routine.directory ? projectLookup.identity(routine.directory, routine.remoteId) : undefined;
    const key = project?.key ?? null;
    const group = groups.get(key);
    if (group) group.routines.push(routine);
    else groups.set(key, { project, routines: [routine] });
  }
  const projectGroups = [...groups.values()].sort((a, b) =>
    (a.project ? 0 : 1) - (b.project ? 0 : 1)
    || shortPath(a.project?.directory ?? '').localeCompare(shortPath(b.project?.directory ?? '')),
  );
  const routineTableId = useId();
  const focusToRestore = useRef('');
  // A routine can be remounted under another table body after project resolution.
  const rememberRoutineFocus = useCallback((row: HTMLTableRowElement | null) => {
    if (!row) return;
    return () => {
      const focused = row.ownerDocument.activeElement;
      if (focused && row.contains(focused)) focusToRestore.current = focused.id;
    };
  }, []);
  useLayoutEffect(() => {
    const controlId = focusToRestore.current;
    focusToRestore.current = '';
    if (controlId && document.activeElement === document.body) {
      document.getElementById(controlId)?.focus();
    }
  });
  const historyId = tab === 'routines' ? searchParams.get('routine') ?? undefined : undefined;
  const inboxId = tab === 'inboxes' ? searchParams.get('inbox') : null;
  const deliveryId = inboxId ? searchParams.get('delivery') ?? undefined : undefined;
  const view = searchParams.get('view');
  const detailTab = view === 'settings' || view === 'stats' ? view : 'history';
  const selectRoutine = (id?: string, view = 'history') => setSearchParams((previous) => {
    const next = new URLSearchParams(previous);
    next.delete('routine'); next.delete('view');
    if (id) {
      next.delete('tab'); next.delete('inbox'); next.delete('delivery');
      next.set('routine', id); if (view !== 'history') next.set('view', view);
    }
    return next;
  });
  const selectTab = (value: string) => setSearchParams((previous) => {
    const next = new URLSearchParams(previous);
    next.delete('routine');
    next.delete('view');
    next.delete('inbox');
    next.delete('delivery');
    if (value === 'inboxes') next.set('tab', value);
    else next.delete('tab');
    return next;
  }, { replace: true });
  const [showForm, setShowForm] = useState(false);
  const [runRoutine, setRunRoutine] = useState<Routine>();
  const [busy, setBusy] = useState(false);
  const [actionError, setError] = useState('');
  const error = actionError || loadError;
  const activeList = tab === 'inboxes' ? inboxList : routineList;
  const unavailable = activeList.isError && activeList.data === undefined;
  const retry = () => {
    setError('');
    void load().catch(() => { /* Query state exposes refresh failures and polling recovery. */ });
  };
  const [creatingInbox, setCreatingInbox] = useState(false);
  const selectedInbox = inboxes.find((inbox) => inbox.id === inboxId);
  const selectInbox = (id?: string) => setSearchParams((previous) => {
    const next = new URLSearchParams(previous);
    next.delete('delivery');
    if (id) next.set('inbox', id); else next.delete('inbox');
    return next;
  });

  const openCreate = () => {
    selectRoutine(); setShowForm(true); setError('');
  };
  const openSettings = (routine: Routine) => {
    selectRoutine(routine.id, 'settings'); setShowForm(false); setError('');
  };
  const refreshAfterSave = () => load().catch((err: Error) => setError(err.message));
  const saved = () => {
    // Close before refreshing: a failed refresh must not invite a duplicate Create.
    setShowForm(false);
    selectRoutine();
    void refreshAfterSave();
  };
  const act = async (action: () => Promise<unknown>) => {
    setBusy(true); setError('');
    try { await action(); await load(); }
    catch (err) { setError(err instanceof Error ? err.message : 'Routine action failed.'); }
    finally { setBusy(false); }
  };
  const deleteRoutine = async (routine: Routine) => {
    if (await confirm({
      title: `Delete "${routine.name}"?`,
      description: 'Future runs will stop. Run history is retained.',
      confirmLabel: 'Delete routine',
      destructive: true,
    })) await act(() => api.routines.remove(routine.id));
  };
  const listedRoutine = routines.find((routine) => routine.id === historyId);
  const retainedRoutine = useRoutineByID(!listedRoutine && routineList.data !== undefined ? historyId : undefined);
  const historyRoutine = listedRoutine ?? retainedRoutine.data;

  return <main className={styles.page}>
    <Tabs value={tab} onValueChange={selectTab} className={styles.tabs}>
      <TabsList aria-label="Routine views"><TabsTrigger value="routines">Routines</TabsTrigger><TabsTrigger value="inboxes">Webhook inboxes</TabsTrigger></TabsList>
      {error && !showForm && !unavailable && <InlineAlert onRetry={retry} retrying={routineList.isFetching || inboxList.isFetching}>{error}</InlineAlert>}
      {showForm && <RoutineEditorDrawer inboxes={inboxes} onClose={() => setShowForm(false)} onSaved={saved} onRefresh={refreshAfterSave} />}
      {runRoutine && <RoutineRunDialog routine={runRoutine} onClose={() => setRunRoutine(undefined)} onStarted={() => { setRunRoutine(undefined); void refreshAfterSave(); }} />}
      {!creatingInbox && historyRoutine && (ready || historyRoutine.deleted) && <RoutineHistoryDrawer key={historyRoutine.id} routine={historyRoutine} inboxes={inboxes} activeTab={detailTab} onTabChange={(view) => selectRoutine(historyRoutine.id, view)} refreshKey={refreshKey} onRefresh={refreshAfterSave} onSaved={saved} onClose={() => selectRoutine()} />}
      {historyId && !historyRoutine && retainedRoutine.isError && (retainedRoutine.error instanceof APIError && retainedRoutine.error.status === 404
        ? <p role="alert">This routine is unavailable.</p>
        : <InlineAlert onRetry={() => void retainedRoutine.refetch()} retrying={retainedRoutine.isFetching}>{retainedRoutine.error.message}</InlineAlert>)}
      {(creatingInbox || selectedInbox) && <WebhookInboxDrawer key={creatingInbox ? 'new' : selectedInbox?.id} inbox={creatingInbox ? null : selectedInbox ?? null} deliveryId={deliveryId} routines={routines} onClose={() => creatingInbox ? setCreatingInbox(false) : selectInbox()} onChange={() => void load().catch((err: Error) => setError(err.message))} onEditRoutine={openSettings} />}
      {inboxId && !selectedInbox && inboxList.isSuccess && <p role="alert">This webhook inbox is unavailable.</p>}

      <TabsContent value="routines" className={styles.panel}>
        <header className={styles.header}><p>Save a prompt, run it now, or schedule it for later.</p><Button type="button" variant="accent" onClick={openCreate}><i className="bi bi-plus-lg" aria-hidden="true" />New routine</Button></header>
        {groupingIncomplete && <InlineAlert tone="warning" onRetry={retryGrouping} retryLabel="Retry project grouping" retrying={projects.isFetching || projectLookup.isFetching}>Project grouping is incomplete.</InlineAlert>}
        {routineList.isError && routineList.data === undefined ? <PageState error title="Routines are unavailable" description={routineList.error.message} onRetry={retry} retrying={routineList.isFetching} />
          : routineList.isPending ? <SkeletonTable columns={['Name', 'Checkout', 'Session', 'Trigger', 'Last run', 'Status', 'Actions']} rows={3} label="Loading routines" />
          : routines.length === 0 ? <PageState icon="bi-clock-history" title="No routines yet" description="Save a prompt to run manually, on a schedule, or when a webhook arrives."><Button type="button" variant="accent" onClick={openCreate}>Create a routine</Button></PageState> : (
          <section className={styles.list} aria-label="Saved routines"><DataTable framed className={styles.routineTable} role="table"><thead><tr><th>Name</th><th>Checkout</th><th>Session</th><th>Trigger</th><th>Last run</th><th>Status</th><th>Actions</th></tr></thead>{projectGroups.map(({ project, routines: groupRoutines }) => {
            const owner = project?.remoteName || project?.remoteId;
            const label = project
              ? [shortPath(project.directory), owner === 'local' ? undefined : owner].filter(Boolean).join(' · ')
              : 'No project';
            return <tbody key={project?.key ?? ''} role="rowgroup" aria-label={label}>
              <tr className={styles.projectHeader}><th scope="rowgroup" colSpan={7} title={project?.directory}>{label}</th></tr>
              {groupRoutines.map((routine) => {
                const latest = routine.latestRun;
                const status = routine.expiredAt && routine.expiredAt > (latest?.createdAt ?? 0) ? 'expired' : latest?.state ?? (routine.enabled ? 'ready' : 'disabled');
                const rowId = `${routineTableId}-${routine.id}`;
                const openHistory = () => selectRoutine(routine.id);
                return <tr ref={rememberRoutineFocus} id={rowId} role="row" key={routine.id} tabIndex={0} aria-label={`View ${routine.name} history`} onClick={openHistory} onKeyDown={(event) => { if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); openHistory(); } }}>
                  <td role="cell" className={styles.name}><strong>{routine.name}</strong><small>{routine.prompt}</small></td>
                  <td role="cell" className={styles.project}>{routine.directory ? <>
                    <ProjectLabel path={routine.directory} />
                    <small>{!routine.remoteId || routine.remoteId === 'local' ? 'Local' : machineNames.get(routine.remoteId) ?? routine.remoteId}</small>
                  </> : 'Choose when running'}</td>
                  <td role="cell" className={styles.desktopDetail}>{routine.sessionMode === 'new' ? 'New each run' : routine.sessionMode === 'reuse' ? 'Reuse' : 'Existing'}</td>
                  <td role="cell" className={styles.desktopDetail}>{triggerLabel(routine, inboxes)}</td>
                  <td role="cell" className={styles.desktopDetail}>{latest ? formatDateTimeShort(latest.startedAt || latest.createdAt) : '-'}</td>
                  <td role="cell" className={styles.status}><RoutineStateBadge state={status} /></td>
                  <td role="cell" className={styles.actions}><ButtonGroup label={`Actions for ${routine.name}`} joined>
                    <Button id={`${rowId}-run`} aria-label="Run" title="Run" size="small" disabled={busy} type="button" variant="accent" onClick={(event) => { event.stopPropagation(); if (!routine.directory) setRunRoutine(routine); else void act(() => api.routines.run(routine.id)); }}><i className="bi bi-play-fill" aria-hidden="true" /><span className={styles.phoneRunLabel}>Run</span></Button>
                    <Button id={`${rowId}-settings`} aria-label="Settings" title="Settings" size="small" disabled={busy} type="button" onClick={(event) => { event.stopPropagation(); openSettings(routine); }}><i className="bi bi-gear" aria-hidden="true" /></Button>
                    <Button id={`${rowId}-delete`} aria-label="Delete" title="Delete" size="small" disabled={busy} type="button" variant="danger" onClick={(event) => { event.stopPropagation(); void deleteRoutine(routine); }}><i className="bi bi-trash" aria-hidden="true" /></Button>
                  </ButtonGroup></td>
                </tr>;
              })}
            </tbody>;
          })}</DataTable></section>
        )}
      </TabsContent>
      <TabsContent value="inboxes" className={styles.panel}>
        <section aria-label="Webhook inboxes" className={styles.panel}>
          <header className={styles.header}><p>Inboxes capture encrypted webhook deliveries. Routines subscribe to an inbox and filter which deliveries run them.</p><Button type="button" variant="accent" onClick={() => setCreatingInbox(true)}><i className="bi bi-plus-lg" aria-hidden="true" />New inbox</Button></header>
          {inboxList.isError && inboxList.data === undefined ? <PageState error title="Webhook inboxes are unavailable" description={inboxList.error.message} onRetry={retry} retrying={inboxList.isFetching} />
            : inboxList.isPending ? <SkeletonTable columns={['Name', 'Linked routines', 'Deliveries']} rows={3} label="Loading webhook inboxes" />
            : inboxes.length === 0 ? <PageState icon="bi-inbox" title="No webhook inboxes yet" description="Create an inbox to capture webhook deliveries and trigger routines."><Button type="button" variant="accent" onClick={() => setCreatingInbox(true)}>Create an inbox</Button></PageState> : (
            <section className={styles.list} aria-label="Saved inboxes"><DataTable framed><thead><tr><th>Name</th><th>Linked routines</th><th>Deliveries</th></tr></thead><tbody>{inboxes.map((inbox) => (
              <tr key={inbox.id} tabIndex={0} aria-label={`Manage ${inbox.name || inbox.id} inbox`} onClick={() => selectInbox(inbox.id)} onKeyDown={(event) => { if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); selectInbox(inbox.id); } }}>
                <td><strong>{inbox.name || inbox.id}</strong><small>Key v{inbox.keyVersion}</small></td>
                <td>{inbox.subscriptions.map((sub) => routines.find((r) => r.id === sub.routineId)?.name).filter(Boolean).join(', ') || '-'}</td>
                <td>{Object.entries(inbox.counts).map(([state, count]) => `${state}: ${count}`).join(' · ') || '-'}</td>
              </tr>
            ))}</tbody></DataTable></section>
          )}
        </section>
      </TabsContent>
    </Tabs>
  </main>;
}
