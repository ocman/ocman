import { createContext, useContext } from 'react';
import type { ThreadMessageLike } from '@assistant-ui/react';
import { fetchJSON, postJSON, queryString } from './api.requests';
import { interleave } from './compactionTimeline';
import { inUnloadedHistory, type HistoryGap } from './historyGap';

export interface AsideExchange {
  id: number;
  question: string;
  answer?: string;
  status: 'answering' | 'answered' | 'failed';
  error?: string;
  askedAt: number;
  finishedAt?: number;
}

/** A side question and its replies, numbered within the conversation. */
export interface Aside {
  number: number;
  askedAt: number;
  dismissed?: boolean;
  /** The last exchange the main agent was given. */
  sharedThrough?: number;
  exchanges: AsideExchange[];
}

export type AsideOperation = 'reply' | 'retry' | 'stop' | 'dismiss' | 'restore';
export interface AsideStart { title: string; message: string; directory: string; model?: string }
export interface AsideResult { asides: Aside[]; number?: number }

const asidesPath = (id: string, platform: string, suffix = '') =>
  `/api/session/${encodeURIComponent(id)}/asides${suffix}${queryString({ platform })}`;

export const asidesAPI = {
  list: async (id: string, platform: string, signal?: AbortSignal) =>
    (await fetchJSON<AsideResult>(asidesPath(id, platform), signal)).asides ?? [],
  ask: (id: string, platform: string, question: string) =>
    postJSON<AsideResult>(asidesPath(id, platform), { question }),
  /** What a normal session needs to pick up an aside; it creates nothing. */
  start: (id: string, platform: string, number: number) => postJSON<AsideStart>(asidesPath(id, platform, `/${number}/continue`), undefined),
  operate: (id: string, platform: string, number: number, operation: AsideOperation, question?: string) =>
    postJSON<AsideResult>(asidesPath(id, platform, `/${number}/${operation}`), question === undefined ? undefined : { question }),
};

export const asideName = (number: number) => `btw-${number}`;
export const isAnswering = (aside: Aside) => aside.exchanges.at(-1)?.status === 'answering';

export interface AsideDraft {
  /** The aside `/btw @btw-N` continues; absent for a new one. */
  number?: number;
  question: string;
}

/** Reads composer text as a side question; null when it is anything else. */
export function parseAsideDraft(text: string): AsideDraft | null {
  const command = /^\s*\/btw(?:\s+([\s\S]*))?$/.exec(text);
  if (!command) return null;
  const rest = command[1]?.trim() ?? '';
  const reply = /^@btw-([1-9]\d{0,8})(?:\s+([\s\S]*))?$/.exec(rest);
  return reply ? { number: Number(reply[1]), question: reply[2]?.trim() ?? '' } : { question: rest };
}

/** Display-only cards, placed where they were asked. They never enter the transcript, chat stats or paging. */
export function withAsideTimeline(messages: readonly ThreadMessageLike[], asides?: readonly Aside[], oldestStoredAt?: number, gap?: HistoryGap): readonly ThreadMessageLike[] {
  return interleave(messages, (asides ?? []).filter(aside => !inUnloadedHistory(aside.askedAt, oldestStoredAt, gap)).map(aside => ({
    id: `ocman:aside:${aside.number}`, at: aside.askedAt, custom: { aside: aside.number },
  })));
}

export interface AsidesContextValue {
  byNumber: ReadonlyMap<number, Aside>;
  /** The platform can answer side questions; existing ones stay readable without it. */
  canAsk: boolean;
  /** Scopes unsent replies, which outlive their card. */
  scope: string;
  operate: (number: number, operation: AsideOperation, question?: string) => Promise<unknown>;
  /** Reads the side questions again; undefined when that fails. */
  refresh?: () => Promise<ReadonlyMap<number, Aside> | undefined>;
  /** Puts a reference in the main composer. Returns why it could not. */
  onUse?: (number: number) => string;
  /** Opens a normal session that starts from this aside. */
  onContinue?: (number: number) => Promise<void>;
}

export const AsidesContext = createContext<AsidesContextValue | null>(null);
export const useAsidesContext = () => useContext(AsidesContext);

const replyDrafts = new Map<string, string>();
export const replyDraft = (key: string) => replyDrafts.get(key) ?? '';
export function keepReplyDraft(key: string, text: string) {
  if (text) replyDrafts.set(key, text);
  else replyDrafts.delete(key);
}
