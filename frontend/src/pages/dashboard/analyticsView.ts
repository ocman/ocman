import { createContext, useContext } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useDashboard } from './context';
import type { MetricsPerformance } from '../../lib/api';
import { renderModel } from '../../lib/format';

export const HubCalendar = createContext<string | null>(null);
const DAY = 86400000;
export const shift = (date: string, days: number) => new Date(Date.parse(date) + days * DAY).toISOString().slice(0, 10);
function valid(date: string) {
  return (
    /^\d{4}-\d\d-\d\d$/.test(date) &&
    Number.isFinite(Date.parse(date)) &&
    shift(date, 0) === date &&
    date >= '1970-01-01'
  );
}
export function period(params: URLSearchParams, today: string) {
  const start = params.get('from') ?? '';
  const end = params.get('to') ?? '';
  const custom = valid(start) && valid(end) && start <= end && end <= today;
  const preset = Number(params.get('days') ?? 30);
  const days = custom ? 1 + (Date.parse(end) - Date.parse(start)) / DAY : [0, 7, 30, 90].includes(preset) ? preset : 30;
  const from = custom ? start : shift(today, 1 - days);
  const to = custom ? end : today;
  return {
    days,
    custom,
    range: days ? { from, to } : undefined,
    previous: days && params.get('compare') !== 'off' ? { from: shift(from, -days), to: shift(from, -1) } : undefined,
  };
}

type Changes = Record<string, string | number | undefined>;
export const resetPage = { page: undefined, request: undefined, sid: undefined, focus: undefined };
export function useAnalyticsView() {
  const [params, setParams] = useSearchParams();
  const { dirScope } = useDashboard();
  const today = useContext(HubCalendar) ?? new Date().toLocaleDateString('sv-SE');
  const window = period(params, today);
  const next = (changes: Changes) => {
    const result = new URLSearchParams(params);
    for (const [k, v] of Object.entries(changes)) {
      if (v === undefined || v === '') result.delete(k);
      else result.set(k, String(v));
    }
    return result;
  };
  const update = (changes: Changes, replace = false) => setParams(next(changes), { replace });
  const filter = (changes: Changes) =>
    update({ ...resetPage, ...('dir' in changes ? { exactDir: undefined } : {}), ...changes });
  const link = (section: string, changes: Changes) => `/analytics/${section}?${next({ ...resetPage, ...changes })}`;
  const agent = params.get('agent') || undefined;
  const model = params.get('model') || undefined;
  const machineId = params.get('machineId') || undefined;
  const query = { machineId, days: window.days, dir: dirScope || undefined, agent, model, ...window.range };
  const filters = (data?: Pick<MetricsPerformance, 'availableAgents' | 'availableModels'>) => ({
    days: window.days,
    onDaysChange: (days: number) => filter({ days, from: undefined, to: undefined }),
    agent,
    model,
    onAgentChange: (agent: string) => filter({ agent }),
    onModelChange: (model: string) => filter({ model }),
    agentOptions: [
      { value: '', label: 'All agents' },
      ...(data?.availableAgents ?? []).map((value) => ({ value, label: value })),
    ],
    modelOptions: [
      { value: '', label: 'All models' },
      ...(data?.availableModels ?? []).map((value) => ({ value, label: renderModel(value) })),
    ],
    view: { ...window, today, filter, machineId },
  });
  return { ...window, query, params, link, update, filter, filters };
}

export function csv(rows: object[]) {
  const keys = [...new Set(rows.flatMap((row) => Object.keys(row)))];
  const quote = (v: unknown) => {
    const text = String(v ?? '');
    const prefix = typeof v !== 'number' && /^\s*[=+@-]/.test(text) ? "'" : '';
    return `"${prefix}${text.replaceAll('"', '""')}"`;
  };
  return [keys, ...rows.map((row) => keys.map((k) => Reflect.get(row, k)))]
    .map((row) => row.map(quote).join(','))
    .join('\r\n');
}
export function download(rows: object[]) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(new Blob([csv(rows)], { type: 'text/csv;charset=utf-8' }));
  a.download = 'analytics.csv';
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
}
