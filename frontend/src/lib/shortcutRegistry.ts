// Central keyboard-shortcut registry.
//
// All keyboard shortcuts in ocman register themselves here via the
// `useShortcut` hook. A single window-level dispatcher reads the registry and
// routes matching keydown events to the right handler. This keeps three
// things in one place:
//
//   1. Key-matching logic (e.code + modifiers), correct on Mac Option.
//   2. `preventDefault` policy — every matched shortcut prevents the default
//      action so Mac's Option doesn't insert ∂/˙/¬ into focused inputs.
//   3. The list of shortcuts shown in the help dialog, grouped by scope.
//
// See `shortcuts.ts` for the project-wide Alt/Option conventions that
// informed this module. All bindings use `code` (physical key) — never `key`.

import { useEffect, useLayoutEffect } from 'react';
import { create } from 'zustand';
import { isMacPlatform } from './shortcuts';
import { useKeybindings } from './keybindings';

export type Scope = 'site' | 'session' | 'project' | 'composer' | 'prompt';

export type KeyBinding = {
  // Physical key code, e.g. 'KeyJ', 'Space', 'ArrowUp', 'Slash'.
  code: string;
  // Modifiers. Defaults to false. Ctrl and Meta are deliberately unsupported.
  alt?: boolean;
  shift?: boolean;
};

export type Shortcut = {
  // Stable, dotted id, e.g. 'session.nav-next'.
  id: string;
  scope: Scope;
  // Either a single binding or a list of alternatives. Multiple bindings
  // still surface as a single row in the help dialog.
  keys: KeyBinding | KeyBinding[];
  // Optional display label override. When omitted, the dialog derives the
  // chips from the first KeyBinding in `keys` using platform-aware modifier
  // names (⌥ on Mac, Alt elsewhere). Set this only when the derived label
  // isn't right, e.g. when two bindings collapse into a single display
  // (Alt+/ + Alt+Shift+/ → "Alt+?").
  label?: string;
  description: string;
  handler: (e: KeyboardEvent) => void;
  // When true, the shortcut fires even if an editable element (input/
  // textarea/contenteditable) is focused. When undefined, defaults to `true`
  // for any binding that uses Alt (so Mac Option doesn't leak characters into
  // the focused field) and `false` otherwise.
  runInEditable?: boolean;
  // Optional predicate evaluated at key-time. When it returns false the
  // shortcut is skipped and the next-highest-priority match is tried.
  enabled?: () => boolean;
  // Higher-priority shortcuts win when multiple match. Defaults to the
  // scope's default priority; see SCOPE_PRIORITY below.
  priority?: number;
};

// Scope precedence. Narrower scopes win over broader ones so a composer-
// scoped shortcut can shadow a session-scoped one that uses the same key.
const SCOPE_PRIORITY: Record<Scope, number> = {
  prompt: 40,
  composer: 30,
  session: 20,
  project: 20,
  site: 10,
};

type Registry = {
  shortcuts: Map<string, Shortcut>;
  register: (shortcut: Shortcut) => void;
  unregister: (id: string) => void;
};

export const useShortcutRegistry = create<Registry>((set) => ({
  shortcuts: new Map(),
  register: (shortcut) =>
    set((state) => {
      const next = new Map(state.shortcuts);
      next.set(shortcut.id, shortcut);
      return { shortcuts: next };
    }),
  unregister: (id) =>
    set((state) => {
      if (!state.shortcuts.has(id)) return state;
      const next = new Map(state.shortcuts);
      next.delete(id);
      return { shortcuts: next };
    }),
}));

// Register an action for the lifetime of its component, using only the
// backend's bindings. Missing or empty entries leave the action unbound.
export function useShortcut(shortcut: Omit<Shortcut, 'keys' | 'label'>): void {
  const register = useShortcutRegistry((s) => s.register);
  const unregister = useShortcutRegistry((s) => s.unregister);
  const { data } = useKeybindings();
  const keys = data?.[shortcut.id];

  // Layout effect: the handler must update in the same commit as the DOM it
  // acts on, or a key pressed right after a re-render runs a stale closure
  // (e.g. Delete archiving the previous Inbox message again).
  useLayoutEffect(() => {
    if (!keys?.length) return;
    register({ ...shortcut, keys });
    return () => {
      unregister(shortcut.id);
    };
    // We deliberately track every field so consumers can pass inline objects
    // without stale closures. Handlers are usually stable (useCallback) — if
    // not, the re-register on each render is still cheap (O(1) map write).
  }, [
    register,
    unregister,
    shortcut,
    shortcut.id,
    shortcut.scope,
    shortcut.description,
    shortcut.handler,
    shortcut.runInEditable,
    shortcut.enabled,
    shortcut.priority,
    keys,
  ]);
}

/** Parses a plugin's `Alt+Shift+KeyH` notation, which the host validated. */
export function parseBinding(shortcut: string): KeyBinding {
  const parts = shortcut.split('+');
  return { code: parts[parts.length - 1], alt: parts.includes('Alt'), shift: parts.includes('Shift') };
}

// True when the event target is an editable field (textarea/input/select/
// contenteditable). Duck-typed on tagName / isContentEditable so it also
// works in unit tests that don't load a real DOM.
function isEditableTarget(target: EventTarget | null): boolean {
  if (!target || typeof target !== 'object') return false;
  const el = target as { tagName?: unknown; isContentEditable?: unknown };
  if (el.isContentEditable === true) return true;
  const tag = typeof el.tagName === 'string' ? el.tagName : '';
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';
}

function bindingsOf(shortcut: Shortcut): KeyBinding[] {
  return Array.isArray(shortcut.keys) ? shortcut.keys : [shortcut.keys];
}

function anyBindingUsesAlt(shortcut: Shortcut): boolean {
  return bindingsOf(shortcut).some((b) => b.alt === true);
}

function bindingMatches(binding: KeyBinding, e: KeyboardEvent): boolean {
  if (e.code !== binding.code) return false;
  if (e.ctrlKey || e.metaKey) return false;
  if (!!binding.alt !== e.altKey) return false;
  if (!!binding.shift !== e.shiftKey) return false;
  return true;
}

// Result of dispatching an event against the registry. The dispatcher
// always prevents the browser's default action when ANY registered
// binding syntactically matches an Alt-based key event — even if the
// matched shortcut's `enabled()` predicate returns false. This keeps
// Mac's Option key from leaking ∂/˙/¬/… into focused inputs whenever a
// binding *could* have fired but didn't for scope/enabled reasons.
export type DispatchOutcome = {
  // The shortcut that should handle the event, if any. Null when no
  // shortcut matches, or when the best match is gated by `enabled()`.
  match: Shortcut | null;
  // Whether the event should have its default action suppressed. True when
  // any Alt-based binding syntactically matched, regardless of whether a
  // handler ran.
  preventDefault: boolean;
};

// Core dispatch logic. Exported for unit tests; consumers should prefer
// the `useShortcutDispatcher` hook.
export function matchShortcut(
  shortcuts: Iterable<Shortcut>,
  e: Pick<KeyboardEvent, 'code' | 'altKey' | 'ctrlKey' | 'metaKey' | 'shiftKey' | 'repeat' | 'defaultPrevented' | 'target'>,
): DispatchOutcome {
  if (e.repeat || e.defaultPrevented) return { match: null, preventDefault: false };

  const editable = isEditableTarget(e.target);

  let best: Shortcut | null = null;
  let bestPriority = -Infinity;
  // True when at least one Alt binding syntactically matched —
  // regardless of whether we end up running its handler.
  let altBindingMatched = false;

  for (const shortcut of shortcuts) {
    const matchingBinding = bindingsOf(shortcut).find((b) => bindingMatches(b, e as KeyboardEvent));
    if (!matchingBinding) continue;

    if (matchingBinding.alt) altBindingMatched = true;

    const runInEditable = shortcut.runInEditable ?? anyBindingUsesAlt(shortcut);
    if (editable && !runInEditable) continue;

    if (shortcut.enabled && !shortcut.enabled()) continue;

    const priority = shortcut.priority ?? SCOPE_PRIORITY[shortcut.scope];
    if (priority > bestPriority) {
      best = shortcut;
      bestPriority = priority;
    }
  }

  // preventDefault runs when either:
  //   - a handler will run (best !== null), OR
  //   - any Alt binding syntactically matched — blocking Option input even
  //     for shortcuts that are gated.
  return { match: best, preventDefault: best !== null || altBindingMatched };
}

// Mount once (e.g. from App.tsx). Installs a single capture-phase keydown
// listener and dispatches to the highest-priority matching shortcut.
export function useShortcutDispatcher(): void {
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      // A focused control can own an Alt shortcut locally. Let it see the
      // event before a global binding with the same keys (such as scrolling).
      if (e.altKey && !e.shiftKey && !e.ctrlKey && !e.metaKey && e.target instanceof Element
        && e.target.getAttribute('aria-keyshortcuts')?.split(/\s+/).includes(`Alt+${e.key}`)) return;
      const { shortcuts } = useShortcutRegistry.getState();
      const { match, preventDefault } = matchShortcut(shortcuts.values(), e);
      if (preventDefault) {
        e.preventDefault();
        e.stopPropagation();
      }
      if (match) match.handler(e);
    };
    window.addEventListener('keydown', onKeyDown, true);
    return () => window.removeEventListener('keydown', onKeyDown, true);
  }, []);
}

// ---------------------------------------------------------------------------
// Display helpers for the help dialog.
//
// Shortcuts are rendered as a sequence of per-key chips (modifier + key)
// instead of a single "Alt+J" string, so the dialog reads like the
// GitHub keyboard-shortcut help.
// ---------------------------------------------------------------------------

// Human-readable name for a physical key code. Fallback is the code itself,
// which is fine for things like 'Tab' and 'Enter'.
const KEY_CODE_LABELS: Record<string, string> = {
  Space: 'Space',
  Enter: 'Enter',
  Tab: 'Tab',
  Escape: 'Esc',
  Backspace: 'Backspace',
  Delete: 'Del',
  ArrowUp: '↑',
  ArrowDown: '↓',
  ArrowLeft: '←',
  ArrowRight: '→',
  Slash: '/',
  IntlRo: '/',
  Comma: ',',
  Period: '.',
  Semicolon: ';',
  Quote: "'",
  Backslash: '\\',
  Backquote: '`',
  Minus: '-',
  Equal: '=',
  BracketLeft: '[',
  BracketRight: ']',
};

function keyLabel(code: string, shift: boolean): string {
  // Shift+Slash is typically written as `?` on the dialog (matches what the
  // user types: Alt+? to open shortcuts).
  if (shift && (code === 'Slash' || code === 'IntlRo')) return '?';
  if (code.startsWith('Key') && code.length === 4) return code.slice(3);
  if (code.startsWith('Digit') && code.length === 6) return code.slice(5);
  return KEY_CODE_LABELS[code] ?? code;
}

// Platform-aware modifier labels. Apple platforms use ⌥/⇧;
// Windows/Linux use Alt/Shift.
function modLabel(kind: 'alt' | 'shift'): string {
  const mac = isMacPlatform();
  if (kind === 'alt') return mac ? '⌥' : 'Alt';
  return mac ? '⇧' : 'Shift';
}

// Break a KeyBinding into the sequence of key chips the dialog renders.
// E.g. { code: 'KeyJ', alt: true } → ['Alt', 'J'] on Linux, ['⌥', 'J'] on Mac.
export function bindingKeys(binding: KeyBinding): string[] {
  const keys: string[] = [];
  if (binding.alt) keys.push(modLabel('alt'));
  if (binding.shift && !((binding.code === 'Slash' || binding.code === 'IntlRo'))) {
    // When Shift is part of a printable symbol (like `?`), keyLabel folds it
    // into the character; otherwise show it explicitly.
    keys.push(modLabel('shift'));
  }
  keys.push(keyLabel(binding.code, !!binding.shift));
  return keys;
}

// Resolve the display label for a shortcut as a plain string, used for
// stable sorting and for consumers who need a one-line representation.
export function shortcutLabel(shortcut: Shortcut): string {
  if (shortcut.label) return shortcut.label;
  const bindings = Array.isArray(shortcut.keys) ? shortcut.keys : [shortcut.keys];
  if (bindings.length === 0) return '';
  return bindingKeys(bindings[0]).join('+');
}

// Hints use the same backend catalog even before the owning action mounts.
export function useShortcutLabel(id: string): string {
  const { data } = useKeybindings();
  const primary = data?.[id]?.[0];
  return primary ? bindingKeys(primary).join('+') : '';
}

// Group shortcuts by scope and sort alphabetically by their resolved label so
// the dialog is stable regardless of registration order.
export function groupByScope(shortcuts: Iterable<Shortcut>): Record<Scope, Shortcut[]> {
  const groups: Record<Scope, Shortcut[]> = {
    site: [],
    session: [],
    project: [],
    composer: [],
    prompt: [],
  };
  for (const s of shortcuts) groups[s.scope].push(s);
  for (const list of Object.values(groups)) {
    list.sort((a, b) => shortcutLabel(a).localeCompare(shortcutLabel(b)));
  }
  return groups;
}
