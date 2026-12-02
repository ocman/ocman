import { Button } from './Control';
import type { FullscreenDiffFile } from './DiffFullscreenModal';
import styles from './DiffReviewGuide.module.css';

const groups = [
  ['Implementation and other files', () => true],
  ['Tests', (path: string) => /(?:^|\/)(?:tests?|__tests__)(?:\/|$)|(?:[._](?:test|spec)|_test)\.[^/]+$/i.test(path)],
  ['Documentation', (path: string) => /(?:^|\/)(?:docs\/|readme\b|changelog\b)|\.mdx?$/i.test(path)],
  ['Dependency lockfiles', (path: string) => /(?:^|\/)(?:[^/]+\.lock|pnpm-lock\.yaml|package-lock\.json|go\.sum)$/i.test(path)],
] as const;

export function DiffReviewGuide({ files, selectedKey, onSelect }: {
  files: FullscreenDiffFile[];
  selectedKey?: string;
  onSelect: (key: string) => void;
}) {
  if (files.length < 5) return null;
  const grouped = groups.map(() => [] as FullscreenDiffFile[]);
  for (const file of files) {
    const index = groups.findIndex(([, matches], i) => i > 0 && matches(file.path));
    grouped[Math.max(0, index)].push(file);
  }
  return <details className={styles.guide}>
    <summary>Review guide</summary>
    <p>Grouped by file name and path. Pick a file to open its diff.</p>
    {grouped.map((entries, i) => entries.length > 0 && <details key={groups[i][0]}>
      <summary>{groups[i][0]} ({entries.length})</summary>
      <ul>{entries.map(file => <li key={file.key}>
        <Button size="small" variant="ghost" title={file.path} aria-current={file.key === selectedKey ? 'true' : undefined}
          onClick={() => onSelect(file.key)}>{file.path}</Button>
      </li>)}</ul>
    </details>)}
  </details>;
}
