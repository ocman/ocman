import type { ReactNode } from 'react';
import { Tabs, TabsContent, TabsList, TabsTrigger } from './Tabs';
import './PickerTabs.css';

export interface PickerTabsConfig {
  label: string;
  value: string;
  items: { value: string; label: ReactNode; disabled?: boolean }[];
  onChange: (value: string) => void;
}

/**
 * Tabs that filter a picker's list; the list itself is the tab content.
 * `vertical` puts the tabs in a labelled rail beside the list.
 */
export function PickerTabs({ tabs, onChange, vertical, railHint, children }: { tabs?: PickerTabsConfig; onChange?: () => void; vertical?: boolean; railHint?: ReactNode; children: ReactNode }) {
  if (!tabs) return <>{children}</>;
  const list = (
    <TabsList aria-label={tabs.label}>
      {tabs.items.map((tab) => <TabsTrigger key={tab.value} value={tab.value} disabled={tab.disabled}>{tab.label}</TabsTrigger>)}
    </TabsList>
  );
  return (
    <Tabs className={`oc-picker-tabs${vertical ? ' oc-picker-tabs--vertical' : ''}`} value={tabs.value}
      orientation={vertical ? 'vertical' : 'horizontal'} onValueChange={(value) => {
        onChange?.();
        tabs.onChange(value);
      }}>
      {vertical ? <div className="oc-picker-rail"><div className="oc-picker-rail-title" aria-hidden="true">{tabs.label}</div>{list}{railHint}</div> : list}
      <TabsContent value={tabs.value} tabIndex={vertical ? -1 : 0}>{children}</TabsContent>
    </Tabs>
  );
}
