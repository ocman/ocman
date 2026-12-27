import type { PrepareSessionResponse, SessionModelEntry } from '../../lib/api';
import { availabilityUnknown } from '../../lib/modelCatalogCache';
import type { CachedProjectSettings, ProjectDefaults } from '../../lib/projectSettingsCache';
import { formatModelRef } from '../../lib/sessionStatus';
import { basePlatform, qualifyModelRef, splitModelRef } from '../../lib/modelRef';

export type DraftCatalog = PrepareSessionResponse & { defaults?: ProjectDefaults };

const modelRef = (entry: SessionModelEntry) => qualifyModelRef(entry.platform, formatModelRef(entry.provider, entry.model));
const defaultEligible = (entry: SessionModelEntry) => entry.isAvailable !== false && entry.isDefaultEligible !== false;

function eligibleDefault(catalog: DraftCatalog | undefined, model: string | undefined): string {
  const entry = catalog?.models.models.find((entry) => modelRef(entry) === model);
  return model && (!entry || defaultEligible(entry)) ? model : '';
}

function matchesRemembered(catalog: DraftCatalog | undefined, entry: SessionModelEntry, remembered: string): boolean {
  const { platform: account, model } = splitModelRef(remembered);
  const ref = modelRef(entry);
  if (!account.startsWith('cnx_')) return ref === remembered;
  // Named catalogs report native model refs, but only their exact prepared
  // account can restore a pick saved under a connection ID.
  if (!catalog || account !== basePlatform(catalog.platform)) return false;
  const entryRef = splitModelRef(ref);
  return entryRef.model === model && (!entryRef.platform.startsWith('cnx_') || entryRef.platform === account);
}

export function draftDefaultModel(catalog: DraftCatalog | undefined, remembered: string | undefined): string {
  const models = catalog?.models.models.filter(defaultEligible) ?? [];
  const providerDefault = models.find((entry) => entry.isProviderDefault);
  return eligibleDefault(catalog, catalog?.projectDefaultModel)
    || (remembered && models.some((entry) => matchesRemembered(catalog, entry, remembered)) ? remembered : '')
    || eligibleDefault(catalog, catalog?.defaultModel)
    || (providerDefault ? modelRef(providerDefault) : '');
}

/** The project's reasoning level, which applies only to its default model, and only when the prepared model advertises it. */
export function draftDefaultReasoning(catalog: DraftCatalog | undefined, model: string): string {
  const { model: defaultModel, reasoning } = catalog?.defaults ?? {};
  if (!reasoning || model !== defaultModel) return '';
  const entry = catalog?.models.models.find((candidate) => matchesRemembered(catalog, candidate, model));
  return entry?.reasoning?.includes(reasoning) ? reasoning : '';
}

export function prepareDraftCatalog(result: PrepareSessionResponse, settings: CachedProjectSettings): DraftCatalog {
  // Catalogs can contain aliases rather than every supported custom model.
  // Only implicit defaults need this provider check; explicit picks stay intact.
  const compatibleModel = (model: string | undefined) => {
    if (!model) return '';
    const ref = splitModelRef(model);
    const own = ref.platform === basePlatform(result.platform) ? qualifyModelRef(result.models.models[0]?.platform, ref.model) : model;
    return eligibleDefault(result, own) && result.models.models.some((entry) =>
      own.startsWith(qualifyModelRef(entry.platform, `${entry.provider}/`)) && entry.isAvailable !== false) ? model : '';
  };
  const compatibleAgent = (name: string | undefined) => name && result.agents.some((agent) =>
    agent.name === name && agent.mode !== 'subagent') ? name : '';
  return {
    ...result,
    defaultAgent: compatibleAgent(settings.defaultAgent) || result.defaultAgent || '',
    defaults: settings.defaults,
    projectDefaultModel: compatibleModel(settings.defaults?.model) || compatibleModel(result.projectDefaultModel),
    models: { ...result.models, models: result.models.hasProviders ? result.models.models : availabilityUnknown(result.models.models) },
  };
}
