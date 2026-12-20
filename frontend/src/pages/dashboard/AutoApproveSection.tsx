/**
 * Auto-approve settings section and its prompt-section editor, split out
 * of SettingsSections to keep both files within the size budget.
 */
import { useState, useEffect, useRef } from 'react';
import { SaveStatus } from '../../components/SaveStatus';
import { SettingRow, SettingToggle, SettingNumber } from '../../components/SettingRow';
import { SettingModelSelect } from '../../components/SettingModelSelect';
import { useSaveStatus, useSettingSave } from '../../lib/useSaveStatus';
import { useUiStore } from '../../lib/uiStore';
import { api, type SessionModelEntry } from '../../lib/api';
import { useHostCapability } from '../../lib/useCapabilities';
import { Button } from '../../components/Control';
import { ReviewerPromptSectionEditor, type PromptSection } from './ReviewerPromptSectionEditor';
import { JudgeEndpointSettings } from './JudgeEndpointSettings';
import { SettingsSection } from '../../components/SettingsSection';
import { clearSettingsCache, useSettingsRevision } from '../../lib/projectSettingsCache';
import styles from './AutoApproveSection.module.css';

// ---------------------------------------------------------------------------
// Auto-approve (+ its prompt-section editor)
// ---------------------------------------------------------------------------

export function AutoApproveSection({ active = true }: { active?: boolean }) {
  const autoApproveDefault = useUiStore((s) => s.autoApproveDefault);
  const setAutoApproveDefault = useUiStore((s) => s.setAutoApproveDefault);
  const autoApproveDelayMs = useUiStore((s) => s.autoApproveDelayMs);
  const setAutoApproveDelayMs = useUiStore((s) => s.setAutoApproveDelayMs);
  const promptSections = useUiStore((s) => s.promptSections);
  const setPromptSections = useUiStore((s) => s.setPromptSections);
  const { setPromptSections: setPromptSectionsApi, setJudgeDelay: setJudgeDelayApi,
    getJudgeModel, setJudgeModel: setJudgeModelApi, getJudgeModelOptions } = api;
  const delaySave = useSaveStatus();
  const sectionsSave = useSaveStatus();
  const autoApproveSave = useSettingSave();
  const modelSave = useSettingSave();
  const [judgeModel, setJudgeModel] = useState('');
  // The reviewer model picks an OpenCode model; the Claude judge is fixed.
  const judgeModelSelectable = useHostCapability('judgeModel');
  const [modelCatalog, setModelCatalog] = useState({ models: [] as string[], entries: [] as SessionModelEntry[], default: '' });
  const { getPromptSections, getJudgeDelay, getAutoApproveDefault } = api;
  const [defaultLoaded, setDefaultLoaded] = useState(false);
  const [defaultLoadError, setDefaultLoadError] = useState(false);
  const savingDefault = useRef(false);
  const [defaultSaving, setDefaultSaving] = useState(false);
  const settingsRevision = useSettingsRevision();

  useEffect(() => {
    if (!active || defaultSaving) return;
    let current = true;
    getAutoApproveDefault().then((enabled) => {
      if (current && !savingDefault.current) {
        setAutoApproveDefault(enabled);
        setDefaultLoaded(true);
        setDefaultLoadError(false);
      }
    }).catch(() => {
      if (current && !savingDefault.current) { setDefaultLoaded(false); setDefaultLoadError(true); }
    });
    return () => { current = false; };
  }, [active, getAutoApproveDefault, setAutoApproveDefault, settingsRevision, defaultSaving]);

  // Settings keeps this section mounted while open: load what the backend
  // judge actually uses, even if another client changed it.
  useEffect(() => {
    getPromptSections().then(setPromptSections).catch(() => { /* best-effort */ });
    getJudgeDelay().then(setAutoApproveDelayMs).catch(() => { /* best-effort */ });
  }, [getPromptSections, getJudgeDelay, setPromptSections, setAutoApproveDelayMs]);

  useEffect(() => {
    const controller = new AbortController();
    // Best-effort: an older or remote backend may omit these fields, and a
    // missing catalog must degrade to "Default" rather than crash Settings.
    getJudgeModel().then((model) => setJudgeModel(model ?? '')).catch(() => { /* best-effort */ });
    getJudgeModelOptions(controller.signal)
      .then((catalog) => setModelCatalog({ models: catalog?.models ?? [], entries: catalog?.entries ?? [], default: catalog?.default ?? '' }))
      .catch(() => { /* best-effort */ });
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // "" is the stored value meaning "use the built-in default", so it is a
  // real option rather than an empty placeholder.

  const saveSections = (next: PromptSection[]) => {
    setPromptSections(next);
    void sectionsSave.track(() => setPromptSectionsApi(next));
  };

  return (
    <>
      <SettingsSection title="Auto-approve">
      <SettingRow setting="auto-approve-default">
        <SettingToggle
          ariaLabel="Enable auto-approve by default"
          checked={autoApproveDefault}
          disabled={!defaultLoaded || defaultSaving}
          save={autoApproveSave}
          onSave={async (next) => {
            if (savingDefault.current) return;
            savingDefault.current = true;
            setDefaultSaving(true);
            try {
              await api.setAutoApproveDefault(next);
              setAutoApproveDefault(next);
            } finally {
              savingDefault.current = false;
              setDefaultSaving(false);
            }
          }}
        />
        {defaultLoadError && <span role="alert">Auto-approve default unavailable. <Button type="button" size="small" onClick={clearSettingsCache}>Retry</Button></span>}
      </SettingRow>
      <SettingRow setting="human-review-window">
        <SettingNumber
          ariaLabel="Human review window in seconds"
          unit="s"
          min={0}
          max={60}
          value={Math.round(autoApproveDelayMs / 1000)}
          parse={(raw) => Math.max(0, Math.min(60, raw)) * 1000}
          save={delaySave}
          onSave={(ms) => {
            setAutoApproveDelayMs(ms);
            return setJudgeDelayApi(ms);
          }}
        />
      </SettingRow>
      </SettingsSection>
      <SettingsSection title="AI reviewer">
      <JudgeEndpointSettings />
      {judgeModelSelectable && <SettingRow setting="reviewer-model" desc="Model used when Reviewer API is OpenCode. Custom endpoints use their own model ID.">
        <SettingModelSelect
          ariaLabel="Auto-approve reviewer model"
          defaultLabel={modelCatalog.default ? `Default (${modelCatalog.default})` : 'Default'}
          value={judgeModel}
          models={modelCatalog.models}
          modelEntries={modelCatalog.entries}
          save={modelSave}
          onSave={(next) => {
            setJudgeModel(next);
            return setJudgeModelApi(next);
          }}
        />
      </SettingRow>}

      <SettingRow
        block
        setting="reviewer-prompt-sections"
        label={
          <>
            Reviewer prompt sections
            <SaveStatus state={sectionsSave.state} />
          </>
        }
      >
        <div className={styles.sections}>
          {promptSections.map((section, i) => (
            <ReviewerPromptSectionEditor
              key={i}
              section={section}
              number={i + 1}
              onChange={(updated) => {
                const next = [...promptSections];
                next[i] = updated;
                saveSections(next);
              }}
              onRemove={() => saveSections(promptSections.filter((_, j) => j !== i))}
            />
          ))}
          <Button
            type="button"
            variant="accent"
            className={styles.add}
            onClick={() => saveSections([...promptSections, { title: '', content: '' }])}
          >
            + Add section
          </Button>
        </div>
      </SettingRow>
      </SettingsSection>
    </>
  );
}
