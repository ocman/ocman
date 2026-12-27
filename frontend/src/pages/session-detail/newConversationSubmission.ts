import type { PermissionRule, StartSessionRequest } from '../../lib/api';
import type { SessionTarget } from '../../components/assistant/ComposerSelectorRow';
import type { DraftCatalog } from './draftCatalog';
import { basePlatform, splitModelRef } from '../../lib/modelRef';

export interface Ready { catalog: DraftCatalog; canWorktree: boolean; worktrees: { path: string }[]; platform?: string; model: string; reasoning: string }
export interface Submission {
  model: string;
  send?: StartSessionRequest['send'];
  execute?: (sessionId: string, platform: string) => Promise<void>;
  command?: { command: string; arguments: string };
  shell?: { command: string };
  files?: File[];
}
export type DurableStartRequest = StartSessionRequest & Pick<Submission, 'command' | 'shell'>;
export function resolveStartPlatform(ready: Ready, model: string, resolveModel: (model: string) => string | undefined, inventoryKnown: boolean) {
  const account = splitModelRef(model).platform;
  const selected = model ? resolveModel(model) : undefined;
  if (account.startsWith('cnx_')) {
    if (!ready.platform || account !== basePlatform(ready.platform) || (selected && selected !== ready.platform)) {
      throw new Error('The model belongs to a different connection. Pick a model for the current connection.');
    }
    if (inventoryKnown && !selected) throw new Error('The selected connection is unavailable.');
    // Picker discovery is optional; the prepared exact account already gates first send.
    return ready.platform;
  }
  return selected || ready.platform;
}
export function resolveTarget(target: SessionTarget, canWorktree: boolean, worktrees: { path: string }[]): SessionTarget {
  return !canWorktree || target.startsWith('dir:') && !worktrees.some((tree) => `dir:${tree.path}` === target) ? 'current' : target;
}

export function durableStartRequest(r: Ready, submission: Submission, params: {
  directory: string; remoteId: string; title?: string; target?: SessionTarget; cloneURL?: string; permissionRules?: PermissionRule[];
  platformForModel: (model: string) => string | undefined;
  inventoryKnown: boolean;
}, prompt: string): DurableStartRequest {
  const target = resolveTarget(params.target || r.catalog.defaults?.worktree || 'worktree', r.canWorktree, r.worktrees);
  return { directory: target.startsWith('dir:') ? target.slice(4) : params.directory,
    platform: resolveStartPlatform(r, submission.model, params.platformForModel, params.inventoryKnown),
    remoteId: params.remoteId, title: params.title, prompt, send: submission.send,
    worktree: target === 'worktree', cloneUrl: params.cloneURL, command: submission.command, shell: submission.shell,
    ...(params.permissionRules ? { permissionRules: params.permissionRules } : {}) };
}
