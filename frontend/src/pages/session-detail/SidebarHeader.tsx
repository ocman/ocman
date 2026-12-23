import { useRef, useState, type Ref } from 'react';
import { useClickOutside } from '../../lib/useClickOutside';
import { ArchiveFilterIcon } from './SidebarIcons';
import { ProjectScopePicker } from '../../components/ProjectScopePicker';
import { SessionFilterControls } from '../../components/SessionFilterControls';
import { SESSION_FILTER_DEFAULTS } from '../../lib/sessionListFilters';
import type { SidebarProjectGroup } from './SessionSidebar';
import './SidebarHeader.css';

export interface SidebarHeaderProps {
  projects: SidebarProjectGroup[];
  projectFilter: string;
  setProjectFilter: (key: string) => void;
  searchQuery: string;
  setSearchQuery: (query: string) => void;
  showArchivedRecent: boolean;
  setShowArchivedRecent: (updater: (current: boolean) => boolean) => void;
  showChildren: boolean;
  setShowChildren: (show: boolean) => void;
  alwaysShowPrompts: boolean;
  setAlwaysShowPrompts: (show: boolean) => void;
  filterButtonRef?: Ref<HTMLButtonElement>;
  onNewSession?: () => void;
}

/** Sidebar search and controls. */
export function SidebarHeader({
  projects,
  projectFilter,
  setProjectFilter,
  searchQuery,
  setSearchQuery,
  showArchivedRecent,
  setShowArchivedRecent,
  showChildren,
  setShowChildren,
  alwaysShowPrompts,
  setAlwaysShowPrompts,
  filterButtonRef,
  onNewSession,
}: SidebarHeaderProps) {
  const filterRef = useRef<HTMLDivElement>(null);
  const [filtersOpen, setFiltersOpen] = useState(false);
  useClickOutside(filterRef, filtersOpen, () => setFiltersOpen(false));
  return (
    <div className="session-sidebar-header">
      <label className="session-sidebar-search" data-testid="sidebar-search">
        <i className="bi bi-search session-sidebar-search-icon" aria-hidden="true" />
        <input
          type="search"
          className="session-sidebar-search-input"
          aria-label="Search sessions"
          placeholder="Search sessions"
          value={searchQuery}
          onChange={(event) => setSearchQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key !== 'Escape') return;
            setSearchQuery('');
            event.currentTarget.blur();
          }}
        />
      </label>
      <div className="session-sidebar-header-actions" ref={filterRef}>
        <button
          ref={filterButtonRef}
          type="button"
          className="session-sidebar-new"
          onClick={() => setFiltersOpen((open) => !open)}
          title="Filter sessions"
          aria-label="Filter sessions"
          aria-expanded={filtersOpen}
          aria-controls="session-sidebar-filters"
        ><ArchiveFilterIcon /></button>
        {onNewSession && <button
          type="button"
          className="session-sidebar-new session-sidebar-create"
          onClick={onNewSession}
          title="New session"
          aria-label="New session"
        >
          <i className="bi bi-plus-lg" aria-hidden="true" />
        </button>}
        {filtersOpen && (
          <div id="session-sidebar-filters" className="session-sidebar-filters" role="group" aria-label="Session filters">
            <ProjectScopePicker projects={projects} value={projectFilter} onChange={setProjectFilter} label="Project" scopePrefix="scope:" />
            <SessionFilterControls fields={['alwaysShowPrompts', 'showArchived', 'showChildren']}
              value={{ ...SESSION_FILTER_DEFAULTS, alwaysShowPrompts, showArchived: showArchivedRecent, showChildren }}
              onChange={(key, checked) => {
                const setters = {
                  alwaysShowPrompts: setAlwaysShowPrompts,
                  showArchived: (value: boolean) => setShowArchivedRecent(() => value),
                  showChildren: setShowChildren,
                };
                if (key in setters) setters[key as keyof typeof setters](checked);
              }} />
          </div>
        )}
      </div>
    </div>
  );
}
