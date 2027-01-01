import type { Session } from './api';
import { lineageParents } from './sessionListFilters';

export const lineageKey = ({ platform, id }: Pick<Session, 'platform' | 'id'>) => `${platform}\0${id}`;

const promptFlags = (listed?: Session) => listed && { pendingPermission: listed.pendingPermission, pendingQuestion: listed.pendingQuestion };
// The server omits zero counts, so a listed row without them has none.
const workCounts = (listed?: Session) => listed && { backgroundTaskCount: listed.backgroundTaskCount, backgroundServiceCount: listed.backgroundServiceCount };

/**
 * Native ancestry takes precedence, as it does in the session list. The tree is
 * a snapshot whose native subagents alone get live updates, so other sessions
 * take their state from the live catalog.
 */
export function sessionLineage(current: Session, nativeTree: readonly Session[], catalog: readonly Session[]) {
  const ownKey = lineageKey(current);
  const sessions = new Map(catalog.map(s => [lineageKey(s), s]));
  // Read before the tree adds its copy, which lacks counts the open detail has.
  const listedOwn = sessions.get(ownKey);
  for (const session of nativeTree) {
    const key = lineageKey(session);
    const listed = sessions.get(key);
    sessions.set(key, session.sourceChild
      ? { ...listed, ...session, ...promptFlags(listed) }
      : { ...session, ...listed, ...workCounts(listed), ...(listed && { resetsAt: listed.resetsAt, notice: listed.notice }) });
  }
  const own = { ...sessions.get(ownKey), ...current, ...promptFlags(listedOwn), ...workCounts(listedOwn) };
  sessions.set(ownKey, own);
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

  let root: Session = own;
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
