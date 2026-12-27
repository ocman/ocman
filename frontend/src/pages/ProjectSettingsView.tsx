import { useEffect, useRef, useState } from 'react';
import { useParams, useSearchParams } from 'react-router-dom';
import { api, type SessionModelEntry } from '../lib/api';
import { useNamedModelCatalog } from '../lib/useNamedModelCatalog';
import { qualifyModelRef } from '../lib/modelRef';
import { SettingModelSelect } from '../components/SettingModelSelect';
import { useSettingSave } from '../lib/useSaveStatus';
import { SettingRow, SettingToggle } from '../components/SettingRow';
import { SaveStatus } from '../components/SaveStatus';
import { InlineAlert } from '../components/InlineAlert';
import { EmptyState } from '../components/EmptyState';
import { LoadingState } from '../components/LoadingState';
import { Button, ButtonGroup } from '../components/Control';
import { IconButton } from '../components/IconButton';
import styles from './ProjectSettingsView.module.css';
import { ProjectShell } from './ProjectShell';
import { ProjectQuickSettings } from '../components/ProjectQuickSettings';
import { DataTable } from '../components/DataTable';
import { clearSettingsCache, useSettingsRevision, type ProjectDefaults } from '../lib/projectSettingsCache';
import { PERMISSION_MODES } from '../lib/permissionModes';

export function ProjectSettingsView() {
  const { dir } = useParams();
  const directory = dir ? decodeURIComponent(dir) : '';
  const [params] = useSearchParams();
  const remoteId = params.get('remoteId') || 'local';
  return <ProjectShell view="settings"><ProjectSettingsContent key={JSON.stringify([directory, remoteId])} directory={directory} remoteId={remoteId} /></ProjectShell>;
}

function ProjectSettingsContent({ directory, remoteId }: { directory: string; remoteId: string }) {
  const revision = useSettingsRevision();
  const mutation = useRef({ generation: 0, pending: false });
  const [attempt, setAttempt] = useState(0);
  const [defaults, setDefaults] = useState<ProjectDefaults>();

  const [models, setModels] = useState<string[]>([]);
  const [off, setOff] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [options, setOptions] = useState<SessionModelEntry[]>([]);
  const catalog = useNamedModelCatalog(directory, remoteId, options);
  const [catalogError, setCatalogError] = useState<string | null>(null);
  const [catalogAttempt, setCatalogAttempt] = useState(0);
  const listSave = useSettingSave();
  const addSave = useSettingSave();
  const offSave = useSettingSave();
  const saving = listSave.state === 'saving' || addSave.state === 'saving' || offSave.state === 'saving';
  // ponytail: enable remote edits after fallback storage, cache, and runtime selection become owner-scoped.
  const fallbackReadOnly = remoteId !== 'local';
  const fallbackDisabled = saving || fallbackReadOnly;

  useEffect(() => {
    if (!directory) return;
    const ac = new AbortController();
    const generation = mutation.current.generation;
    api.projectSettings(directory, ac.signal, remoteId).then((ps) => {
      if (ac.signal.aborted) return;
      if (generation === mutation.current.generation && !mutation.current.pending) {
        setModels(ps.models);
        setOff(ps.off);
      }
      setDefaults(ps.defaults);
      setLoaded(true);
      setLoadError(null);
    }).catch((err) => { if (!ac.signal.aborted) setLoadError(String(err?.message ?? err)); });
    return () => ac.abort();
  }, [directory, remoteId, revision, attempt]);

  useEffect(() => {
    if (fallbackReadOnly) return;
    const controller = new AbortController();
    api.prepareSession({ directory, remoteId }, controller.signal).then((catalog) => {
      if (controller.signal.aborted) return;
      setOptions(catalog.models.models);
      setCatalogError(null);
    }).catch((err) => { if (!controller.signal.aborted) setCatalogError(err instanceof Error ? err.message : String(err)); });
    return () => controller.abort();
  }, [directory, remoteId, catalogAttempt, fallbackReadOnly]);

  // Optimistic write of the whole settings blob; revert on failure.
  const persist = async (nextModels: string[], nextOff: boolean) => {
    if (fallbackReadOnly) throw new Error('Remote fallback settings are read-only.');
    const prev = { models, off };
    mutation.current.generation++;
    mutation.current.pending = true;
    setModels(nextModels);
    setOff(nextOff);
    setError(null);
    try {
      await api.setProjectSettings(directory, nextModels, nextOff, remoteId);
      clearSettingsCache();
    } catch (err) {
      setModels(prev.models);
      setOff(prev.off);
      setError(err instanceof Error ? err.message : String(err));
      throw err;
    } finally {
      mutation.current.generation++;
      mutation.current.pending = false;
      setAttempt((value) => value + 1);
    }
  };

  const edit = (next: string[]) => {
    void listSave.track(() => persist(next, off)).catch(() => {});
  };
  const move = (i: number, delta: number) => {
    const next = [...models];
    [next[i], next[i + delta]] = [next[i + delta], next[i]];
    edit(next);
  };

  if (!loaded) {
    return <div className={styles.section}>{loadError ? <InlineAlert onRetry={() => setAttempt((value) => value + 1)}>{loadError}</InlineAlert> : <LoadingState>Loading project settings…</LoadingState>}</div>;
  }

  return (
    <div className={styles.section} data-testid="project-settings">
      {error && <InlineAlert>{error}</InlineAlert>}
      {loadError && <InlineAlert onRetry={() => setAttempt((value) => value + 1)}>{loadError}</InlineAlert>}
      {fallbackReadOnly && <p role="note" className={styles.note}>Fallback model lists are shared by project path. Edit them on the local machine. Startup defaults remain specific to this machine.</p>}
      {catalogError && <InlineAlert onRetry={() => setCatalogAttempt((value) => value + 1)}>{catalogError}</InlineAlert>}
      <DataTable framed className={styles.table} aria-label="Project settings">
        <thead><tr><th scope="col">Setting</th><th scope="col">Value</th><th scope="col">Actions</th></tr></thead>
        <tbody>
          {[
            ['Default model', defaults?.model ? `${defaults.model}${defaults.reasoning ? ` (${defaults.reasoning} effort)` : ''}` : 'Use inherited default'],
            ['Default agent', defaults?.agent || 'Use inherited default'],
            ['Default worktree behavior', defaults?.worktree === 'worktree' ? 'New worktree when available' : defaults?.worktree === 'current' ? 'Current checkout' : 'Use inherited default'],
            ['Default permission mode', PERMISSION_MODES.find((mode) => mode.id === defaults?.permissionMode && mode.id !== 'default')?.label || 'Use inherited default'],
          ].map(([name, value], index) => <tr key={name}><th scope="row">{name}</th><td className={styles.value}>{value}</td>{index === 0 && <td rowSpan={4}>
            <ProjectQuickSettings directory={directory} remoteId={remoteId} triggerLabel="Edit project defaults" disabled={saving}>Edit defaults</ProjectQuickSettings>
          </td>}</tr>)}
          <tr><th scope="row">Fallback models</th><td>
        {models.length === 0 ? (
          <EmptyState data-testid="project-models-empty">
            No fallback models configured. New conversations use the default model above or the inherited default, without automatic model switching.
          </EmptyState>
        ) : (
          <ol className={styles.models} aria-label="Project models">
            {models.map((m, i) => (
              <li key={m} className={styles.model}>
                <span className={styles.name}>{m}</span>
                {i === 0 && <small data-testid="project-default-badge">Project default</small>}
                <ButtonGroup label={`Actions for ${m}`}>
                  <IconButton label={`Move ${m} up`} icon="bi-arrow-up" disabled={fallbackDisabled || i === 0} onClick={() => move(i, -1)} />
                  <IconButton label={`Move ${m} down`} icon="bi-arrow-down" disabled={fallbackDisabled || i === models.length - 1} onClick={() => move(i, 1)} />
                  <Button type="button" size="small" variant="danger" aria-label={`Remove ${m}`} disabled={fallbackDisabled} onClick={() => edit(models.filter((x) => x !== m))}>
                    Remove
                  </Button>
                </ButtonGroup>
              </li>
            ))}
          </ol>
        )}
        </td><td>{models.length > 0 && (
          <ButtonGroup label="Project model list actions">
            <Button type="button" size="small" variant="danger" disabled={fallbackDisabled} onClick={() => edit([])}>Clear list</Button>
            <SaveStatus state={listSave.state} />
          </ButtonGroup>
        )}</td></tr>
      <tr><th scope="row">Disable fallthrough</th><td>{off ? 'No automatic fallback' : 'Try the next model'}</td><td>
        <SettingToggle
          testId="project-fallthrough-off"
          ariaLabel="Disable fallthrough"
          checked={off}
          disabled={fallbackDisabled || models.length === 0}
          save={offSave}
          onSave={(next) => persist(models, next)}
        />
      </td></tr>
      </tbody></DataTable>
      <SettingRow setting="project-add-model">
        <SettingModelSelect
          value=""
          models={[]}
          modelEntries={catalog.entries.filter((model) => !models.includes(qualifyModelRef(model.platform, `${model.provider}/${model.model}`)))}
          save={addSave}
          onSave={(next) => persist([...models, next], off)}
          ariaLabel="Add model"
          defaultLabel="Add a model…"
          disabled={fallbackDisabled || catalog.loading || models.length >= 10}
        />
        {catalog.error && <small role="alert">Some platform model catalogs could not be loaded.</small>}
      </SettingRow>
    </div>
  );
}
