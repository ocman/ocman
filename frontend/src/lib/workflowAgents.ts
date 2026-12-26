import { createContext } from 'react';
import type { SessionStatus } from './api.types';

/** One agent a workflow tool call started. */
export interface WorkflowAgent {
  label: string;
  phase?: string;
  /** The agent's Ocman session ID, once bound. */
  ocmanSessionId?: string;
}

/** Live status of the open session's children, by Ocman session ID. */
export const ChildStatusContext = createContext<ReadonlyMap<string, SessionStatus>>(new Map());

/**
 * Validate the agent list of a workflow tool part. Agents without an
 * Ocman session ID yet keep their label but cannot be opened.
 */
export function parseWorkflowAgents(value: unknown): WorkflowAgent[] {
  if (!Array.isArray(value)) return [];
  return value.flatMap((entry: unknown) => {
    if (!entry || typeof entry !== 'object') return [];
    const { label, phase, ocmanSessionId: id } = entry as Record<string, unknown>;
    return [{
      label: typeof label === 'string' && label ? label : 'Agent',
      phase: typeof phase === 'string' ? phase : '',
      ocmanSessionId: typeof id === 'string' && id.startsWith('ocm_') ? id : undefined,
    }];
  });
}
