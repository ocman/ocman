import { useRef } from 'react';
import { sessionExportMarkdownUrl } from '../../lib/api';
import { IconButton } from '../../components/IconButton';
import { DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator } from '../../components/DropdownMenu';

export interface SessionActionsMenuProps {
  sessionId: string;
  triggerClassName?: string;
  tmuxAvailable: boolean;
  /** Composer is live; hides the launch item. */
  portAvailable: boolean;
  liveConnectionHint: string | undefined;
  /** Display name of the session's platform, for the launch item. */
  platformName: string;
  launching: boolean;
  onNewSession: () => void;
  onLaunch: () => void;
}

/** Secondary conversation actions. */
export function SessionActionsMenu({
  sessionId,
  triggerClassName,
  tmuxAvailable,
  portAvailable,
  liveConnectionHint,
  platformName,
  launching,
  onNewSession,
  onLaunch,
}: SessionActionsMenuProps) {
  const afterClose = useRef<(() => void) | undefined>(undefined);
  const name = platformName || 'agent';
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <IconButton label="Session actions" icon="bi-three-dots" variant="ghost" className={triggerClassName} />
      </DropdownMenuTrigger>
      <DropdownMenuContent onCloseAutoFocus={() => {
        const action = afterClose.current;
        afterClose.current = undefined;
        // Let Radix restore the trigger before the next dialog records its opener.
        if (action) queueMicrotask(action);
      }}>
        <DropdownMenuItem
          onSelect={() => { afterClose.current = onNewSession; }}
          title="New session"
        >New session</DropdownMenuItem>

        <DropdownMenuSeparator />

        <DropdownMenuItem asChild>
          <a
            href={sessionExportMarkdownUrl(sessionId)}
            download={`conversation-${sessionId}.md`}
          >Download Markdown</a>
        </DropdownMenuItem>
        <DropdownMenuItem
          onSelect={() => {
            // Defer so the menu unmounts before print snapshots the page.
            window.setTimeout(() => window.print(), 50);
          }}
        >Print / Save as PDF</DropdownMenuItem>

        {tmuxAvailable && !portAvailable && liveConnectionHint && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onSelect={onLaunch}
              disabled={launching}
              title={`Start the managed ${name} server`}
            >{launching ? 'Launching…' : `Launch ${name}`}</DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
