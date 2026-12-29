import { CommandListPicker } from './assistant/CommandListPicker';
import type { ModeEntry } from './PermissionModeLock';

export default function PermissionModePicker({ entries, sectioned, isCurrent, onSelect, onClose }: {
  entries: ModeEntry[]; sectioned?: boolean; isCurrent: (m: ModeEntry) => boolean;
  onSelect: (id: string) => void; onClose: () => void;
}) {
  return (
    <CommandListPicker
      open
      entries={entries}
      sectionOf={sectioned ? (m) => m.section ?? (m.id.startsWith('native-') ? 'Platform modes' : 'Ocman modes') : undefined}
      fuseKeys={[{ name: 'label', weight: 1 }, { name: 'description', weight: 0.5 }]}
      renderRow={(m) => (
        <>
          <span className={`oc-permission-mode-icon oc-permission-mode-${m.id}`} aria-hidden="true"><i className={`bi ${m.iconClass}`} /></span>
          <span className="oc-permission-mode-copy">
            <span className="oc-cmd-title">{m.label}</span>
            <span className="oc-cmd-meta">{m.description}</span>
          </span>
        </>
      )}
      placeholder={() => 'Permission mode...'}
      emptyMessage="No permission modes"
      isCurrent={isCurrent}
      onSelect={onSelect}
      onClose={onClose}
    />
  );
}
