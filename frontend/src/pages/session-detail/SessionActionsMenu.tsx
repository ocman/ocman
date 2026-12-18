import { useRef } from 'react';
import { sessionExportMarkdownUrl } from '../../lib/api';
import { IconButton } from '../../components/IconButton';
import { DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem, DropdownMenuCheckboxItem, DropdownMenuSeparator } from '../../components/DropdownMenu';
import { useSessionCollapseAgentActivity } from '../../lib/conversationView';
import { useUiStore } from '../../lib/uiStore';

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
  onShare: () => void;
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
  onShare,
}: SessionActionsMenuProps) {
  const afterClose = useRef<(() => void) | undefined>(undefined);
  const collapseAgentActivity = useSessionCollapseAgentActivity(sessionId);
  const setCollapseAgentActivity = useUiStore((s) => s.setSessionCollapseAgentActivity);
  const name = platformName || 'agent';
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <IconButton label="Session actions" icon="bi-three-dots" className={triggerClassName} />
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

        <DropdownMenuItem
          onSelect={() => { afterClose.current = onShare; }}
          aria-haspopup="dialog"
        >Share…</DropdownMenuItem>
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

        <DropdownMenuSeparator />

        <DropdownMenuCheckboxItem
          checked={collapseAgentActivity}
          onCheckedChange={(checked) => setCollapseAgentActivity(sessionId, checked)}
          title="Override the Collapse agent activity setting for this session"
        >Collapse agent activity</DropdownMenuCheckboxItem>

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
