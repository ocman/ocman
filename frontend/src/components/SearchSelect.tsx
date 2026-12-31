import { useEffect, useId, useLayoutEffect, useRef, useState, type AriaAttributes, type ReactNode } from 'react';
import { useClickOutside } from '../lib/useClickOutside';
import { fuzzyMatch } from '../lib/format';
import { Button } from './Control';
import { PickerTabs, type PickerTabsConfig } from './PickerTabs';
import './SearchSelect.css';

export interface SearchSelectOption {
  value: string;
  label: string;
  displayLabel?: ReactNode;
  icon?: ReactNode;
  // Header shown above the first option of each section while not searching.
  section?: string;
  disabled?: boolean;
}

interface SearchSelectProps extends Pick<AriaAttributes, 'aria-invalid' | 'aria-describedby'> {
  value: string;
  options: SearchSelectOption[];
  ariaLabel: string;
  placeholder: string;
  searchLabel: string;
  disabled?: boolean;
  autoFocus?: boolean;
  /** Keep the menu in the layout when an ancestor clips overflow. */
  inline?: boolean;
  /** Fit the menu to the viewport when the field is inside a scrolling popover. */
  floating?: boolean;
  className?: string;
  title?: string;
  onChange: (value: string) => void;
  // Custom ranking for a non-empty query; defaults to fuzzy label matching.
  search?: (query: string) => SearchSelectOption[];
  // Tabs inside the open menu; `inTab` keeps the active tab's options while
  // the closed field still shows a selection from any tab.
  tabs?: PickerTabsConfig;
  inTab?: (option: SearchSelectOption) => boolean;
  /** Extra state of the selection, shown on the closed field. */
  detail?: ReactNode;
  /** Controls for the selection, below the list of the open menu. */
  footer?: ReactNode;
  /** Keep the menu open after newly picking this value, so its footer can be used. */
  keepOpen?: (value: string) => boolean;
}

// ponytail: fixed render cap keeps huge catalogs (8k+ models) instant; virtualize if scrolling past it matters.
const MAX_VISIBLE = 200;

function watchAnchorVisibility(anchor: HTMLElement, panel: HTMLElement, close: () => void) {
  const dismiss = () => {
    if (panel.contains(document.activeElement)) {
      anchor.closest<HTMLElement>('[role="dialog"]')?.focus({ preventScroll: true });
    }
    close();
  };
  const observer = typeof IntersectionObserver === 'undefined' ? undefined : new IntersectionObserver(([entry]) => {
    if (!entry.isIntersecting) dismiss();
  });
  observer?.observe(anchor);
  return { dismiss, disconnect: () => observer?.disconnect() };
}

export function SearchSelect({
  value,
  options,
  ariaLabel,
  placeholder,
  searchLabel,
  disabled,
  autoFocus,
  inline = false,
  floating = false,
  className,
  title,
  onChange,
  search: searchOptions,
  tabs,
  inTab,
  detail,
  footer,
  keepOpen,
  'aria-invalid': invalid,
  'aria-describedby': describedBy,
}: SearchSelectProps) {
  const id = useId();
  const root = useRef<HTMLSpanElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const menu = useRef<HTMLSpanElement>(null);
  const [menuOpen, setOpen] = useState(false);
  // A control disabled while open (e.g. a busy lock) must not stay selectable.
  const open = menuOpen && !disabled;
  if (disabled && menuOpen) setOpen(false);
  const [query, setQuery] = useState('');
  const listed = !query.trim() ? options
    : searchOptions ? searchOptions(query)
    : options.filter((option) => fuzzyMatch(query, `${option.label} ${option.value}`));
  const visible = inTab ? listed.filter(inTab) : listed;
  const shown = visible.slice(0, MAX_VISIBLE);

  useClickOutside(root, open, () => setOpen(false));

  useLayoutEffect(() => {
    const anchor = root.current;
    const panel = menu.current;
    if (!open || floating || inline || !anchor || !panel) return;
    const position = () => {
      const viewport = window.visualViewport;
      const viewportLeft = viewport?.offsetLeft ?? 0;
      const viewportWidth = viewport?.width ?? window.innerWidth;
      const gutter = 8;
      const anchorLeft = anchor.getBoundingClientRect().left;
      // Pinch zoom narrows the visual viewport without changing vw, so cap before measuring.
      panel.style.setProperty('--search-select-cap', `${viewportWidth - 2 * gutter}px`);
      const menuWidth = panel.getBoundingClientRect().width;
      const left = Math.max(viewportLeft + gutter, Math.min(anchorLeft, viewportLeft + viewportWidth - gutter - menuWidth));
      panel.style.left = `${left - anchorLeft}px`;
    };
    let frame = 0;
    const schedulePosition = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        position();
      });
    };
    position();
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(schedulePosition);
    observer?.observe(panel);
    window.addEventListener('resize', position);
    window.visualViewport?.addEventListener('resize', position);
    window.visualViewport?.addEventListener('scroll', position);
    return () => {
      cancelAnimationFrame(frame);
      observer?.disconnect();
      window.removeEventListener('resize', position);
      window.visualViewport?.removeEventListener('resize', position);
      window.visualViewport?.removeEventListener('scroll', position);
    };
  }, [open, floating, inline]);

  useLayoutEffect(() => {
    const anchor = trigger.current;
    const panel = menu.current;
    if (!open || !floating || !anchor || !panel) return;
    const viewport = window.visualViewport;
    const { dismiss, disconnect } = watchAnchorVisibility(anchor, panel, () => setOpen(false));
    const position = () => {
      const { left, top, bottom, right, width } = anchor.getBoundingClientRect();
      const gutter = 8;
      const gap = 4;
      const viewportTop = viewport?.offsetTop ?? 0;
      const viewportLeft = viewport?.offsetLeft ?? 0;
      const viewportWidth = viewport?.width ?? window.innerWidth;
      const viewportBottom = viewportTop + (viewport?.height ?? window.innerHeight);
      if (width > 0 && (bottom <= viewportTop || top >= viewportBottom || right <= viewportLeft || left >= viewportLeft + viewportWidth)) {
        dismiss();
        return;
      }
      const menuWidth = Math.min(width, viewportWidth - 2 * gutter);
      const above = top - gap - viewportTop - gutter;
      const below = viewportBottom - gutter - bottom - gap;
      const flip = below < 320 && above > below;
      panel.style.width = `${menuWidth}px`;
      panel.style.left = `${Math.max(viewportLeft + gutter, Math.min(left, viewportLeft + viewportWidth - gutter - menuWidth))}px`;
      panel.style.top = flip ? 'auto' : `${bottom + gap}px`;
      panel.style.bottom = flip ? `${window.innerHeight - top + gap}px` : 'auto';
      panel.style.maxHeight = `${Math.max(0, flip ? above : below)}px`;
    };
    const followScroll = (event: Event) => {
      if (event.target instanceof Node && event.target.contains(anchor)) position();
    };
    position();
    window.addEventListener('scroll', followScroll, { capture: true, passive: true });
    window.addEventListener('resize', position);
    viewport?.addEventListener('resize', position);
    viewport?.addEventListener('scroll', position);
    return () => {
      disconnect();
      window.removeEventListener('scroll', followScroll, true);
      window.removeEventListener('resize', position);
      viewport?.removeEventListener('resize', position);
      viewport?.removeEventListener('scroll', position);
    };
  }, [open, floating]);

  useEffect(() => {
    if (!open) return;
    search.current?.focus({ preventScroll: floating });
  }, [open, floating]);

  const selected = options.find((option) => option.value === value);

  return (
    <span className={className ? `oc-search-select ${className}` : 'oc-search-select'} ref={root} onKeyDown={(event) => {
      if (event.key !== 'Escape' || !open) return;
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      trigger.current?.focus();
    }}>
      <Button
        ref={trigger}
        type="button"
        role="combobox"
        aria-label={ariaLabel}
        aria-invalid={invalid}
        aria-describedby={describedBy}
        title={title}
        aria-expanded={open}
        aria-controls={id}
        disabled={disabled}
        data-autofocus={autoFocus || undefined}
        onClick={() => {
          setQuery('');
          setOpen((current) => !current);
        }}
      >
        <span className="oc-search-select-label">{selected?.icon}<span className="oc-search-select-text">{selected?.displayLabel ?? selected?.label ?? (value || placeholder)}</span>{detail && <span className="oc-search-select-detail">{detail}</span>}</span>
        <i className="bi bi-chevron-down" aria-hidden="true" />
      </Button>
      {open && (
        <span ref={menu} data-floating={floating} className={inline ? 'oc-search-select-menu oc-search-select-menu--inline' : 'oc-search-select-menu'}>
          <PickerTabs tabs={tabs} selectOnOverflow={floating}>
            <input
              ref={search}
              className="oc-field oc-field--search"
              aria-label={searchLabel}
              placeholder={searchLabel}
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              onKeyDown={(event) => { if (event.key === 'Enter') event.preventDefault(); }}
            />
            <span id={id} role="listbox">
              {shown.map((option, index) => [
                !query.trim() && option.section && option.section !== shown[index - 1]?.section
                  && <span key={`h:${option.section}`} role="presentation" className="oc-search-select-header">{option.section}</span>,
                <button
                  type="button"
                  role="option"
                  aria-selected={option.value === value}
                  disabled={option.disabled}
                  key={option.value}
                  onClick={() => {
                    if (disabled || option.disabled) return;
                    onChange(option.value);
                    if (option.value !== value && keepOpen?.(option.value)) return;
                    setOpen(false);
                    if (inline || floating) trigger.current?.focus();
                  }}
                >
                  <span className="oc-search-select-label">{option.icon}{option.displayLabel ?? option.label}</span>
                </button>,
              ])}
              {visible.length === 0 && <small>No matches</small>}
              {visible.length > MAX_VISIBLE && <small>Type to search {visible.length - MAX_VISIBLE} more…</small>}
            </span>
          </PickerTabs>
          {footer && <div className="oc-search-select-footer">{footer}</div>}
        </span>
      )}
    </span>
  );
}
