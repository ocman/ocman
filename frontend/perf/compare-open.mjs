import { readFileSync } from 'node:fs';

const files = process.argv.slice(2);
if (files.length === 0) throw new Error('Usage: node perf/compare-open.mjs FILE [FILE...]');

const median = values => {
  const sorted = values.slice().sort((a, b) => a - b);
  const i = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[i] : (sorted[i - 1] + sorted[i]) / 2;
};

const table = [];
for (const file of files) {
  const { runs } = JSON.parse(readFileSync(file, 'utf8'));
  const groups = Map.groupBy(runs, row => `${row.scenario}-${row.messages}`);
  for (const [scenario, samples] of groups) {
    const med = fn => Math.round(median(samples.map(({ result }) => fn(result))));
    const bytes = (r, resources) => r.resources.filter(resources).reduce((sum, { bytes }) => sum + bytes, 0);
    table.push({
      file, scenario, n: samples.length,
      contentMs: med(r => r.content - r.start),
      composerMs: med(r => r.composer - r.start),
      homeToTapMs: scenario.startsWith('home-') ? med(r => r.start) : null,
      homeBytes: med(r => bytes(r, a => a.end <= r.start)),
      frontendBytes: med(r => bytes(r, a => a.end > r.start && !a.path.startsWith('/api/'))),
      apiBytes: med(r => bytes(r, a => a.end > r.start && a.path.startsWith('/api/'))),
    });
  }
}
console.table(table);
