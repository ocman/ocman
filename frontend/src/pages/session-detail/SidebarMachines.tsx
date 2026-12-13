import { useId, useRef } from 'react';
import { Button } from '../../components/Control';
import { InlineAlert } from '../../components/InlineAlert';
import { Tooltip } from '../../components/Tooltip';
import { formatExactDate, relativeTime } from '../../lib/format';
import { formatGigabytes, formatUptime, memoryPercent, useMachines, type Machine, type MachineStats } from '../../lib/machines';
import { useUiStore } from '../../lib/uiStore';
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

function MachineCard({ machine, stats }: { machine: Machine; stats?: MachineStats }) {
  const subtitle = stats && [stats.os, stats.uptimeSeconds ? `up ${formatUptime(stats.uptimeSeconds)}` : ''].filter(Boolean).join(' · ');
  return (
    <div className="sidebar-machine-card-body">
      <div className="sidebar-machine-card-title">
        <strong>{machine.name}</strong>
        {subtitle && <span>{subtitle}</span>}
      </div>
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
            <Detail label="ocman" value={stats.managed && `${Math.round(stats.managed.cpuPercent)}% of total · ${stats.managed.processes} processes`} />
          </dl>
          <dl>
            <Detail label="Memory" value={`${formatGigabytes(stats.memoryUsed, '')} / ${formatGigabytes(stats.memoryTotal, ' GB')} (${Math.round(memoryPercent(stats))}%)`} />
            <Detail label="Available" value={stats.memoryAvailable ? formatGigabytes(stats.memoryAvailable, ' GB') : undefined} />
            <Detail label="Swap" value={stats.swapTotal ? `${formatGigabytes(stats.swapUsed ?? 0, '')} / ${formatGigabytes(stats.swapTotal, ' GB')}` : undefined} />
            <Detail label="ocman" value={stats.managed && formatGigabytes(stats.managed.memoryBytes, ' GB')} />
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

function MachineRow({ machine, onToggle, pressed, hintId }: { machine: Machine; onToggle: () => void; pressed: boolean; hintId: string }) {
  const { stats } = machine;
  return (
    <Tooltip side="right" contentClassName="sidebar-machine-card" content={<MachineCard machine={machine} stats={stats} />}>
      <Button type="button" variant="ghost" size="small" className={`sidebar-machine${machine.online ? '' : ' offline'}`}
        aria-label={rowLabel(machine)} aria-pressed={pressed} aria-describedby={hintId} onClick={onToggle}>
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

/**
 * One line per machine (this one first, then remotes) with muted CPU and
 * memory bars. Clicking anywhere in the section shows or hides offline
 * machines; the choice persists.
 */
export function SidebarMachines({ visible = true }: { visible?: boolean }) {
  const { data, isError, isFetching, refetch } = useMachines(visible);
  const showOffline = useUiStore((s) => s.showOfflineMachines);
  const toggleOffline = useUiStore((s) => s.toggleOfflineMachines);
  const disclosure = useRef<HTMLButtonElement>(null);
  const hintId = useId();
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
  const toggle = (removing: boolean) => {
    // Hiding offline rows unmounts the focused one; keep focus in the footer.
    if (removing && offline > 0) disclosure.current?.focus();
    toggleOffline();
  };
  return (
    <section className="sidebar-machines" aria-label="Machines" data-testid="sidebar-machines">
      {isError && (
        <InlineAlert compact tone="warning" onRetry={retry} retrying={isFetching}>Machine usage may be out of date</InlineAlert>
      )}
      <span id={hintId} hidden>{showOffline ? 'Activate to hide offline machines' : 'Activate to show offline machines'}</span>
      {rows.map((machine) => (
        <MachineRow key={machine.key} machine={machine} pressed={showOffline} hintId={hintId}
          onToggle={() => toggle(showOffline && !machine.online)} />
      ))}
      {offline > 0 && (
        <Button ref={disclosure} type="button" variant="ghost" size="small" className="sidebar-machines-more"
          aria-expanded={showOffline} onClick={() => toggle(false)}>
          {showOffline ? 'Hide offline' : `+${offline} offline`}
        </Button>
      )}
    </section>
  );
}
