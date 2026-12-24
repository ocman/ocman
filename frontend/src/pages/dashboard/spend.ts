import type { SpendPoint } from '../../lib/api';

export const money = (n: number) =>
  n.toLocaleString('en-US', { style: 'currency', currency: 'USD', maximumFractionDigits: 4 });
export function compareRows(points: SpendPoint[], prior?: SpendPoint[]) {
  const map = new Map<string, SpendPoint & { before: number }>();
  let total = 0;
  function add(p: SpendPoint, previous: boolean) {
    const row = map.get(p.name) ?? {
      name: p.name,
      date: '',
      before: 0,
      effective: 0,
      reported: 0,
      requestEffective: 0,
      tokens: 0,
      requests: 0,
      savings: undefined,
    };
    if (previous) row.before += p.effective;
    else {
      total += p.effective;
      row.effective += p.effective;
      row.reported += p.reported;
      row.requestEffective += p.requestEffective;
      row.requests += p.requests;
      row.tokens += p.tokens;
      if (p.savings != null) row.savings = (row.savings ?? 0) + p.savings;
    }
    map.set(p.name, row);
  }
  points.forEach((p) => add(p, false));
  prior?.forEach((p) => add(p, true));
  return [...map.values()].map(({ name, effective, reported, requestEffective, tokens, requests, savings, before }) => ({
    name,
    effective,
    reported,
    estimated: effective - reported,
    share: total ? effective / total : null,
    change: prior ? effective - before : null,
    tokens,
    requests,
    unit: requests ? requestEffective / requests : null,
    perMillion: tokens ? (effective * 1e6) / tokens : null,
    savings,
  }));
}

// Require seven consecutive complete observations; don't extrapolate over gaps.
export function outlook(days: string[], costs: (number | null)[], today: string) {
  const spikes: string[] = [];
  let history: number[] = [];
  for (const [i, day] of days.entries()) {
    if (day >= today) break;
    if (i && Date.parse(day) - Date.parse(days[i - 1]) !== 86400000) history = [];
    const cost = costs[i];
    if (cost == null || !Number.isFinite(cost)) {
      history = [];
      continue;
    }
    if (history.length === 7) {
      const mean = history.reduce((a, b) => a + b, 0) / 7;
      const deviation = Math.sqrt(history.reduce((a, b) => a + (b - mean) ** 2, 0) / 7);
      if (cost > mean + 2 * deviation && cost > mean * 1.25) spikes.push(day);
      history.shift();
    }
    history.push(cost);
  }
  return { spikes, projection: history.length === 7 ? history.reduce((a, b) => a + b, 0) : null };
}
