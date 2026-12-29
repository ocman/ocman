import { useEffect, useState } from 'react';
import { postJSON } from '../lib/api.requests';
import type { Session } from '../lib/api';
import { fuzzyRank } from '../lib/format';

export type SessionSummary = Pick<Session, 'id' | 'title' | 'directory' | 'timeUpdated'>;
export type SessionMatch = SessionSummary & { snippet: string };
export type PaletteSession = {
  kind: 'session';
  session: SessionSummary & Partial<Pick<Session, 'status' | 'seen' | 'pendingPermission' | 'pendingQuestion'>>;
  snippet?: string;
};

export function useSessionSearchSelection<T extends { kind: string }>(enabled: boolean, query: string, results: T[]) {
  const [selected, setSelected] = useState<{ query: string; id: string } | null>(null);
  const candidates = results as (T & PaletteSession)[];
  const remembered = enabled && selected?.query === query ? selected.id : null;
  const match = remembered === null ? -1 : candidates.findIndex(item => item.session.id === remembered);
  const visible = !enabled ? results : match >= 20 ? [...results.slice(0, 19), results[match]] : results.slice(0, 20);
  const sessions = enabled ? visible as (T & PaletteSession)[] : [];
  const first = sessions[0]?.session.id;
  useEffect(() => {
    if (!enabled || match >= 0 || !first) return;
    // If the previous hit stopped matching, keep the visible fallback selected.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setSelected({ query, id: first });
  }, [enabled, first, match, query]);
  return {
    results: visible,
    index: match < 0 ? 0 : Math.min(match, 19),
    select: (index: number) => {
      const id = sessions[index]?.session.id;
      if (id) setSelected({ query, id });
    },
    reset: () => setSelected(null),
  };
}

export function rankPaletteSessions(sessions: Session[], matches: SessionMatch[], score: (session: Session) => number): PaletteSession[] {
  const byID = new Map(sessions.map(session => [session.id, session]));
  const snippets = new Map(matches.map(match => [match.id, match.snippet]));
  const results = new Map<string, PaletteSession>();
  for (const session of fuzzyRank(sessions, score)) {
    results.set(session.id, { kind: 'session', session, snippet: snippets.get(session.id) });
  }
  for (const match of matches) {
    if (!results.has(match.id)) {
      results.set(match.id, { kind: 'session', session: byID.get(match.id) ?? match, snippet: match.snippet });
    }
  }
  return [...results.values()];
}

type ContentSearch = { matches: SessionMatch[]; status: string };
const idle: ContentSearch = { matches: [], status: '' };
const pending: ContentSearch = { matches: [], status: 'Searching conversations…' };

export function usePaletteContentSearch(enabled: boolean, input: string, includePluginSessions: boolean): ContentSearch {
  const query = enabled ? input.trim() : '';
  const searchable = query.length <= 256 && [...query].length >= 3;
  const [result, setResult] = useState<(ContentSearch & { query: string; includePluginSessions: boolean }) | null>(null);
  useEffect(() => {
    if (!searchable) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      void postJSON<{ matches: SessionMatch[]; indexing: boolean }>('/api/sessions/search', { query, ...(includePluginSessions ? { includePluginSessions } : {}) }, { signal: controller.signal }).then(({ matches, indexing }) => {
        if (!controller.signal.aborted) setResult({ query, includePluginSessions, matches, status: indexing ? 'Still indexing older conversations…' : '' });
      }).catch(() => {
        if (!controller.signal.aborted) setResult({ query, includePluginSessions, matches: [], status: 'Conversation search unavailable' });
      });
    }, 200);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [query, searchable, includePluginSessions]);
  if (!searchable) return idle;
  return result?.query === query && result.includePluginSessions === includePluginSessions ? result : pending;
}
