import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { SelectField } from './Control';
import { Tabs, TabsContent, TabsList, TabsTrigger } from './Tabs';
import './PickerTabs.css';

export interface PickerTabsConfig {
  label: string;
  value: string;
  items: { value: string; label: ReactNode; selectLabel?: string; disabled?: boolean }[];
  onChange: (value: string) => void;
}

/**
 * Tabs that filter a picker's list; the list itself is the tab content.
 * `vertical` puts the tabs in a labelled rail beside the list.
 * `selectOnOverflow` falls back to a native select if horizontal tabs won't fit.
 * `useSelect` always shows the native select.
 */
export function PickerTabs({ tabs, onChange, vertical, selectOnOverflow, useSelect, railHint, children }: { tabs?: PickerTabsConfig; onChange?: () => void; vertical?: boolean; selectOnOverflow?: boolean; useSelect?: boolean; railHint?: ReactNode; children: ReactNode }) {
  const strip = useRef<HTMLDivElement>(null);
  const picker = useRef<HTMLDivElement>(null);
  const transferFocus = useRef(false);
  const [overflow, setOverflow] = useState(false);
  const adaptive = selectOnOverflow && !vertical && !useSelect;
  const compact = useSelect || (adaptive && overflow);
  const items = tabs?.items;
  useLayoutEffect(() => {
    const list = strip.current;
    if (!adaptive || !list) return;
    const measure = () => {
      const next = list.scrollWidth > list.clientWidth;
      if (next === compact) return;
      const focused = document.activeElement;
      transferFocus.current = list.contains(focused) || focused === picker.current?.querySelector(':scope > select');
      setOverflow(next);
    };
    let frame = 0;
    const scheduleMeasure = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        measure();
      });
    };
    const observer = new ResizeObserver(scheduleMeasure);
    observer.observe(list);
    for (const tab of list.children) observer.observe(tab);
    measure();
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
    };
  }, [adaptive, compact, items]);

  useLayoutEffect(() => {
    if (!transferFocus.current) return;
    transferFocus.current = false;
    picker.current?.querySelector<HTMLElement>(compact ? ':scope > select' : '[role="tab"][aria-selected="true"]')?.focus({ preventScroll: true });
  }, [compact]);

  if (!tabs) return <>{children}</>;
  const change = (value: string) => {
    onChange?.();
    tabs.onChange(value);
  };
  const list = (
    <TabsList ref={strip} aria-label={tabs.label} aria-hidden={compact || undefined}>
      {tabs.items.map((tab) => <TabsTrigger key={tab.value} value={tab.value} disabled={tab.disabled}>{tab.label}</TabsTrigger>)}
    </TabsList>
  );
  return (
    <Tabs ref={picker} className={`oc-picker-tabs${vertical ? ' oc-picker-tabs--vertical' : ''}`} value={tabs.value}
      orientation={vertical ? 'vertical' : 'horizontal'} onValueChange={change}
      data-adaptive={adaptive} data-compact={compact}>
      {!useSelect && (vertical ? <div className="oc-picker-rail"><div className="oc-picker-rail-title" aria-hidden="true">{tabs.label}</div>{list}{railHint}</div> : list)}
      {compact && <SelectField className="oc-picker-platform-select" aria-label={tabs.label} value={tabs.value} onChange={(event) => change(event.currentTarget.value)}>
        {tabs.items.map(({ value, label, selectLabel, disabled }) => <option key={value} value={value} disabled={disabled}>
          {selectLabel ?? (typeof label === 'string' ? label : value)}
        </option>)}
      </SelectField>}
      <TabsContent value={tabs.value} tabIndex={vertical || compact ? -1 : 0}
        {...(compact ? { role: undefined, 'aria-labelledby': undefined } : {})}>{children}</TabsContent>
    </Tabs>
  );
}
