import { useUiStore } from '../../lib/uiStore';
import type { SlashCommand } from '../../lib/api';
import type { ComposerProps } from './composerTypes';
import type { useComposerPickers } from './useComposerPickers';
import { ModelPicker, type ModelPickerProps } from './ModelPicker';
import { useConnectionSelection } from '../../pages/session-detail/useConnectionSelection';
import { splitModelRef } from '../../lib/modelRef';
import { api } from '../../lib/api';
import { queryClient } from '../../lib/queryClient';
import { AgentPicker } from './AgentPicker';
import { SkillPicker } from './SkillPicker';
import { RoutinePicker } from './RoutinePicker';
import { ReasoningPicker } from './ReasoningPicker';
import { HelpDialog } from './HelpDialog';

type Props = Pick<ComposerProps, 'models' | 'modelEntries' | 'modelPicker' | 'sessionPicker' | 'onModelChange' | 'onToggleFavorite'
  | 'agents' | 'activeAgent' | 'onAgentChange' | 'selectedReasoning' | 'onReasoningChange'> & {
  pickers: ReturnType<typeof useComposerPickers>;
  effectiveModel: string;
  effectiveAgent: string;
  agentOptions: string[];
  commands: SlashCommand[];
  reasoningOptions: string[];
};

// Only mount the account queries inside the lazy dialog. The composer owns
// switch completion because choosing a model closes the dialog immediately.
function SessionPicker({ session, ...props }: ModelPickerProps & { session: NonNullable<Props['sessionPicker']> }) {
  const { owner, platform, directory, frozen } = session;
  const { modelPicker, platformForModel } = useConnectionSelection(owner, platform, frozen, undefined, { directory, existing: true });
  async function toggle(provider: string, model: string, next: boolean, source?: string) {
    const target = source ? platformForModel(`${source}:${provider}/${model}`) : platform;
    if (!target) return;
    try {
      if (target === platform) await props.onToggleFavorite?.(provider, model, next);
      else await (next ? api.addFavorite : api.removeFavorite)(target, provider, model);
      void queryClient.invalidateQueries({ queryKey: ['picker-favorites', owner] });
      void queryClient.invalidateQueries({ queryKey: ['picker-catalog', owner] });
    } catch (reason) {
      session.error(reason instanceof Error ? reason.message : 'Could not update favorite');
    }
  }
  return <ModelPicker {...props} context={modelPicker} onToggleFavorite={toggle} onSelect={ref => {
    const { model, platform: prefix } = splitModelRef(ref);
    session.select(model, prefix || modelPicker?.view ? platformForModel(ref) : platform);
  }} />;
}

function Picker({ session, ...props }: ModelPickerProps & { session?: Props['sessionPicker'] }) {
  return session ? <SessionPicker {...props} session={session} /> : <ModelPicker {...props} />;
}

export function ComposerDialogs({
  pickers, models, modelEntries, modelPicker, sessionPicker, effectiveModel, onModelChange, onToggleFavorite,
  agentOptions, agents, activeAgent, effectiveAgent, onAgentChange, commands,
  reasoningOptions, selectedReasoning, onReasoningChange,
}: Props) {
  return <>
    {pickers.model.open && <Picker session={sessionPicker} open models={models || []} modelEntries={modelEntries} context={modelPicker}
      currentModel={effectiveModel} initialQuery={pickers.model.query} onSelect={(m) => onModelChange?.(m)}
      reasoning={onReasoningChange ? { current: selectedReasoning, onSelect: onReasoningChange } : undefined}
      onToggleFavorite={onToggleFavorite} onClose={pickers.model.close}
      onBack={() => { pickers.model.setOpen(false); useUiStore.getState().openPalette('command'); }} />}
    {pickers.agent.open && <AgentPicker open agentNames={agentOptions} agents={agents}
      activeAgent={activeAgent} currentAgent={effectiveAgent} initialQuery={pickers.agent.query}
      onSelect={(a) => onAgentChange?.(a)} onClose={pickers.agent.close} />}
    {pickers.skill.open && <SkillPicker open commands={commands} initialQuery={pickers.skill.query}
      onSelect={pickers.insertSkill} onClose={pickers.skill.close} />}
    {pickers.routine.open && <RoutinePicker open initialQuery={pickers.routine.query}
      onSelect={pickers.insertRoutine} onClose={pickers.routine.close} />}
    {pickers.reasoning.open && <ReasoningPicker open options={reasoningOptions} current={selectedReasoning}
      onSelect={(v) => onReasoningChange?.(v)} onClose={pickers.reasoning.close} />}
    {pickers.help.open && <HelpDialog open commands={commands} onClose={pickers.help.close} />}
  </>;
}
