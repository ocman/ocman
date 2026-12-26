// The agents a workflow tool call started, grouped by phase.
import { useContext } from 'react';
import { Link } from 'react-router-dom';
import { ChildStatusContext, type WorkflowAgent } from '../../lib/workflowAgents';
import { StatusBadge } from '../StatusBadge';

export function WorkflowAgents({ agents }: { agents: WorkflowAgent[] }) {
  const statuses = useContext(ChildStatusContext);
  const phases = new Map<string, WorkflowAgent[]>();
  for (const agent of agents) {
    const phase = agent.phase || '';
    phases.set(phase, [...(phases.get(phase) ?? []), agent]);
  }
  return (
    <section className="oc-workflow-agents" aria-label="Workflow agents">
      {[...phases].map(([phase, members]) => (
        <div key={phase}>
          {phase && <h4 className="oc-workflow-phase">{phase}</h4>}
          <ul aria-label={phase || undefined}>
            {members.map((agent, index) => {
              const id = agent.ocmanSessionId;
              const status = id && statuses.get(id);
              return (
                <li key={id ?? `${agent.label}:${index}`}>
                  {status && <StatusBadge status={status} compact />}
                  {id ? <Link to={`/session/${encodeURIComponent(id)}`}>{agent.label}</Link> : <span>{agent.label}</span>}
                </li>
              );
            })}
          </ul>
        </div>
      ))}
    </section>
  );
}
