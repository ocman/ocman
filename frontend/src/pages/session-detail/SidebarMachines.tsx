import { createPortal } from 'react-dom';
import { useLocation, useNavigate } from 'react-router-dom';
import { Button } from '../../components/Control';
import { InlineAlert } from '../../components/InlineAlert';
import { Modal } from '../../components/Modal';
import { ModalHeader } from '../../components/ModalHeader';
import { Tooltip } from '../../components/Tooltip';
import { formatExactDate, relativeTime } from '../../lib/format';
import { formatGigabytes, formatUptime, memoryPercent, useMachines, type Machine, type MachineStats } from '../../lib/machines';
import { useUiStore } from '../../lib/uiStore';
import { useActivityModal } from '../../lib/useActivityModal';
import './SidebarMachines.css';

/** Usage at or above this share is tinted so a busy machine stands out. */
export const HIGH_USAGE_PERCENT = 85;

function UsageBar({ kind, percent, label }: { kind: 'cpu' | 'memory'; percent: number; label: string }) {
  const value = Math.max(0, Math.min(100, percent));
  return (
    <span className={`sidebar-machine-usage sidebar-machine-usage--${kind}${value >= HIGH_USAGE_PERCENT ? ' high' : ''}`}>
      <span className="sidebar-machine-track" aria-hidden="true">
        <span className="sidebar-machine-fill" style={{ width: `${value}%` }} />
      </span>
      <span className="sidebar-machine-value">{label}</span>
    </span>
  );
}

function Detail({ label, value }: { label: string; value: string | undefined }) {
  if (!value) return null;
  return <><dt>{label}</dt><dd>{value}</dd></>;
}

function MachineCard({ machine, stats, showName = true }: { machine: Machine; stats?: MachineStats; showName?: boolean }) {
  const subtitle = stats && [stats.os, stats.uptimeSeconds ? `up ${formatUptime(stats.uptimeSeconds)}` : ''].filter(Boolean).join(' · ');
  return (
    <div className="sidebar-machine-card-body">
      {showName && <div className="sidebar-machine-card-title">
        <strong>{machine.name}</strong>
        {subtitle && <span>{subtitle}</span>}
      </div>}
      {!stats ? (
        <dl>
          <Detail label="Status" value={machine.online ? 'Usage unavailable' : 'Offline'} />
          <Detail label="Last seen" value={machine.lastSeen ? formatExactDate(machine.lastSeen) : undefined} />
        </dl>
      ) : (
        <>
          <dl>
            <Detail label="CPU" value={`${Math.round(stats.cpuPercent)}%${stats.cores ? ` of ${stats.cores} cores` : ''}`} />
            <Detail label="Load" value={stats.load?.map((value) => value.toFixed(2)).join(' · ')} />
          </dl>
          <dl>
            <Detail label="Memory" value={`${formatGigabytes(stats.memoryUsed, '')} / ${formatGigabytes(stats.memoryTotal, ' GB')} (${Math.round(memoryPercent(stats))}%)`} />
            <Detail label="Available" value={stats.memoryAvailable ? formatGigabytes(stats.memoryAvailable, ' GB') : undefined} />
            <Detail label="Swap" value={stats.swapTotal ? `${formatGigabytes(stats.swapUsed ?? 0, '')} / ${formatGigabytes(stats.swapTotal, ' GB')}` : undefined} />
          </dl>
          <dl>
            <Detail label="Updated" value={relativeTime(stats.timestamp)} />
          </dl>
        </>
      )}
    </div>
  );
}

function rowLabel(machine: Machine) {
  const { stats } = machine;
  if (!machine.online) return `${machine.name}: offline`;
  if (!stats) return `${machine.name}: usage unavailable`;
  return `${machine.name}: CPU ${Math.round(stats.cpuPercent)}%, memory ${formatGigabytes(stats.memoryUsed, '')} of ${formatGigabytes(stats.memoryTotal, ' GB')}`;
}

function MachineRow({ machine, onOpen }: { machine: Machine; onOpen: () => void }) {
  const { stats } = machine;
  return (
    <Tooltip side="right" contentClassName="sidebar-machine-card" content={<MachineCard machine={machine} stats={stats} />}>
      <Button type="button" variant="ghost" size="small" className={`sidebar-machine${machine.online ? '' : ' offline'}`}
        aria-label={rowLabel(machine)} aria-haspopup="dialog" onClick={(event) => {
          event.currentTarget.focus();
          onOpen();
        }}>
        <span className="sidebar-machine-name">{machine.name}</span>
        {stats ? (
          <>
            <UsageBar kind="cpu" percent={stats.cpuPercent} label={`${Math.round(stats.cpuPercent)}%`} />
            <UsageBar kind="memory" percent={memoryPercent(stats)} label={formatGigabytes(stats.memoryUsed)} />
          </>
        ) : (
          <>
            <span className="sidebar-machine-status">{machine.online ? 'unavailable' : 'offline'}</span>
            <span className="sidebar-machine-value">{machine.lastSeen ? relativeTime(machine.lastSeen) : ''}</span>
          </>
        )}
      </Button>
    </Tooltip>
  );
}

export function SidebarMachines({ visible = true }: { visible?: boolean }) {
  const { setTab } = useActivityModal();
  return <>
    <MachineRows visible={visible} openResources={(owner) => setTab('resources', owner)} />
    <Button variant="ghost" size="small" className="sidebar-machines-more" aria-haspopup="dialog"
      onClick={(event) => { event.currentTarget.focus(); setTab('tasks'); }}>
      Background tasks
    </Button>
  </>;
}

function MachineRows({ visible, openResources }: { visible: boolean; openResources: (owner: string) => void }) {
  const { data, isError, isFetching, refetch } = useMachines(visible);
  const showOffline = useUiStore((s) => s.showOfflineMachines);
  const toggleOffline = useUiStore((s) => s.toggleOfflineMachines);
  const { pathname, search, hash, state } = useLocation();
  const navigate = useNavigate();
  const unavailableMachine = (state as { unavailableMachine?: Machine } | null)?.unavailableMachine;
  const closeDetails = () => void navigate(-1);
  const retry = () => { void refetch(); };
  if (!data) {
    return isError ? (
      <section className="sidebar-machines" aria-label="Machines" data-testid="sidebar-machines">
        <InlineAlert compact onRetry={retry} retrying={isFetching}>Machine usage unavailable</InlineAlert>
      </section>
    ) : null;
  }
  if (!data.length) return null;
  const offline = data.filter((machine) => !machine.online).length;
  const rows = showOffline ? data : data.filter((machine) => machine.online);
  const openMachine = (machine: Machine) => {
    const owner = machine.local ? 'local' : machine.remoteId;
    // An offline configuration can share the instance ID of a different, live machine.
    if (machine.online && owner) openResources(owner);
    else void navigate({ pathname, search, hash }, {
      state: { ...state, unavailableMachine: machine }, preventScrollReset: true,
    });
  };
  return (
    <section className="sidebar-machines" aria-label="Machines" data-testid="sidebar-machines">
      {isError && (
        <InlineAlert compact tone="warning" onRetry={retry} retrying={isFetching}>Machine usage may be out of date</InlineAlert>
      )}
      {rows.map((machine) => (
        <MachineRow key={machine.key} machine={machine} onOpen={() => openMachine(machine)} />
      ))}
      {offline > 0 && (
        <Button type="button" variant="ghost" size="small" className="sidebar-machines-more"
          aria-expanded={showOffline} onClick={toggleOffline}>
          {showOffline ? 'Hide offline' : `+${offline} offline`}
        </Button>
      )}
      {visible && unavailableMachine && createPortal(<Modal label={unavailableMachine.name} onClose={closeDetails}>
        <ModalHeader title={unavailableMachine.name} onClose={closeDetails} closeLabel="Close machine details" />
        <MachineCard machine={unavailableMachine} showName={false} />
      </Modal>, document.body)}
    </section>
  );
}
