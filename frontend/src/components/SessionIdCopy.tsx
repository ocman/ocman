import { isOcmanSessionId } from '../lib/sessionReferences';
import { CopyButton } from './CopyButton';

export function SessionIdCopy({ id }: { id: string }) {
  if (!isOcmanSessionId(id)) return null;
  return <CopyButton text={id} label="Copy session ID" variant="ghost" size="compact" iconOnly />;
}
