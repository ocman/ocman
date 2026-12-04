import { buildScopeTree, flattenForOptions } from '../lib/projectTree';
import { shortPath } from '../lib/format';
import { SearchSelect } from './SearchSelect';
import { FilterField } from './FilterField';

/**
 * ProjectScopePicker — a single dropdown that lets the user scope the
 * views and the session sidebar to a project subtree.
 *
 * The dropdown is populated from the current `/api/projects` payload by
 * walking the prefix trie produced by buildScopeTree(). Both leaf project
 * directories and intermediate parent directories are selectable, so the
 * user can scope to e.g. one repo, the whole org, or the whole host —
 * exactly the use case described in the feature request.
 *
 * See spec/stats-project-filter/architecture.md (AD-1, AD-3, AD-8).
 */
export interface ProjectScopePickerProps {
  /**
   * Current project list, e.g. from useDashboard().projects. The picker
   * reads `directory`, with optional project identity and machine label, so
   * tests (and any future callers with different project shapes) can
   * pass anything that exposes a directory field without needing to
   * fabricate the full Project shape.
   */
  projects: Array<{ directory: string; key?: string; remoteName?: string }>;
  /** The active scope or project key. Empty string means "all projects". */
  value: string;
  /** Called with the scope path or project key, or '' for "All projects". */
  onChange: (dir: string) => void;
  /** Prefix scope values when individual project keys can also be paths. */
  scopePrefix?: string;
  /**
   * Accessible label (aria-label). Defaults to 'Project scope'.
   */
  label?: string;
  /**
   * When true, render `label` as a visible caption above the select so
   * the control lines up with the other captioned filter
   * controls (Stats / Usage). Off by default: most callers (Dashboard,
   * standalone pages) show the picker bare.
   */
  showLabel?: boolean;
  /** Offer exact project records instead of generating directory scopes. */
  onlyProjects?: boolean;
  placeholder?: string;
  disabled?: boolean;
  inline?: boolean;
  showFullPath?: boolean;
}

// Indent character: an em-space, repeated. Keeps the dropdown readable
// without relying on CSS that <option> elements don't render.
const INDENT = '\u2003';

export function ProjectScopePicker({
  projects,
  value,
  onChange,
  scopePrefix = '',
  label = 'Project scope',
  showLabel = false,
  onlyProjects = false,
  placeholder = 'All projects',
  disabled = false,
  inline = false,
  showFullPath = false,
}: ProjectScopePickerProps) {
  const projectOption = (project: ProjectScopePickerProps['projects'][number], label: string) => ({
    value: project.key ?? project.directory,
    label: `${label}${project.remoteName ? ` · ${project.remoteName}` : ''}`,
  });
  // The scope tree reconstructs paths and omits its virtual root. Neither is
  // appropriate when selecting an exact project record.
  const options = onlyProjects
    ? [...new Map(projects.map(project => [project.key ?? project.directory, project])).values()]
        .sort((a, b) => a.directory.localeCompare(b.directory))
        .map(project => projectOption(project, showFullPath ? project.directory : shortPath(project.directory)))
    : flattenForOptions(buildScopeTree(projects)).flatMap((option) => {
        const leaves = [...new Map(projects.filter((project) => project.directory === option.path)
          .map((project) => [project.key ?? project.directory, project])).values()];
        const label = `${INDENT.repeat(option.depth)}${showFullPath ? option.path : shortPath(option.path)}`;
        const scope = { value: `${scopePrefix}${option.path}`, label: `${label}${option.projectCount > 1 ? ` (${option.projectCount} projects)` : ''}` };
        const projectOptions = leaves.map(project => projectOption(project, label));
        if (!scopePrefix && !leaves.some((project) => project.key)) return [scope];
        return [...(!leaves.length || option.projectCount > 1 ? [scope] : []), ...projectOptions];
      });

  const unavailable = !!value && !options.some((option) => option.value === value);

  return (
    <FilterField label={showLabel ? label : undefined}>
      <SearchSelect
        value={value}
        disabled={disabled || (options.length === 0 && !value)}
        inline={inline}
        ariaLabel={label}
        placeholder={placeholder}
        searchLabel="Search projects"
        onChange={onChange}
        options={[
          { value: '', label: placeholder },
          ...(unavailable ? [{ value, label: 'Unavailable project', disabled: true }] : []),
          ...options,
        ]}
      />
    </FilterField>
  );
}
