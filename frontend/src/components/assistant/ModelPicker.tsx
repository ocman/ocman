import { useEffect, useReducer, useRef, useState, type ReactNode } from 'react';
import type { SessionModelEntry } from '../../lib/api';
import { isMacPlatform } from '../../lib/shortcuts';
import { useIsPhone } from '../../lib/useIsPhone';
import { ModelLabel } from '../ModelLogo';
import { PlatformLogo } from '../PlatformBadge';
import { Button } from '../Control';
import { CommandListPicker } from './CommandListPicker';
import { buildModelEntries, isPinnedModel, modelSearchKeys, modelSectionOf, modelSectionOrder, type ModelEntry } from './modelEntries';
import { ModelBadges } from './ModelBadges';
import { useModelPlatformTabs } from './useModelPlatformTabs';
import { favoritesTab } from './favoritesTab';
import { describeModel } from './composerModel';
import { EffortSlider } from './EffortSlider';
import type { PickerTabsConfig } from '../PickerTabs';
import './ModelPicker.css';
import './ModelPickerDialog.css';

export interface ModelPickerContext {
  tabs?: PickerTabsConfig;
  status?: ReactNode;
  /** Replaces the selected account's list while a tab browses another source (favorites, a sibling account). */
  view?: { entries: SessionModelEntry[]; status?: ReactNode };
  /** Called when the picker closes, so browsing never outlives it. */
  onDismiss?: () => void;
}

const favoritesFacet = { ...favoritesTab, matches: (entry: ModelEntry) => entry.isFavorite };

export interface ModelPickerProps {
  context?: ModelPickerContext;
  open: boolean;
  models: string[];
  // When provided, takes precedence over `models` and unlocks badges,
  // provider names, and favorites-aware sorting. `models` remains the
  // fallback for backward compatibility.
  modelEntries?: SessionModelEntry[];
  currentModel?: string;
  initialQuery?: string;
  onSelect: (model: string) => void;
  reasoning?: { current?: string; onSelect: (value: string) => void };
  // Optional star-toggle handler. Calls back with the desired next state
  // (true = favorite, false = unfavorite). The parent owns the
  // persistence; the picker just flips the UI via the updated
  // `modelEntries` it receives on re-render.
  onToggleFavorite?: (provider: string, model: string, nextFavorite: boolean, platform?: string) => void;
  onClose: () => void;
  onBack?: () => void;
}

// Command-palette–style modal for picking a model. Reuses the visual styling
// of `CommandPalette` so it feels consistent with the rest of the app.
export function ModelPicker({
  open,
  models,
  modelEntries,
  currentModel,
  initialQuery,
  onSelect,
  onToggleFavorite,
  onClose,
  onBack,
  context,
  reasoning,
}: ModelPickerProps) {
  const phoneLayout = useIsPhone();
  const catalog = context?.view?.entries ?? modelEntries;
  const { rich: useRich, multiPlatform, entries } = buildModelEntries(context?.view ? [] : models, catalog, currentModel);
  const { tabs, visibleEntries } = useModelPlatformTabs(entries, context?.tabs ? undefined : favoritesFacet);
  const activeTabs = context?.tabs ?? tabs;
  const viewingFavorites = activeTabs?.value === favoritesTab.value;
  const accountStatus = context?.view ? undefined : context?.status;
  const dismiss = useRef(context?.onDismiss);
  useEffect(() => { dismiss.current = context?.onDismiss; });
  useEffect(() => {
    if (open) return () => dismiss.current?.();
  }, [open]);
  const optionsFor = (model: string) => describeModel(model, catalog).reasoningOptions;
  // Two-step pick: the first click on a model with reasoning levels makes
  // it the active row so an effort can be chosen; clicking it again (or
  // Enter) confirms. A pending effort belongs to the model it was chosen
  // for: other models start at their current or default effort.
  const [pending, setPending] = useState({ model: currentModel ?? '', level: reasoning?.current ?? '' });
  const effortOptions = (model: string | undefined) => (model && reasoning && !accountStatus ? optionsFor(model) : []);
  const levelFor = (model: string) => {
    const level = pending.model === model ? pending.level : model === currentModel ? reasoning?.current ?? '' : '';
    return optionsFor(model).includes(level) ? level : '';
  };
  const confirm = (model: string, next: string) => {
    const options = reasoning ? optionsFor(model) : [];
    if (model !== currentModel || options.length === 0) onSelect(model);
    if (options.length > 0 && (model !== currentModel || next !== (reasoning?.current ?? ''))) reasoning?.onSelect(next);
  };
  const footer = (active: ModelEntry | undefined) => {
    const options = effortOptions(active?.value);
    if (!active) return null;
    const canFavorite = onToggleFavorite && active.provider;
    const effort = options.length > 0 && (
      <EffortSlider options={options} value={levelFor(active.value)} onChange={(level) => setPending({ model: active.value, level })}
        onConfirm={(level) => { confirm(active.value, level); onClose(); }} />
    );
    return (
      <div className="oc-model-picker-effort">
        {phoneLayout && effort}
        <div className="oc-model-picker-actions">
          {onToggleFavorite && active.provider && (
            <Button type="button" size="small" variant="ghost" key={active.value}
              aria-label={`Favorite ${active.modelName}`} aria-pressed={active.isFavorite}
              onClick={() => onToggleFavorite(active.provider, active.model, !active.isFavorite, active.platform || undefined)}>
              <i className={active.isFavorite ? 'bi bi-star-fill' : 'bi bi-star'} aria-hidden="true" /> Favorite
            </Button>
          )}
          {!phoneLayout && <div className="oc-model-picker-effort-hint">
            <span><kbd aria-label="Up and Down arrow keys">↑/↓</kbd> Browse</span>
            <span><kbd>Enter</kbd> {`to use ${active.modelName}`}</span>
            {(canFavorite || options.length > 0) && isMacPlatform() && <span>Safari: Option+Tab if Tab skips controls</span>}
          </div>}
          {phoneLayout && options.length > 0 && (
            <Button type="button" size="small" variant="accent" className="oc-model-picker-apply"
              onClick={() => { confirm(active.value, levelFor(active.value)); onClose(); }}>
              Use <span>{active.modelName}</span>
            </Button>
          )}
        </div>
        {!phoneLayout && effort}
      </div>
    );
  };

  // Re-render every second while a cooldown is running so the countdown
  // moves and the badge drops the moment it expires.
  const [, tick] = useReducer((n: number) => n + 1, 0);
  const cooldownEnd = Math.max(0, ...entries.map((e) => (e.cooldownUntil ? Date.parse(e.cooldownUntil) || 0 : 0)));
  useEffect(() => {
    if (!open || cooldownEnd <= Date.now()) return;
    const id = setInterval(() => {
      tick();
      if (Date.now() >= cooldownEnd) clearInterval(id);
    }, 1000);
    return () => clearInterval(id);
  }, [open, cooldownEnd]);

  // Render one model row. The check column + click/hover handling live in
  // CommandListPicker; this supplies the model-specific content + favorites.
  const renderRow = (e: ModelEntry) => (
    <>
      <div className="oc-cmd-item-content">
        <span className="oc-cmd-title">
          <ModelLabel model={e.value}>{e.modelName}</ModelLabel>
          <ModelBadges entry={e} rich={useRich} />
        </span>
        <span className="oc-cmd-meta">
          {e.providerName || e.provider || ''}
          {e.description && <> · {e.description}</>}
          {(multiPlatform || viewingFavorites) && e.platformName && <span className="oc-model-picker-badge oc-model-picker-badge--platform" data-testid="model-platform-badge"><PlatformLogo platform={e.platform} />{e.platformName}</span>}
        </span>
      </div>
      {onToggleFavorite && e.provider && (
        // The row shortcut is pointer-only. The footer exposes the same action
        // as a proper toggle button, outside the listbox.
        <span
          className={`oc-model-picker-fav${e.isFavorite ? ' oc-model-picker-fav--on' : ''}`}
          aria-hidden="true"
          title={e.isFavorite ? 'Unfavorite' : 'Favorite'}
          onMouseDown={(ev) => ev.preventDefault()}
          onClick={(ev) => {
            ev.stopPropagation();
            onToggleFavorite(e.provider, e.model, !e.isFavorite, e.platform || undefined);
          }}
        >
          <i className={e.isFavorite ? 'bi bi-star-fill' : 'bi bi-star'} />
        </span>
      )}
    </>
  );

  return (
    <CommandListPicker<ModelEntry>
      open={open}
      entries={accountStatus ? [] : context?.tabs ? entries : visibleEntries}
      tabs={activeTabs}
      status={accountStatus ?? context?.view?.status}
      fuseKeys={modelSearchKeys}
      pinned={isPinnedModel}
      // Section only when we have rich data (string fallback has no section
      // metadata, so a flat alphabetical list is the right default).
      sectionOf={useRich && !viewingFavorites ? modelSectionOf : undefined}
      sectionOrder={modelSectionOrder}
      renderRow={renderRow}
      placeholder={(total) => total > 0 ? `Select a model (${total} available)...` : 'Select a model...'}
      emptyMessage={viewingFavorites ? 'No matching favorites. Star a model to add it here.' : 'No models found'}
      isCurrent={(e) => e.isCurrent}
      preferCurrent
      initialQuery={initialQuery}
      phoneLayout={phoneLayout}
      verticalTabs
      footer={footer}
      dialogClassName={activeTabs ? 'oc-model-picker--rail' : undefined}
      armable={reasoning ? (model) => optionsFor(model).length > 0 : undefined}
      onSelect={(model) => confirm(model, levelFor(model))}
      onClose={onClose}
      onBack={onBack}
    />
  );
}
