import { readStored, writeStorage } from './storage';

const SESSION_MODELS_KEY = 'ocman.sessionModels.v1';

function load(): Record<string, string> {
  return readStored(SESSION_MODELS_KEY, {}, (raw) => {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    return Object.fromEntries(Object.entries(parsed).filter(([, value]) => typeof value === 'string'));
  });
}

// Selections made on one platform are keyed by it, so a conversation that
// moves platforms keeps each platform's pick, even across tabs.
const scoped = (sessionId: string, platform: string) => `${sessionId}|${platform}`;

export function queueSessionModel(sessionId: string, platform: string, model: string) {
  writeStorage(SESSION_MODELS_KEY, JSON.stringify({ ...load(), [`queued|${scoped(sessionId, platform)}`]: model }));
}

export function queuedSessionModel(sessionId: string, platform: string): string {
  return load()[`queued|${scoped(sessionId, platform)}`] || '';
}

// Only deliberate model choices belong here, never models observed in replies.
export function getSessionModel(sessionId: string, platform?: string): string {
  if (!sessionId) return '';
  const models = load();
  return (platform ? models[scoped(sessionId, platform)] : '') || models[sessionId] || '';
}

export function saveSessionModel(sessionId: string, model: string, platform?: string) {
  if (!sessionId || !model) return;
  const models = load();
  const key = platform ? scoped(sessionId, platform) : sessionId;
  // A later explicit pick, including in another tab, supersedes the queued one.
  if (platform) delete models[`queued|${key}`];
  models[key] = model;
  writeStorage(SESSION_MODELS_KEY, JSON.stringify(models));
}

/** Binds an unscoped pick to the platform it was made on, once the conversation leaves it. */
export function scopeSessionModel(sessionId: string, platform: string) {
  const models = load();
  const model = models[sessionId];
  if (!sessionId || !model) return;
  delete models[sessionId];
  if (!models[scoped(sessionId, platform)]) models[scoped(sessionId, platform)] = model;
  writeStorage(SESSION_MODELS_KEY, JSON.stringify(models));
}
