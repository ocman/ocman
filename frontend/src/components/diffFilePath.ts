import type { FullscreenDiffFile } from './DiffFullscreenModal';

/** Use the repository-relative name, or the destination for a rename. */
export function diffFilePath(file: FullscreenDiffFile) {
  return file.oldPath ? file.path : (file.label ?? file.path);
}
