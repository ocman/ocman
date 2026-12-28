import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { isMacPlatform } from '../../lib/shortcuts';
import { weightedSearch, type SearchKey } from '../../lib/weightedSearch';
import { Modal } from '../Modal';
import { IconButton } from '../IconButton';
import { PickerTabs, type PickerTabsConfig } from '../PickerTabs';
import '../CommandPalette.css';
import './ModelPicker.css';

// Every picker entry must expose a stable `value` (what gets passed to
// onSelect) plus whatever extra fields the concrete picker renders.
export interface PickerEntryBase {
  value: string;
}

// Flat list model: a section header or a selectable entry. Flat so
// keyboard navigation tracks a single index and headers are skipped.
type PickerItem<T> =
  | { kind: 'header'; label: string; key: string }
  | { kind: 'entry'; entry: T; key: string };

// groupIntoItems flattens entries into a header+row list. When
  // showSections is false (i.e. under search) headers are dropped. When
  // showSections is true, entries are partitioned by
// sectionOf following sectionOrder; entries are emitted in input order
// within each section.
function groupIntoItems<T extends PickerEntryBase>(
  entries: T[],
  showSections: boolean,
  sectionOf: ((e: T) => string) | undefined,
  sectionOrder: string[] | undefined,
): PickerItem<T>[] {
  if (entries.length === 0) return [];
  const items: PickerItem<T>[] = [];

  if (!showSections || !sectionOf) {
    for (const e of entries) items.push({ kind: 'entry', entry: e, key: e.value });
    return items;
  }

  // Partition by section. When sectionOrder is given, emit sections in
  // that order; otherwise emit in first-seen order (matches the model
  // picker, whose entries arrive pre-sorted by section).
  if (sectionOrder && sectionOrder.length > 0) {
    const bySection: Record<string, T[]> = {};
    for (const e of entries) {
      const s = sectionOf(e);
      (bySection[s] ||= []).push(e);
    }
    for (const s of sectionOrder) {
      const list = bySection[s];
      if (!list || list.length === 0) continue;
      items.push({ kind: 'header', label: s, key: `h:${s}` });
      for (const e of list) items.push({ kind: 'entry', entry: e, key: e.value });
    }
    return items;
  }

  let currentSection = '';
  for (const e of entries) {
    const section = sectionOf(e);
    if (section !== currentSection) {
      currentSection = section;
      items.push({ kind: 'header', label: section, key: `h:${section}` });
    }
    items.push({ kind: 'entry', entry: e, key: e.value });
  }
  return items;
}

export interface CommandListPickerProps<T extends PickerEntryBase> {
  open: boolean;
  /** Pre-built, pre-sorted entries to display. */
  entries: T[];
  /** Fields included in fuzzy matching. Unused when `searchable` is false. */
  fuseKeys?: SearchKey<T>[];
  /** Entries that outrank every other search match (favorites, defaults). */
  pinned?: (e: T) => boolean;
  /**
   * False renders a static title instead of the search input and hosts the
   * keyboard model on the listbox itself; the initially highlighted row is
   * the current entry. Default true.
   */
  searchable?: boolean;
  /** Extra class on the dialog (e.g. to narrow it). */
  dialogClassName?: string;
  /**
   * When provided AND there's no active query, entries are grouped into
   * sections by this function. Omit to always render a flat list.
   */
  sectionOf?: (e: T) => string;
  /** Optional explicit section ordering (otherwise first-seen order). */
  sectionOrder?: string[];
  /** Renders the inner content of one entry row (after the check column). */
  renderRow: (entry: T) => ReactNode;
  placeholder: (total: number) => string;
  emptyMessage: string;
  /** True when an entry should show the current-selection check mark. */
  isCurrent: (e: T) => boolean;
  preferCurrent?: boolean;
  initialQuery?: string;
  onSelect: (value: string) => void;
  /**
   * Two-step selection. The active row starts on the current entry and moves
   * with the keyboard and clicks, not hover. Clicking an armable row arms it
   * (and makes it active); clicking the armed row selects it. A row that is
   * only highlighted by a search or tab reset is not armed. Enter selects
   * the active row.
   */
  armable?: (value: string) => boolean;
  onClose: () => void;
  /** Backspace-on-empty handler (model picker uses it to step back). */
  onBack?: () => void;
  tabs?: PickerTabsConfig;
  /** Shows the tabs as a rail beside the list instead of above it. */
  verticalTabs?: boolean;
  phoneLayout?: boolean;
  status?: ReactNode;
  /** Rendered below the list, inside the tab content, for the active entry. */
  footer?: (active: T | undefined) => ReactNode;
}

/**
 * CommandListPicker is the shared command-palette dropdown behind
 * ModelPicker and AgentPicker: a fuzzy-filtered, keyboard-navigable list
 * rendered in a portal over a backdrop. Concrete pickers supply the
 * entries, search fields, sectioning, and per-row rendering; everything
 * else (query state, autofocus, extended search, header-skipping
 * keyboard nav, Escape/Backspace handling, the portal shell) lives here.
 */
export function CommandListPicker<T extends PickerEntryBase>({
  open,
  entries,
  fuseKeys,
  pinned,
  searchable = true,
  dialogClassName,
  sectionOf,
  sectionOrder,
  renderRow,
  placeholder,
  emptyMessage,
  isCurrent,
  preferCurrent = !searchable,
  initialQuery,
  onSelect,
  armable,
  onClose,
  onBack,
  tabs,
  verticalTabs,
  phoneLayout,
  status,
  footer,
}: CommandListPickerProps<T>) {
  // Parent remounts on open (conditional render), so useState picks up
  // initialQuery fresh each invocation without resurrecting stale state.
  const [query, setQuery] = useState(searchable ? (initialQuery ?? '') : '');
  // null uses the default highlight for the current query.
  const [selectedValue, setSelectedValue] = useState<string | null>(null);
  const startOnCurrent = preferCurrent && !query.trim();
  // Value explicitly armed by a click or arrow key; null means the current
  // entry and '' means none (after a search or tab reset).
  const [armedValue, setArmedValue] = useState<string | null>(null);
  const resetSelection = () => {
    setSelectedValue(null);
    setArmedValue('');
  };
  const listRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const focusTarget = phoneLayout || !searchable ? listRef : searchRef;
  const listHandlesKeys = phoneLayout || !searchable;
  const availableTabs = tabs?.items.filter((tab) => !tab.disabled) ?? [];
  const canSwitchTabs = availableTabs.length > 1;
  useLayoutEffect(() => {
    // Favoriting can add/remove the tab rail or remove a focused footer action.
    if (open && document.activeElement === document.body) focusTarget.current?.focus();
  });
  // The desktop search drives the list through aria-activedescendant.
  // On phones and in non-searching pickers, the list can take focus
  // directly and host the same keyboard navigation.
  const listId = useId();
  const optionId = (index: number) => `${listId}-option-${index}`;

  // Normalize whitespace and short-circuit empty queries.
  const extendedQuery = query.trim().split(/\s+/).filter(Boolean).join(' ');

  const filteredEntries = extendedQuery ? weightedSearch(entries, extendedQuery, fuseKeys ?? ['value'], pinned).slice(0, 200) : entries;

  // Section only when not searching; on search show a flat filtered list.
  const items = groupIntoItems(filteredEntries, !query.trim(), sectionOf, sectionOrder);

  // Precompute selectable (entry) indexes so arrow keys skip headers.
  const entryIndexes = items.reduce<number[]>((acc, it, i) => {
    if (it.kind === 'entry') acc.push(i);
    return acc;
  }, []);

  // Keep the active model stable when independently loaded rows arrive.
  const currentIndex = startOnCurrent ? entryIndexes.findIndex((i) => {
    const item = items[i];
    return item.kind === 'entry' && isCurrent(item.entry);
  }) : -1;
  const effectiveIndex = Math.max(0, selectedValue === null ? currentIndex : entryIndexes.findIndex(i => items[i].key === selectedValue));
  const activeItemIndex = entryIndexes[effectiveIndex] ?? -1;
  const activeItem = items[activeItemIndex];
  const activeEntry = activeItem?.kind === 'entry' ? activeItem.entry : undefined;
  const currentItem = items[entryIndexes[currentIndex] ?? -1];
  const armed = armedValue ?? (currentItem?.kind === 'entry' ? currentItem.entry.value : undefined);
  const moveTo = (index: number) => {
    const item = items[entryIndexes[index] ?? -1];
    if (item?.kind !== 'entry') return;
    setSelectedValue(item.entry.value);
    if (armable) setArmedValue(item.entry.value);
  };

  useEffect(() => {
    if (!listRef.current || activeItemIndex < 0) return;
    const item = listRef.current.children[activeItemIndex] as HTMLElement | undefined;
    item?.scrollIntoView({ block: 'nearest' });
  }, [activeItemIndex]);

  // `index` is the entry's position in entryIndexes.
  const pick = (value: string, index: number) => {
    if (armable?.(value) && (value !== armed || index !== effectiveIndex)) {
      moveTo(index);
      focusTarget.current?.focus({ preventScroll: true });
      return;
    }
    onSelect(value);
    onClose();
  };

  const onInputKeyDown = (e: React.KeyboardEvent) => {
    if (e.nativeEvent.isComposing) {
      if (e.key === 'Escape') e.stopPropagation();
      return;
    }
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      if (e.shiftKey || e.ctrlKey || e.metaKey) return;
      const direction = e.key === 'ArrowDown' ? 1 : -1;
      if (!e.altKey) {
        e.preventDefault();
        moveTo(Math.max(0, Math.min(effectiveIndex + direction, entryIndexes.length - 1)));
        return;
      }
      if (!tabs || !canSwitchTabs) return;
      e.preventDefault();
      const current = availableTabs.findIndex((tab) => tab.value === tabs.value);
      const next = current < 0 ? (direction > 0 ? 0 : availableTabs.length - 1) : (current + direction + availableTabs.length) % availableTabs.length;
      resetSelection();
      tabs.onChange(availableTabs[next].value);
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (activeEntry) {
        onSelect(activeEntry.value);
        onClose();
      }
    } else if (e.key === 'Backspace' && !query && onBack && !(e.altKey || e.ctrlKey || e.metaKey || e.shiftKey)) {
      e.preventDefault();
      onBack();
    }
  };

  if (!open) return null;

  const total = entries.length;

  const content = (
    <>
      <div className="oc-cmd-input-wrap">
        {searchable ? (
          <>
            <i className="bi bi-search oc-cmd-search-icon" />
            <input
              ref={searchRef}
              data-autofocus={phoneLayout ? undefined : true}
              className="oc-cmd-input"
              type="text"
              role="combobox"
              aria-label={placeholder(total)}
              aria-expanded="true"
              aria-autocomplete="list"
              aria-controls={listId}
              aria-keyshortcuts={canSwitchTabs ? 'Alt+ArrowUp Alt+ArrowDown' : undefined}
              aria-activedescendant={activeItemIndex >= 0 ? optionId(activeItemIndex) : undefined}
              placeholder={placeholder(total)}
              value={query}
              onChange={(e) => { setQuery(e.target.value); resetSelection(); }}
              onKeyDown={onInputKeyDown}
            />
          </>
        ) : (
          <span className="oc-model-picker-title">{placeholder(total)}</span>
        )}
        {phoneLayout
          ? <IconButton label="Close model picker" icon="bi-x-lg" variant="ghost" onClick={onClose} />
          : <kbd className="oc-cmd-kbd">ESC</kbd>}
      </div>
      <div
        className="oc-cmd-results"
        id={listId}
        role="listbox"
        aria-label={placeholder(total)}
        ref={listRef}
        data-autofocus={listHandlesKeys ? true : undefined}
        tabIndex={listHandlesKeys ? 0 : undefined}
        aria-activedescendant={listHandlesKeys && activeItemIndex >= 0 ? optionId(activeItemIndex) : undefined}
        aria-keyshortcuts={phoneLayout && canSwitchTabs ? 'Alt+ArrowUp Alt+ArrowDown' : undefined}
        onKeyDown={listHandlesKeys ? onInputKeyDown : undefined}
      >
        {status}
        {!status && filteredEntries.length === 0 && (
          <div className="oc-cmd-empty" role="presentation">{emptyMessage}</div>
        )}
        {items.map((it, i) => {
          if (it.kind === 'header') {
            return <div key={it.key} className="oc-model-picker-header" role="presentation">{it.label}</div>;
          }
          const e = it.entry;
          return (
            <div
              key={it.key}
              id={optionId(i)}
              role="option"
              aria-selected={i === activeItemIndex}
              data-armed={armable && i === activeItemIndex ? 'true' : undefined}
              className={`oc-cmd-item oc-model-picker-row${i === activeItemIndex ? ' oc-cmd-item--selected' : ''}`}
              onClick={() => pick(e.value, entryIndexes.indexOf(i))}
              onMouseEnter={armable ? undefined : () => {
                setSelectedValue(e.value);
              }}
            >
              <span
                className="oc-model-picker-check"
                aria-hidden="true"
                data-active={isCurrent(e) ? 'true' : 'false'}
              >
                {isCurrent(e) ? <i className="bi bi-check2" /> : null}
              </span>
              {renderRow(e)}
            </div>
          );
        })}
      </div>
      {footer?.(activeEntry)}
    </>
  );

  const railHint = !phoneLayout && searchable && canSwitchTabs && (
    <span className="oc-picker-rail-hint"><kbd>{isMacPlatform() ? '⌥' : 'Alt+'}↑/↓</kbd> Switch tabs</span>
  );
  const picker = <PickerTabs tabs={tabs} vertical={verticalTabs && !phoneLayout} useSelect={phoneLayout}
    railHint={railHint} onChange={resetSelection}>{content}</PickerTabs>;
  return createPortal(
    <Modal
      label={placeholder(total)}
      onClose={onClose}
      fitVisualViewport={phoneLayout}
      backdropClassName={phoneLayout ? 'oc-cmd-backdrop oc-model-picker-phone-backdrop' : 'oc-cmd-backdrop'}
      dialogClassName={`oc-cmd-palette oc-model-picker${dialogClassName ? ` ${dialogClassName}` : ''}`}
    >
      {picker}
    </Modal>,
    document.body,
  );
}
