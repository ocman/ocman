import { Button } from './Control';
import type { FullscreenDiffFile } from './DiffFullscreenModal';
import styles from './DiffReviewGuide.module.css';
import { diffFilePath } from './diffFilePath';

const fallbackGroup = 'Implementation and other files';
const rules = [
  ['Tests', (path: string) => /(?:^|\/)(?:tests?|__tests__)(?:\/|$)|[._](?:test|spec)\.[^/]+$/i.test(path)],
  ['Documentation', (path: string) => /(?:^|\/)(?:docs\/|readme\b|changelog\b)|\.mdx?$/i.test(path)],
  ['Dependency lockfiles', (path: string) => /(?:^|\/)(?:[^/]+\.lock|pnpm-lock\.yaml|package-lock\.json|go\.sum)$/i.test(path)],
] as const;

export function DiffReviewGuide({ files, selectedKey, onSelect }: {
  files: FullscreenDiffFile[];
  selectedKey?: string;
  onSelect: (key: string) => void;
}) {
  if (files.length < 5) return null;
  const grouped = new Map([fallbackGroup, ...rules.map(([name]) => name)].map(name => [name, [] as FullscreenDiffFile[]]));
  for (const file of files) {
    const path = diffFilePath(file);
    const name = rules.find(([, matches]) => matches(path))?.[0] ?? fallbackGroup;
    grouped.get(name)?.push(file);
  }
  return <details className={styles.guide}>
    <summary>Review guide</summary>
    <p>Grouped by file name and path. Pick a file to open its diff.</p>
    {[...grouped].map(([name, entries]) => entries.length > 0 && <details key={name}>
      <summary>{name} ({entries.length})</summary>
      <ul>{entries.map(file => <li key={file.key}>
        <Button size="small" variant="ghost" title={diffFilePath(file)} aria-current={file.key === selectedKey ? 'true' : undefined}
          onClick={() => onSelect(file.key)}>{diffFilePath(file)}</Button>
      </li>)}</ul>
    </details>)}
  </details>;
}
