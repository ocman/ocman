import { useState } from 'react';
import { api } from '../../lib/api';
import type { Project } from '../../lib/api';
import { checkoutKey } from '../../lib/projectIdentity';
import { Modal } from '../../components/Modal';
import { ModalHeader } from '../../components/ModalHeader';
import { ModalFooter } from '../../components/ModalFooter';
import { Button } from '../../components/Control';
import { ProjectScopePicker } from '../../components/ProjectScopePicker';
import { InlineAlert } from '../../components/InlineAlert';

export function MergeProjectModal({ source, projects, onClose, onMerged }: {
  source: Project;
  projects: Project[];
  onClose: () => void;
  onMerged: () => void;
}) {
  const [selected, setSelected] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const targets = projects.filter(p => checkoutKey(p.directory, p.remoteId) !== checkoutKey(source.directory, source.remoteId));
  const target = targets.find(p => checkoutKey(p.directory, p.remoteId) === selected);

  async function merge() {
    if (!target || busy) return;
    setBusy(true);
    setError('');
    try {
      await api.mergeProjects({ directory: source.directory, remoteId: source.remoteId },
        { directory: target.directory, remoteId: target.remoteId });
      onMerged();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to merge projects');
      setBusy(false);
    }
  }

  return (
    <Modal label="Merge project" onClose={onClose} canClose={!busy}>
      <ModalHeader title="Merge project" closeLabel="Close merge dialog" onClose={onClose} canClose={!busy}
        description={<>Group sessions from {source.directory} under the target project. Sessions stay on their original machines and keep their working directories.</>} />
      <ProjectScopePicker onlyProjects showLabel showFullPath inline disabled={busy}
        label="Target project" placeholder="Select a project" value={selected} onChange={setSelected}
        projects={targets.map(p => ({
          directory: p.directory,
          key: checkoutKey(p.directory, p.remoteId),
          remoteName: p.remoteName || (p.remoteId !== 'local' ? p.remoteId : undefined),
        }))} />
      {targets.length === 0 && <p>No other projects available.</p>}
      {error && <InlineAlert>{error}</InlineAlert>}
      <ModalFooter label="Merge project actions">
        <Button onClick={onClose} disabled={busy}>Cancel</Button>
        <Button variant="accent" disabled={!target || busy} aria-busy={busy} onClick={() => void merge()}>
          {busy ? 'Merging...' : 'Merge'}
        </Button>
      </ModalFooter>
    </Modal>
  );
}
