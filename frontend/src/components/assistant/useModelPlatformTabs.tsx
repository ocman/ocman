import { useState } from 'react';
import type { PickerTabsConfig } from '../PickerTabs';
import { PlatformLogo } from '../PlatformBadge';
import type { ModelEntry } from './modelEntries';
import { refPlatformOrDefault } from '../../lib/modelRef';

const platformOf = (entry: ModelEntry) => refPlatformOrDefault(entry.platform);

export const favoritesTab = { value: 'favorites', label: <><i className="bi bi-star oc-picker-tab-icon" aria-hidden="true" /><span>Favorites</span></> };

/**
 * Platform tabs over model entries: "All" plus one tab per platform, shown
 * only when the entries span platforms. A tab whose platform disappears
 * falls back to All.
 */
export function useModelPlatformTabs(entries: ModelEntry[], withFavorites = false): { tabs?: PickerTabsConfig; visibleEntries: ModelEntry[]; inTab: (entry: ModelEntry) => boolean } {
  const [platform, setPlatform] = useState('all');
  const names = new Map<string, string>();
  for (const entry of entries) {
    const id = platformOf(entry);
    if (!names.get(id)) names.set(id, entry.platformName);
  }
  const platforms = Array.from(names, ([value, label]) => ({ value, label: <><PlatformLogo platform={value} /><span title={label || value}>{label || value}</span></> }));
  const showFavorites = withFavorites && (platform === favoritesTab.value || entries.some((entry) => entry.isFavorite));
  const items = [
    ...(showFavorites ? [favoritesTab] : []),
    { value: 'all', label: <><i className="bi bi-grid oc-picker-tab-icon" aria-hidden="true" /><span>All</span></> },
    ...(platforms.length > 1 ? platforms : []),
  ];
  const active = items.some((tab) => tab.value === platform) ? platform : 'all';
  const inTab = (entry: ModelEntry) => active === favoritesTab.value ? entry.isFavorite : active === 'all' || platformOf(entry) === active;
  return {
    tabs: items.length > 1 ? { label: 'Model platforms', value: active, items, onChange: setPlatform } : undefined,
    visibleEntries: active === 'all' ? entries : entries.filter(inTab),
    inTab,
  };
}
