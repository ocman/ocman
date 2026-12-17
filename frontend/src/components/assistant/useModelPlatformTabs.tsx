import { useState } from 'react';
import type { PickerTabsConfig } from '../PickerTabs';
import { PlatformLogo } from '../PlatformBadge';
import type { ModelEntry } from './modelEntries';
import { refPlatformOrDefault } from '../../lib/modelRef';

const platformOf = (entry: ModelEntry) => refPlatformOrDefault(entry.platform);

/**
 * Platform tabs over model entries: "All" plus one tab per platform, shown
 * only when the entries span platforms. A tab whose platform disappears
 * falls back to All.
 */
export function useModelPlatformTabs(entries: ModelEntry[], facet?: PickerTabsConfig['items'][number] & { matches: (entry: ModelEntry) => boolean }): { tabs?: PickerTabsConfig; visibleEntries: ModelEntry[]; inTab: (entry: ModelEntry) => boolean } {
  const [platform, setPlatform] = useState('all');
  const names = new Map<string, string>();
  for (const entry of entries) {
    const id = platformOf(entry);
    if (!names.get(id)) names.set(id, entry.platformName);
  }
  const platforms = Array.from(names, ([value, name]) => {
    const label = name || value;
    return { value, selectLabel: label, label: <><PlatformLogo platform={value} /><span title={label}>{label}</span></> };
  });
  const showFacet = facet && (platform === facet.value || entries.some(facet.matches));
  const items = [
    ...(showFacet ? [facet] : []),
    { value: 'all', selectLabel: 'All platforms', label: <><i className="bi bi-grid oc-picker-tab-icon" aria-hidden="true" /><span>All</span></> },
    ...(platforms.length > 1 ? platforms : []),
  ];
  const active = items.some((tab) => tab.value === platform) ? platform : 'all';
  const inTab = (entry: ModelEntry) => active === facet?.value ? facet.matches(entry) : active === 'all' || platformOf(entry) === active;
  return {
    tabs: items.length > 1 ? { label: 'Model platforms', value: active, items, onChange: setPlatform } : undefined,
    visibleEntries: active === 'all' ? entries : entries.filter(inTab),
    inTab,
  };
}
