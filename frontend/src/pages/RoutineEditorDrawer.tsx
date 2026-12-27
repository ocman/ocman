import { useEffect, useState, type FormEvent } from 'react';
import { Button, SelectField, TextField, TextareaField } from '../components/Control';
import { CheckboxField } from '../components/CheckboxField';
import { Drawer } from '../components/Drawer';
import { InlineAlert } from '../components/InlineAlert';
import { ModalFooter } from '../components/ModalFooter';
import { SearchSelect } from '../components/SearchSelect';
import { ModelSelect } from '../components/ModelSelect';
import { PermissionRulesEditor } from '../components/PermissionRulesEditor';
import { useMachinePlatforms } from '../lib/useCapabilities';
import { basePlatform, modelRefPlatform, qualifyModelRef, splitModelRef } from '../lib/modelRef';
import { WebhookTriggerFields } from '../components/WebhookTriggerFields';
import { api, type PermissionRule, type Routine, type RoutineInput, type RoutineScheduleKind, type RoutineSessionMode, type SessionModelEntry } from '../lib/api';
import type { WebhookInbox } from '../lib/api.types';
import { saveTrigger, triggerFor, type Trigger } from '../lib/webhookFilters';
import { cleanTitle } from '../lib/format';
import { useRoutineFormLookups } from '../lib/routineQueries';
import { useNamedModelCatalog } from '../lib/useNamedModelCatalog';
import { useUnsavedChangesGuard } from '../lib/useUnsavedChangesGuard';
import styles from './RoutineEditorDrawer.module.css';

const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
type FormState = {
  name: string; prompt: string; directory: string; agent: string; model: string; reasoning: string;
  sessionMode: RoutineSessionMode; sessionId: string; remoteId: string;
  worktree: boolean; cleanupWorktree: boolean;
  kind: RoutineScheduleKind; timeoutMinutes: string; at: string; cron: string; timezone: string;
  enabled: boolean; deleteAfterSuccess: boolean; archiveSessionAfterSuccess: boolean; notifyOnSuccess: boolean;
};

const emptyForm = (): FormState => ({
  name: '', prompt: '', directory: '', agent: '', model: '', reasoning: '', sessionMode: 'new', sessionId: '', remoteId: '', kind: 'none', timeoutMinutes: '30', at: '', cron: '', timezone,
  enabled: true, deleteAfterSuccess: false, archiveSessionAfterSuccess: false, notifyOnSuccess: false,
  worktree: false, cleanupWorktree: false,
});

function formFor(routine: Routine): FormState {
  const config = JSON.parse(routine.scheduleConfigJSON || '{}') as { at?: number; cron?: string; timezone?: string };
  return {
    name: routine.name, prompt: routine.prompt, directory: routine.directory, agent: routine.agent,
    model: splitModelRef(routine.model).platform ? routine.model : qualifyModelRef(basePlatform(routine.platform || ''), routine.model),
    reasoning: routine.reasoning ?? '',
    sessionMode: routine.sessionMode, sessionId: routine.sessionId, remoteId: routine.remoteId, kind: routine.scheduleKind,
    worktree: routine.worktree ?? false, cleanupWorktree: routine.cleanupWorktree ?? false,
    timeoutMinutes: String(Math.max(1, Math.round((routine.nextDueAt - routine.updatedAt) / 60_000))),
    at: config.at ? new Date(config.at - new Date(config.at).getTimezoneOffset() * 60_000).toISOString().slice(0, 16) : '',
    cron: config.cron ?? '', timezone: config.timezone ?? timezone, enabled: routine.enabled,
    deleteAfterSuccess: routine.deleteAfterSuccess, archiveSessionAfterSuccess: routine.archiveSessionAfterSuccess, notifyOnSuccess: routine.notifyOnSuccess,
  };
}

function inputFor(form: FormState, permissionRules: PermissionRule[]): RoutineInput {
  return {
    name: form.name, prompt: form.prompt, directory: form.directory, remoteId: form.remoteId || 'local', agent: form.agent, model: form.model, reasoning: form.reasoning,
    sessionMode: form.sessionMode, sessionId: form.sessionId,
    worktree: form.worktree, cleanupWorktree: form.cleanupWorktree,
    schedule: {
      kind: form.kind,
      ...(form.kind === 'timeout' ? { timeoutMs: Number(form.timeoutMinutes) * 60_000 } : {}),
      ...(form.kind === 'once' ? { at: new Date(form.at).getTime() } : {}),
      ...(form.kind === 'cron' ? { cron: form.cron, timezone: form.timezone } : {}),
    },
    enabled: form.enabled, deleteAfterSuccess: form.deleteAfterSuccess, archiveSessionAfterSuccess: form.archiveSessionAfterSuccess,
    notifyOnSuccess: form.notifyOnSuccess, permissionRules,
  };
}

function parsePermissionRules(json: string): PermissionRule[] {
  try { return JSON.parse(json) as PermissionRule[]; } catch { return []; }
}

function sessionKey(remoteId: string, id: string) {
  return `${encodeURIComponent(remoteId || 'local')}:${encodeURIComponent(id)}`;
}

type EditorProps = {
  routine?: Routine; inboxes: WebhookInbox[]; onClose: () => void; onSaved: () => void; onRefresh: () => Promise<void>;
  onBusyChange?: (busy: boolean) => void;
  onDirtyChange?: (dirty: boolean) => void;
};

export function RoutineEditorDrawer(props: EditorProps) {
  const [busy, setBusy] = useState(false);
  const [dirty, setDirty] = useState(false);
  const { confirmDiscard } = useUnsavedChangesGuard(dirty);
  const close = async () => {
    if (!busy && (!dirty || await confirmDiscard())) props.onClose();
  };
  return <Drawer title="New routine" onClose={() => void close()} canClose={!busy} closeLabel="Close routine form" backdropTestId="routine-drawer-backdrop">
    <RoutineEditorForm {...props} onClose={() => void close()} onBusyChange={setBusy} onDirtyChange={setDirty} />
  </Drawer>;
}

export function RoutineEditorForm({ routine, inboxes, onClose, onSaved, onRefresh, onBusyChange, onDirtyChange }: EditorProps) {
  const [form, setForm] = useState<FormState>(() => routine ? formFor(routine) : emptyForm());
  const [editing, setEditing] = useState(routine?.id);
  const [rules, setRules] = useState(() => routine ? parsePermissionRules(routine.permissionRulesJSON) : []);
  const [trigger, setTrigger] = useState<Trigger>(() => triggerFor(routine?.id, inboxes));
  const snapshot = JSON.stringify([form, rules, trigger]);
  const [initial] = useState(snapshot);
  const dirty = snapshot !== initial;
  const [catalog, setCatalog] = useState({ agents: [] as string[], models: [] as SessionModelEntry[], platform: '' });
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useEffect(() => { onBusyChange?.(busy); }, [busy, onBusyChange]);
  useEffect(() => { onDirtyChange?.(dirty); }, [dirty, onDirtyChange]);


  const { projects, sessions, sessionsLoading, lookupError } = useRoutineFormLookups(form.directory);
  const shownError = error || lookupError;

  // An existing session offers its own catalog; a routine creating sessions
  // offers every platform's models on the machine, and the model's platform
  // supplies the agents (the backend runs the routine on the model's platform).
  const machinePlatforms = useMachinePlatforms(form.remoteId || 'local');
  const namedCatalog = useNamedModelCatalog(form.sessionMode === 'existing' ? '' : form.directory, form.remoteId || 'local', catalog.models);
  const modelEntries = form.sessionMode === 'existing' ? catalog.models : namedCatalog.entries;
  // A session's catalog may name its models by native tool, by connection or not
  // at all. Its rows carry the session's platform, so give the saved model the same.
  const sessionPlatform = form.sessionMode === 'existing' ? catalog.platform : '';
  const sessionKind = machinePlatforms.find((p) => basePlatform(p.id) === sessionPlatform)?.kind;
  const shownModel = sessionPlatform && modelRefPlatform(form.model) === sessionKind ? qualifyModelRef(sessionPlatform, splitModelRef(form.model).model) : form.model;
  const modelPlatform = machinePlatforms.find((p) => basePlatform(p.id) === modelRefPlatform(form.model))?.id;
  useEffect(() => {
    let active = true;
    const done = (agents: string[], models: SessionModelEntry[], platform = '') => { if (active) setCatalog({ agents, models, platform }); };
    const load = () => {
      if (!form.directory) { done([], []); return; }
      setCatalogLoading(true);
      let loading: Promise<void>;
      if (form.sessionMode === 'existing') {
        const source = sessions.find((session) => session.id === form.sessionId) ?? sessions.find((session) => session.directory === form.directory && (session.remoteId || 'local') === (form.remoteId || 'local') && !session.parentId && !session.stale);
        loading = !source ? Promise.resolve(done([], [])) : Promise.all([api.agents(source.id, undefined, source.platform), api.sessionModels(source.id, source.platform)]).then(
          ([agents, models]) => done(agents.map((agent) => agent.name), models.models.filter((model) => !model.hidden && (!models.hasProviders || model.isAvailable !== false)).map((model) => ({ ...model, platform: basePlatform(source.platform) })), basePlatform(source.platform)));
      } else {
        loading = api.prepareSession({ directory: form.directory, remoteId: form.remoteId || 'local', platform: modelPlatform }).then((prepared) => done(
          prepared.agents.filter((agent) => agent.mode !== 'subagent').map((agent) => agent.name),
          prepared.models.models.filter((model) => !model.hidden && (!prepared.models.hasProviders || model.isAvailable !== false)), prepared.platform));
      }
      loading.catch(() => done([], [])).finally(() => { if (active) setCatalogLoading(false); });
    };
    load();
    return () => { active = false; };
  }, [form.directory, form.remoteId, form.sessionMode, form.sessionId, modelPlatform, sessions]);

  const submit = async (event: FormEvent) => {
    event.preventDefault(); setBusy(true); setError('');
    let created = false;
    try {
      const input = inputFor(form, rules);
      const saved = editing ? await api.routines.update(editing, input) : await api.routines.create(input);
      if (!editing) { setEditing(saved.id); created = true; }
      await saveTrigger(saved.id, trigger, inboxes);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save routine.'); setBusy(false);
      // A created routine remains claimed when trigger saving fails, so retry updates it.
      if (created) void onRefresh().catch(() => undefined);
      return;
    }
    setBusy(false);
    onSaved();
  };

  const availableProjects = projects.filter((project) => !project.archived);
  const projectOptions = Array.from(new Map(availableProjects.map((project) => [sessionKey(project.remoteId || 'local', project.directory), {
    value: sessionKey(project.remoteId || 'local', project.directory), label: `${project.directory}${project.remoteName ? ` · ${project.remoteName}` : ''}`,
  }])).values());
  projectOptions.unshift({ value: '', label: 'Choose when running' });
  const selectedProjectKey = form.directory ? sessionKey(form.remoteId, form.directory) : '';
  if (selectedProjectKey && !projectOptions.some((option) => option.value === selectedProjectKey)) projectOptions.unshift({ value: selectedProjectKey, label: form.directory });
  const availableSessions = sessions.filter((session) => session.directory === form.directory && (session.remoteId || 'local') === (form.remoteId || 'local') && !session.parentId && !session.archived && !session.stale);
  const sessionOptions = availableSessions.map((session) => ({ value: sessionKey(session.remoteId || 'local', session.id), label: `${cleanTitle(session.title) || session.id}${session.remoteName ? ` · ${session.remoteName}` : ''}` }));
  const selectedSessionKey = form.sessionId ? sessionKey(form.remoteId, form.sessionId) : '';
  if (selectedSessionKey && !sessionOptions.some((option) => option.value === selectedSessionKey)) sessionOptions.unshift({ value: selectedSessionKey, label: form.sessionId });
  const agentOptions = ['', ...new Set([...catalog.agents, form.agent].filter(Boolean))].map((value) => ({ value, label: value || 'Default agent' }));

  return <form onSubmit={submit}>
      {shownError && <InlineAlert>{shownError}</InlineAlert>}
      <fieldset disabled={busy} className={styles.fields}>
        <label className={styles.field}>Name<TextField required data-autofocus value={form.name} onChange={(event) => setForm({ ...form, name: event.target.value })} /></label>
        <label className={styles.field}>Prompt<TextareaField className={styles.prompt} required value={form.prompt} onChange={(event) => setForm({ ...form, prompt: event.target.value })} /></label>
        <div className={styles.field}><span>Project</span><SearchSelect value={selectedProjectKey} options={projectOptions} ariaLabel="Project" placeholder="Select a project" searchLabel="Search projects" disabled={busy} onChange={(key) => {
          if (!key) { setForm({ ...form, directory: '', sessionMode: 'new', sessionId: '', kind: 'none' }); return; }
          const project = availableProjects.find((item) => sessionKey(item.remoteId || 'local', item.directory) === key);
          if (project) setForm({ ...form, directory: project.directory, remoteId: project.remoteId || 'local', sessionId: '', agent: '', model: '', reasoning: '' });
        }} /></div>
        <label className={styles.field}>Trigger<SelectField aria-label="Trigger" value={trigger.inboxId ? `webhook:${trigger.inboxId}` : form.kind} onChange={(event) => {
          const value = event.target.value;
          if (value.startsWith('webhook:')) { setForm({ ...form, kind: 'none' }); setTrigger({ ...trigger, inboxId: value.slice('webhook:'.length) }); }
          else { setForm({ ...form, kind: value as RoutineScheduleKind }); setTrigger({ ...trigger, inboxId: '' }); }
        }}>
          <option value="none">Manual only</option>
          <optgroup label="Schedule" disabled={!form.directory}><option value="timeout">Timeout</option><option value="once">Once</option><option value="cron">Cron</option></optgroup>
          {inboxes.length > 0 && <optgroup label="Webhook">{inboxes.map((inbox) => <option key={inbox.id} value={`webhook:${inbox.id}`}>Webhook: {inbox.name || inbox.id}</option>)}</optgroup>}
        </SelectField>{inboxes.length === 0 && <small className={styles.help}>Create an inbox on the Webhook inboxes tab to trigger this routine from a webhook.</small>}</label>
        {trigger.inboxId && <WebhookTriggerFields trigger={trigger} onChange={setTrigger} disabled={busy} />}
        {!form.directory && <p className={styles.help}>Choose a project at launch. Each run creates a new session on the routine's machine.</p>}
        {!form.directory && trigger.inboxId && <label className={styles.field}>Webhook project field<TextField aria-label="Webhook project field" required placeholder="/repository/clone_url" value={trigger.projectPointer ?? ''} onChange={(event) => setTrigger({ ...trigger, projectPointer: event.target.value })} /><small className={styles.help}>JSON pointer to a repository URL, project key or absolute directory. Must match exactly one known project on this machine.</small></label>}
        {form.kind === 'timeout' && <label className={styles.field}>Minutes from now<TextField required min="1" type="number" value={form.timeoutMinutes} onChange={(event) => setForm({ ...form, timeoutMinutes: event.target.value })} /></label>}
        {form.kind === 'once' && <label className={styles.field}>Run at<TextField required type="datetime-local" value={form.at} onChange={(event) => setForm({ ...form, at: event.target.value })} /></label>}
        {form.kind === 'cron' && <><label className={styles.field}>Cron expression<TextField required placeholder="0 9 * * *" value={form.cron} onChange={(event) => setForm({ ...form, cron: event.target.value })} /></label><label className={styles.field}>Timezone<TextField required value={form.timezone} onChange={(event) => setForm({ ...form, timezone: event.target.value })} /></label></>}
        <CheckboxField label="Enabled" checked={form.enabled} onChange={(event) => setForm({ ...form, enabled: event.target.checked })} />
        <details className={styles.group}>
          <summary>Session and model</summary><div className={styles.groupFields}>
            <label className={styles.field}>Session<SelectField aria-label="Session" value={form.sessionMode} onChange={(event) => setForm({ ...form, sessionMode: event.target.value as RoutineSessionMode, sessionId: '', worktree: false, cleanupWorktree: false })}><option value="new">New session</option><option value="reuse" disabled={!form.directory}>Reuse session</option><option value="existing" disabled={!form.directory}>Existing session</option></SelectField><small className={styles.help}>{form.sessionMode === 'new' ? 'Create a fresh session for every run.' : form.sessionMode === 'reuse' ? 'Create one on the first run, then keep using it.' : 'Continue a session from this project.'}</small></label>
            {form.sessionMode === 'new' && <label className={styles.field}>Workspace<SelectField aria-label="Workspace" value={form.worktree ? 'worktree' : 'local'} onChange={(event) => setForm({ ...form, worktree: event.target.value === 'worktree', cleanupWorktree: false })}><option value="local">Current checkout</option><option value="worktree">Worktree</option></SelectField><small className={styles.help}>Worktree creates a separate branch and checkout for every run.</small></label>}
            {form.worktree && <div><CheckboxField label="Clean up worktree after a successful run" checked={form.cleanupWorktree} onChange={(event) => setForm({ ...form, cleanupWorktree: event.target.checked })} /><p className={styles.help}>Removes the clean checkout, retaining its branch and session history. Failed runs and worktrees with uncommitted files are kept.</p></div>}
            {form.sessionMode === 'existing' && <div className={styles.field}><span>Existing session</span><SearchSelect value={selectedSessionKey} options={sessionOptions} ariaLabel="Existing session" placeholder={sessionsLoading ? 'Loading sessions...' : 'Select a session'} searchLabel="Search sessions" disabled={busy || sessionsLoading || !form.directory} onChange={(key) => {
              const session = availableSessions.find((item) => sessionKey(item.remoteId || 'local', item.id) === key);
              if (session) setForm({ ...form, sessionId: session.id, remoteId: session.remoteId || 'local' });
            }} /></div>}
            <div className={styles.field}><span>Agent</span><SearchSelect value={form.agent} options={agentOptions} ariaLabel="Agent" placeholder="Default agent" searchLabel="Search agents" disabled={busy || catalogLoading || !form.directory} onChange={(agent) => setForm({ ...form, agent })} /></div>
            <div className={styles.field}><span>Model</span><ModelSelect value={shownModel} models={[]} modelEntries={modelEntries} disabled={busy || catalogLoading || namedCatalog.loading || !form.directory} onChange={(model) => setForm({ ...form, model, reasoning: model === shownModel ? form.reasoning : '', agent: !model || !catalog.platform || modelRefPlatform(model) === basePlatform(catalog.platform) ? form.agent : '' })}
              reasoning={{ value: form.reasoning, onChange: (reasoning) => setForm({ ...form, reasoning }) }} />{namedCatalog.error && <small role="alert">Some platform model catalogs could not be loaded.</small>}</div>
          </div>
        </details>
        <details className={styles.group}>
          <summary>After a run</summary><div className={styles.groupFields}>
            <CheckboxField label="Delete after a successful run" checked={form.deleteAfterSuccess} onChange={(event) => setForm({ ...form, deleteAfterSuccess: event.target.checked })} />
            <CheckboxField label="Archive session after a successful run" checked={form.archiveSessionAfterSuccess} onChange={(event) => setForm({ ...form, archiveSessionAfterSuccess: event.target.checked })} />
            <div><CheckboxField label="Notify in the Inbox after a successful run" checked={form.notifyOnSuccess} onChange={(event) => setForm({ ...form, notifyOnSuccess: event.target.checked })} /><p className={styles.help}>Runs that fail or are interrupted always notify.</p></div>
          </div>
        </details>
        <details className={styles.group}>
          <summary>Permissions</summary><div className={styles.groupFields}>
            <p className={styles.help}>Applied only when this routine creates a new session. Existing and previously reused sessions keep their current rules.</p>
            <PermissionRulesEditor rules={rules} onChange={setRules} disabled={busy} />
          </div>
        </details>
        <ModalFooter label="Routine form actions"><Button disabled={busy || (form.sessionMode === 'existing' && !form.sessionId)} aria-busy={busy} type="submit" variant="accent">{editing ? 'Save changes' : 'Create routine'}</Button><Button type="button" disabled={busy} onClick={onClose}>Cancel</Button></ModalFooter>
      </fieldset>
    </form>;
}
