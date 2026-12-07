import { describe, expect, it } from 'vitest';
import { SETTINGS, searchSettings, type SettingId } from './settingsCatalog';

const sources = import.meta.glob(['../**/*.tsx', '!../**/*.test.tsx'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>;
const labels = { sessions: 'Sessions', permissions: 'Permissions', agents: 'Agents & models', app: 'App & notifications' };

describe('settings catalog', () => {

  it('only lists settings a row actually renders', () => {
    const all = Object.values(sources).join('\n');
    const unused = (Object.keys(SETTINGS) as SettingId[]).filter((id) => !all.includes(`setting="${id}"`));
    expect(unused).toEqual([]);
  });
});

describe('searchSettings', () => {
  const ids = (q: string) => searchSettings(q, labels).map((r) => r.id);

  it('matches title, description, example, keywords and group, all words required', () => {
    expect(ids('bell')).toEqual(['bell-sound']);
    expect(ids('quota reset')).toContain('model-fallthrough-cooldown');
    expect(ids('haiku')).toEqual(['reviewer-model']);
    expect(ids('tts')).toContain('read-aloud');
    expect(ids('permissions')).toEqual(expect.arrayContaining(['reviewer-model', 'human-review-window', 'worktree-inherit-permissions']));
    expect(ids('auto-approve')).toEqual(expect.arrayContaining(['reviewer-model', 'human-review-window']));
    expect(ids('bell zzz')).toEqual([]);
    expect(ids('   ')).toEqual([]);
  });

});
