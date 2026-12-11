import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { weightedSearch, type SearchKey } from '../../lib/weightedSearch';
import { Modal } from '../Modal';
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
  status?: ReactNode;
  /** Rendered below the list, inside the tab content, for the active entry. */
  footer?: (active: T | undefined) => ReactNode;
  /** Handles ArrowLeft (-1) / ArrowRight (1) from search; true when consumed. */
  onHorizontalKey?: (direction: 1 | -1, active: T | undefined) => boolean;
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
  initialQuery,
  onSelect,
  armable,
  onClose,
  onBack,
  tabs,
  verticalTabs,
  status,
  footer,
  onHorizontalKey,
}: CommandListPickerProps<T>) {
  // Parent remounts on open (conditional render), so useState picks up
  // initialQuery fresh each invocation without resurrecting stale state.
  const [query, setQuery] = useState(searchable ? (initialQuery ?? '') : '');
  // null starts on the first row, or on the current entry when the list
  // is not searchable or selection is two-step.
  const [selectedValue, setSelectedValue] = useState<string | null>(null);
  const startOnCurrent = !searchable || !!armable;
  // Value explicitly armed by a click or arrow key; null means the current
  // entry and '' means none (after a search or tab reset).
  const [armedValue, setArmedValue] = useState<string | null>(null);
  const resetSelection = () => {
    setSelectedValue('');
    setArmedValue('');
  };
  const listRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const hasTabs = !!tabs;
  useLayoutEffect(() => {
    // Adding the first Favorites tab replaces the focused list subtree.
    if (open && document.activeElement === document.body) searchRef.current?.focus();
  }, [open, hasTabs]);
  // The list is a listbox driven from the input (combobox +
  // aria-activedescendant): focus stays in the search field, which is
  // what the arrow keys already assume. Without an input the listbox
  // itself takes focus and hosts the same key handler.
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
      searchRef.current?.focus();
      return;
    }
    onSelect(value);
    onClose();
  };

  const onInputKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      onClose();
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
      // Text editing keeps the arrows; only an empty, unmodified search hands them over.
      if (!query && !(e.shiftKey || e.altKey || e.ctrlKey || e.metaKey)
        && onHorizontalKey?.(e.key === 'ArrowRight' ? 1 : -1, activeEntry)) e.preventDefault();
    } else if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && e.altKey && tabs) {
      e.preventDefault();
      const available = tabs.items.filter((tab) => !tab.disabled);
      if (available.length < 2) return;
      const current = available.findIndex((tab) => tab.value === tabs.value);
      const direction = e.key === 'ArrowDown' ? 1 : -1;
      const next = current < 0 ? (direction > 0 ? 0 : available.length - 1) : (current + direction + available.length) % available.length;
      resetSelection();
      tabs.onChange(available[next].value);
    } else if (e.key === 'ArrowDown') {
      e.preventDefault();
      moveTo(Math.min(effectiveIndex + 1, entryIndexes.length - 1));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      moveTo(Math.max(effectiveIndex - 1, 0));
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (activeEntry) {
        onSelect(activeEntry.value);
        onClose();
      }
    } else if (e.key === 'Backspace' && !query && onBack) {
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
              data-autofocus
              className="oc-cmd-input"
              type="text"
              role="combobox"
              aria-expanded="true"
              aria-autocomplete="list"
              aria-controls={listId}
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
        <kbd className="oc-cmd-kbd">ESC</kbd>
      </div>
      <div
        className="oc-cmd-results"
        id={listId}
        role="listbox"
        aria-label={placeholder(total)}
        ref={listRef}
        data-autofocus={searchable ? undefined : true}
        tabIndex={searchable ? undefined : 0}
        aria-activedescendant={!searchable && activeItemIndex >= 0 ? optionId(activeItemIndex) : undefined}
        onKeyDown={searchable ? undefined : onInputKeyDown}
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

  const picker = <PickerTabs tabs={tabs} vertical={verticalTabs} onChange={resetSelection}>{content}</PickerTabs>;
  return createPortal(
    <Modal
      label={placeholder(total)}
      onClose={onClose}
      backdropClassName="oc-cmd-backdrop"
      dialogClassName={`oc-cmd-palette oc-model-picker${dialogClassName ? ` ${dialogClassName}` : ''}`}
    >
      {picker}
    </Modal>,
    document.body,
  );
}
