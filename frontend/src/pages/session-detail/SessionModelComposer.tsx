import { useEffect, useRef, useState, type ComponentProps } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Composer } from '../../components/assistant/Composer';
import { InlineAlert } from '../../components/InlineAlert';
import { api, postJSON } from '../../lib/api';
import { splitModelRef } from '../../lib/modelRef';
import { queryClient } from '../../lib/queryClient';
import { useConnectionSelection } from './useConnectionSelection';

type Props = {
  sessionId: string;
  platform: string;
  directory: string;
  owner: string;
  composer: ComponentProps<typeof Composer>;
  /** Reopens the picker request that loaded this composer. */
  openPicker?: string;
};

export function SessionModelComposer({ sessionId, platform, directory, owner, composer, openPicker }: Props) {
  const [, setSearch] = useSearchParams();
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  const request = useRef<{ effort: string } | null>(null);
  useEffect(() => () => { request.current = null; }, []);
  const { composerRef } = composer;
  useEffect(() => {
    if (openPicker !== undefined && composerRef && typeof composerRef === 'object') composerRef.current?.openModelPicker(openPicker);
  }, [openPicker, composerRef]);
  const { modelPicker, platformForModel } = useConnectionSelection(owner, platform,
    !!composer.isRunning || !!composer.disabled, undefined, { directory, existing: true });

  async function pick(ref: string) {
    if (request.current) return;
    const { model, platform: prefix } = splitModelRef(ref);
    const target = prefix || modelPicker?.view ? platformForModel(ref) : platform;
    setError('');
    if (!target) { setError('This model has no available connection.'); return; }
    if (target === platform) { composer.onModelChange?.(model); return; }
    const selection = { effort: '' };
    request.current = selection;
    setPending(true);
    try {
      await postJSON(`/api/session/${encodeURIComponent(sessionId)}/switch-platform?platform=${encodeURIComponent(platform)}`, { platform: target });
      if (request.current !== selection) return;
      composer.onAgentChange?.('');
      composer.onModelChange?.(model);
      composer.onReasoningChange?.(selection.effort);
      setSearch(query => { query.set('platform', target); return query; }, { replace: true });
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Could not switch platforms');
    } finally {
      request.current = null;
      setPending(false);
    }
  }

  async function toggle(provider: string, model: string, next: boolean, source?: string) {
    const target = source ? platformForModel(`${source}:${provider}/${model}`) : platform;
    if (!target) return;
    try {
      if (target === platform) await composer.onToggleFavorite?.(provider, model, next);
      else await (next ? api.addFavorite : api.removeFavorite)(target, provider, model);
      void queryClient.invalidateQueries({ queryKey: ['picker-favorites', owner] });
      void queryClient.invalidateQueries({ queryKey: ['picker-catalog', owner] });
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Could not update favorite');
    }
  }

  return <>
    {error && <InlineAlert>{error}</InlineAlert>}
    {pending && <span role="status">Switching platform…</span>}
    <Composer {...composer} platform={platform} disabled={composer.disabled || pending}
      modelPicker={modelPicker} onModelChange={ref => void pick(ref)} onToggleFavorite={toggle}
      onReasoningChange={level => {
        if (request.current) request.current.effort = level;
        else composer.onReasoningChange?.(level);
      }} />
  </>;
}
