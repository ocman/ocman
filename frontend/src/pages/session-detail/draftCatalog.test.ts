import { describe, expect, it } from 'vitest';
import { draftDefaultModel } from './draftCatalog';
import type { PrepareSessionResponse } from '../../lib/api';

const catalog: PrepareSessionResponse = {
  platform: 'claudecode', liveConnection: true, defaultAgent: '', defaultModel: 'anthropic/sonnet',
  agents: [{ name: 'reviewer', mode: 'subagent' }, { name: 'custom', mode: 'primary' }], commands: [],
  models: { hasProviders: true, models: [{ provider: 'anthropic', model: 'sonnet' }] },
};

describe('draft catalog defaults', () => {

  it('does not select an unavailable historical default', () => {
    expect(draftDefaultModel({ ...catalog, defaultModel: 'openai/retired', models: { hasProviders: true, models: [
      { provider: 'openai', model: 'retired', isAvailable: false },
      { provider: 'anthropic', model: 'sonnet', isAvailable: true, isProviderDefault: true },
    ] } }, '')).toBe('anthropic/sonnet');
  });

});
