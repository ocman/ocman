import { useEffect, useMemo, useRef } from 'react';
import type { AgentInfo, Message, Part } from '../../lib/api';
import type { SessionMetadata } from '../../lib/sessionReducer';
import { getProjectModel, saveProjectModel } from '../../lib/projectModel';
import { getSessionModel, queuedSessionModel, saveSessionModel, scopeSessionModel } from '../../lib/sessionModel';
import { agentModelRef, deriveActiveModelAndAgent, formatModelRef } from '../../lib/sessionStatus';
import { computeTurnStats, latestTurnModel, messageModelRef } from '../../lib/turnStats';
import { startModels } from './startHandoffs';
import { basePlatform, modelRefForSession } from '../../lib/modelRef';
import { useCapabilities } from '../../lib/useCapabilities';

export interface UseComposerModelOptions {
  /** Route id — the seed is keyed on this, not on `session.id`. */
  id: string | undefined;
  session: SessionMetadata | null;
  messages: Message[];
  parts: Part[];
  modelOptions: string[];
  agents: AgentInfo[];
  setSelectedModel: (model: string) => void;
  setSelectedAgent: (agent: string) => void;
  setSelectedReasoning: (reasoning: string) => void;
}

export interface UseComposerModelResult {
  /** Agent behind the most recent assistant turn. */
  activeAgent: string;
  /** Latest requested model, falling back to the turn and session defaults. */
  activeModel: string;
  /** Model picker list: active + default + catalog, deduped. */
  composerModels: string[];
  handleModelChange: (model: string) => void;
  handleAgentChange: (agent: string) => void;
  /** Selects a switching send's destination model and effort for the platform the page is about to show. */
  adoptPlatform: (platform: string, model: string, reasoning: string) => void;
}

/**
 * Derives the session's active model/agent and pre-seeds the composer's
 * model selection exactly once per session id. The composer's
 * `selectedModel` is the single source of truth for the next message;
 * seeding once means later assistant responses can't move the selection.
 */
export function useComposerModel({
  id,
  session,
  messages,
  parts,
  modelOptions,
  agents,
  setSelectedModel,
  setSelectedAgent,
  setSelectedReasoning,
}: UseComposerModelOptions): UseComposerModelResult {
  const capabilities = useCapabilities();
  const modelKind = capabilities?.platforms?.find(entry => entry.id === session?.platform)?.kind ?? (session?.platform ? basePlatform(session.platform) : undefined);
  const seedRef = useRef<{ id?: string; platform?: string; seeded?: boolean }>({});
  // A selection adopted with a switching send survives that platform's cutover.
  const adoptedRef = useRef<{ id?: string; platform?: string }>({});

  // Prefer explicit session choices over models observed in message history.
  // A new session seeds the project's configured default, then the
  // last pick in this project, then the session's default model.
  const { activeAgent } = deriveActiveModelAndAgent(messages, session);
  const sessionModel = id ? getSessionModel(id, session?.id === id ? session?.platform : undefined) : '';
  // New-conversation and project picks may name their platform; this
  // session takes only its own platform's (prefix stripped).
  const ownModel = (ref: string | undefined) => formatModelRef(undefined, modelRefForSession(ref || '', modelKind, session?.platform));
  const direct = ownModel(sessionModel) || ownModel(session?.id === id && id ? startModels.get(id) : '');
  const platform = session?.id === id ? session?.platform : undefined;
  const pendingPick = id && platform ? queuedSessionModel(id, platform) : '';
  const queued = ownModel(pendingPick);
  // The model the conversation itself implies, without a deliberate pick.
  const derivedModel = useMemo(
    () => {
      const own = (ref: string | undefined) => formatModelRef(undefined, modelRefForSession(ref || '', modelKind, session?.platform));
      const latestUser = messages.findLast((message) => message.data?.role === 'user');
      const userModel = latestUser ? messageModelRef(latestUser) : '';
      if (userModel) return own(userModel);
      // Only scan parts for turn stats when higher-priority sources had no model.
      const turnModel = messages.length > 0 ? latestTurnModel(messages, computeTurnStats(messages, parts)) : '';
      if (turnModel) return own(turnModel);
      const projectModel = own(session?.projectDefaultModel) || own(getProjectModel(session?.directory || ''));
      return (messages.length === 0 ? projectModel : '') ||
        own(session?.defaultModel) ||
        projectModel ||
        '';
    },
    [messages, parts, session?.platform, session?.directory, session?.projectDefaultModel, session?.defaultModel, modelKind],
  );
  const delivered = queued && messages.length && queued === derivedModel ? queued : '';
  const activeModel = delivered || direct || derivedModel;
  useEffect(() => {
    // Admission alone doesn't switch the conversation. Promote the queued pick
    // once the destination reports that model, including on a later refresh.
    if (id && platform && delivered && queuedSessionModel(id, platform) === pendingPick) {
      saveSessionModel(id, delivered, platform);
      if (seedRef.current.platform === platform && seedRef.current.seeded) setSelectedModel(delivered);
    }
    if (seedRef.current.id !== id) seedRef.current = { id, platform };
    else if (platform && seedRef.current.platform !== platform) {
      // The conversation moved platforms under the same id; the old selection belongs to the old platform.
      const adopted = adoptedRef.current.id === id && adoptedRef.current.platform === platform;
      const previous = seedRef.current.platform;
      const fresh = !previous;
      seedRef.current = { id, platform, seeded: adopted || (fresh && seedRef.current.seeded) };
      adoptedRef.current = {};
      if (!adopted && !fresh) {
        // Another tab may have adopted a destination pick; keep it, and only retire the old platform's.
        if (id && previous) { scopeSessionModel(id, previous); startModels.delete(id); }
        const saved = id ? formatModelRef(undefined, modelRefForSession(getSessionModel(id, platform), modelKind, platform)) : '';
        setSelectedAgent('');
        setSelectedReasoning('');
        setSelectedModel(saved || derivedModel);
        seedRef.current.seeded = !!(saved || derivedModel);
      }
    }
    if (!id || seedRef.current.seeded) return;
    // The page is not remounted on navigation, so for a render or two
    // after `id` flips `session`/`messages` still hold the previously
    // viewed session. Seeding from those would latch the old session's
    // model and the one-shot guard would then block the correct one.
    if (session?.id !== id) return;
    if (!activeModel) return;
    setSelectedModel(activeModel);
    if (startModels.has(id)) saveSessionModel(id, activeModel, platform);
    startModels.delete(id);
    seedRef.current.seeded = true;
  }, [activeModel, delivered, derivedModel, id, modelKind, pendingPick, platform, session?.id, setSelectedModel, setSelectedAgent, setSelectedReasoning]);

  const composerModels = Array.from(new Set([activeModel, session?.defaultModel, ...modelOptions].map((model) => formatModelRef(undefined, model)).filter(Boolean)));

  const directory = session?.directory;
  const selectModel = (model: string, on = platform) => {
    seedRef.current = { ...seedRef.current, id, seeded: true };
    if (id) {
      saveSessionModel(id, model, on);
      startModels.delete(id);
    }
    setSelectedModel(model);
    setSelectedReasoning('');
    if (directory) saveProjectModel(directory, model);
  };

  // Switching to an agent that defines a model selects that model in
  // the composer (and thus respects it on send). A later manual model
  // change overrides it; switching agents again re-applies the new
  // agent's model. Agents without a model leave the selection as-is.
  const handleAgentChange = (agent: string) => {
    seedRef.current = { ...seedRef.current, id, seeded: true };
    setSelectedAgent(agent);
    const agentModel = agentModelRef(agents.find((a) => a.name === agent));
    if (agentModel) {
      if (id) {
        saveSessionModel(id, agentModel, platform);
        startModels.delete(id);
      }
      setSelectedModel(agentModel);
      setSelectedReasoning('');
    }
  };

  const adoptPlatform = (next: string, model: string, reasoning: string) => {
    adoptedRef.current = { id, platform: next };
    setSelectedAgent('');
    selectModel(model, next);
    setSelectedReasoning(reasoning);
  };

  return { activeAgent, activeModel, composerModels, handleModelChange: (model: string) => selectModel(model), handleAgentChange, adoptPlatform };
}
