import type { Session } from '../lib/api';
import { ProjectQuickSettings } from './ProjectQuickSettings';
import { HostBadge } from './HostBadge';
import { ProjectLabel } from './ProjectLabel';

export function PhoneSessionTools({ session }: { session?: Session }) {
  return (
    <div className="phone-session-tools" role="group" aria-label="Session tools">
      {session && (
        <ProjectQuickSettings directory={session.directory} remoteId={session.remoteId} className="phone-session-project" title={session.directory}>
          <HostBadge alwaysShow remoteId={session.remoteId} remoteName={session.remoteName} />
          <ProjectLabel path={session.directory} />
        </ProjectQuickSettings>
      )}
      <div id="phone-session-tools-slot" />
    </div>
  );
}
