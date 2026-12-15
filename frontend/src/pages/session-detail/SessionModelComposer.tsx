import { useEffect, useRef, useState, type ComponentProps } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Composer } from '../../components/assistant/Composer';
import { InlineAlert } from '../../components/InlineAlert';
import { postJSON } from '../../lib/api';

type Props = {
  sessionId: string;
  platform: string;
  directory: string;
  owner: string;
  composer: ComponentProps<typeof Composer>;
};

export function SessionModelComposer({ sessionId, platform, directory, owner, composer }: Props) {
  const [, setSearch] = useSearchParams();
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);
  const request = useRef<{ effort: string } | null>(null);
  useEffect(() => () => { request.current = null; }, []);

  async function pick(model: string, target?: string) {
    if (request.current) return;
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

  return <>
    {error && <InlineAlert>{error}</InlineAlert>}
    {pending && <span role="status">Switching platform…</span>}
    <Composer {...composer} platform={platform} disabled={composer.disabled || pending}
      sessionPicker={{ owner, platform, directory, frozen: !!composer.isRunning || !!composer.disabled, select: pick, error: setError }}
      onReasoningChange={level => {
        if (request.current) request.current.effort = level;
        else composer.onReasoningChange?.(level);
      }} />
  </>;
}
