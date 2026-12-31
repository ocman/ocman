import type { Session } from './api';
import { lineageParents } from './sessionListFilters';

export const lineageKey = ({ platform, id }: Pick<Session, 'platform' | 'id'>) => `${platform}\0${id}`;

/**
 * Native ancestry takes precedence, as it does in the session list. The tree is
 * a snapshot whose native subagents alone get live updates, so other sessions
 * take their state from the live catalog.
 */
export function sessionLineage(current: Session, nativeTree: readonly Session[], catalog: readonly Session[]) {
  const ownKey = lineageKey(current);
  const sessions = new Map(catalog.map(s => [lineageKey(s), s]));
  for (const session of nativeTree) {
    const key = lineageKey(session);
    const listed = sessions.get(key);
    sessions.set(key, session.sourceChild ? { ...listed, ...session } : { ...session, ...listed });
  }
  sessions.set(ownKey, { ...sessions.get(ownKey), ...current });
  const parentKey = lineageParents(sessions.values());

  const children = new Map<string, Session[]>();
  for (const [key, session] of sessions) {
    const parent = parentKey(session);
    if (!parent || parent === key) continue;
    const siblings = children.get(parent) ?? [];
    siblings.push(session);
    children.set(parent, siblings);
  }
  for (const siblings of children.values()) siblings.sort((a, b) => a.timeCreated - b.timeCreated);

  let root = current;
  let unavailableParent = false;
  const path = new Set([ownKey]);
  for (;;) {
    const parent = parentKey(sessions.get(lineageKey(root)) ?? root);
    if (!parent || path.has(parent)) break;
    const next = sessions.get(parent);
    if (!next) {
      unavailableParent = true;
      break;
    }
    root = next;
    path.add(parent);
  }

  // A malformed cycle can only enter this family at the chosen root.
  const rootKey = lineageKey(root);
  const rootParent = parentKey(root);
  if (rootParent && rootParent !== rootKey && path.has(rootParent)) {
    const remaining = (children.get(rootParent) ?? []).filter(s => lineageKey(s) !== rootKey);
    if (remaining.length) children.set(rootParent, remaining);
    else children.delete(rootParent);
  }
  return { root, children, path, unavailableParent };
}
